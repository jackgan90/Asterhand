package workers

import (
	"errors"
	"fmt"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func validateCollabPolicySnapshot(
	snap harnesses.CollabPolicySnapshot,
	callerID string, callerEpoch uint64,
	accessMode string,
	requireWorkerEpoch, requireWriteEpoch uint64,
	contextInvolved bool,
) error {
	if !snap.WorkerEnabled {
		return automation.Fail("authorization_revoked", "Target worker harness collaboration authorization is disabled")
	}
	if requireWorkerEpoch > 0 && snap.WorkerEpoch != requireWorkerEpoch {
		return automation.Fail("authorization_revoked", "Target worker harness policy changed during admission")
	}
	if accessMode == harnesses.AccessWorkspaceWrite {
		if !snap.AllowWorkspaceWrite {
			return automation.Fail("authorization_revoked", "Target worker harness workspace_write authorization is disabled")
		}
		if requireWriteEpoch > 0 && snap.WorkerWriteEpoch != requireWriteEpoch {
			return automation.Fail("authorization_revoked", "Target worker harness workspace_write authorization changed during admission")
		}
	}
	if callerID != "" {
		if callerEpoch > 0 {
			if !snap.CallerEnabled || !snap.CallerCredActive || snap.CollabCallerEpoch != callerEpoch {
				return automation.Fail("authorization_revoked", "Caller collaboration authorization or credential was revoked or rotated")
			}
		} else if contextInvolved {
			return automation.Fail("unauthorized", "Caller collaboration epoch is required for context sharing")
		}
	}
	return nil
}

func (s *Service) checkCollabAdmit(callerID string, callerEpoch uint64, targetHarnessID, accessMode string, requireWorkerEpoch, requireWriteEpoch uint64, contextInvolved bool) (uint64, uint64, error) {
	if s.harnesses == nil {
		return 0, 0, nil
	}
	var sampledWorkerEpoch, sampledWriteEpoch uint64
	err := s.harnesses.WithCollabPolicyAdmit(callerID, targetHarnessID, func(snap harnesses.CollabPolicySnapshot) error {
		if err := validateCollabPolicySnapshot(snap, callerID, callerEpoch, accessMode, requireWorkerEpoch, requireWriteEpoch, contextInvolved); err != nil {
			return err
		}
		sampledWorkerEpoch = snap.WorkerEpoch
		sampledWriteEpoch = snap.WorkerWriteEpoch
		return nil
	})
	return sampledWorkerEpoch, sampledWriteEpoch, err
}

func (s *Service) validatePendingSendLocked(in SendInput, w Worker, effectiveModel, turnEffort, composedPrompt string, now time.Time) (bool, string, error) {
	rec, err := s.store.GetContextSnapshot(w.ID)
	if errors.Is(err, ErrNotFound) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if rec.Status == SnapshotDeliveryUncertain && rec.BodyPurged {
		return false, uncertainContinueHint, nil
	}
	if rec.Status == SnapshotExpired {
		return true, "", automation.Fail("context_snapshot_expired", "Context snapshot expired before first turn was sent")
	}
	if rec.Status != SnapshotPending {
		return false, "", nil
	}
	if rec.BodyPurged || (rec.ExpiresAt > 0 && rec.ExpiresAt <= now.UTC().UnixMilli()) {
		_ = s.store.PruneContextSnapshots(now, s.protectedSnapshotWorkersLocked())
		return true, "", automation.Fail("context_snapshot_expired", "Context snapshot expired before first turn was sent")
	}
	if in.CallerID != "" && w.ActorID != "" && in.ActorID != w.ActorID {
		return true, "", automation.Fail("forbidden", "Only the worker creator or a local operator may send the first turn for a pending context snapshot")
	}
	_, err = validateSendSnapshotBudget(w, effectiveModel, turnEffort, rec.Body, composedPrompt)
	return true, "", err
}

func (s *Service) makeBeforeWriteFrameGuard(rt *runningTurn, w Worker) func() error {
	return func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.stopping || s.closed {
			rt.cancelled = true
			return automation.Fail("cancelled", "Node is stopping")
		}
		if rt.revoked {
			return automation.Fail("authorization_revoked", rt.revokeReason)
		}
		if rt.cancelled || (rt.turnCtx != nil && rt.turnCtx.Err() != nil) {
			return automation.Fail("cancelled", "Turn cancelled before frame write")
		}
		if _, _, err := s.checkCollabAdmit(rt.callerID, rt.callerEpoch, w.HarnessID, w.AccessMode, rt.targetWorkerEpoch, rt.targetWriteEpoch, rt.contextDispatched); err != nil {
			rt.revoked = true
			rt.cancelled = true
			rt.revokeReason = err.Error()
			return err
		}
		return nil
	}
}

func (s *Service) prepareContextDeliveryForTurn(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, prompt string) (string, bool, bool) {
	now := s.now().UTC()
	snap, err := s.store.GetContextSnapshot(w.ID)
	if errors.Is(err, ErrNotFound) || (err == nil && snap.Status != SnapshotPending) {
		if workerChanged, sessionBound := applyOpenedHandle(w, t, handle, now); workerChanged {
			s.updateWorkerState(w.ID, func(cur *Worker) { applyOpenedHandle(cur, nil, handle, now) })
			if sessionBound {
				s.updateTurnState(t.ID, func(cur *Turn) {
					cur.NativeSessionID = handle.NativeSessionID
					cur.UpdatedAt = now
				})
			}
		}
		return prompt, false, false
	}
	if err != nil {
		s.evictResidentByHandle(handle)
		killErr := adapter.ForceKill(handle)
		if killErr != nil {
			s.recordTurnStopErr(rt, killErr)
			_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Failed to read snapshot (%v) and stop unconfirmed: %v", err, killErr))
		} else {
			_, _ = s.finalizeTurn(rt, w, t, TurnFailed, nil, "state_persist_failed", err.Error())
		}
		return "", false, true
	}

	// Expiry was already adjudicated atomically in SaveNewTurnWithSnapshotCheck
	// before admitting this TurnPrepared turn; once admitted, never reject by
	// wall clock during slow OpenThread (guard only against purged body).
	if snap.BodyPurged {
		s.evictResidentByHandle(handle)
		killErr := adapter.ForceKill(handle)
		if killErr != nil {
			s.recordTurnStopErr(rt, killErr)
			_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Context snapshot body missing and stop unconfirmed: %v", killErr))
		} else {
			_, _ = s.finalizeTurn(rt, w, t, TurnFailed, nil, "context_snapshot_expired", "Context snapshot body was purged before dispatch")
		}
		return "", false, true
	}

	combinedPrompt, bErr := validateSendSnapshotBudget(*w, t.Model, t.ReasoningEffort, snap.Body, prompt)
	if bErr != nil {
		s.evictResidentByHandle(handle)
		killErr := adapter.ForceKill(handle)
		if killErr != nil {
			s.recordTurnStopErr(rt, killErr)
			_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Prompt exceeded wire budget (%v) and stop unconfirmed: %v", bErr, killErr))
		} else {
			_, _ = s.finalizeTurn(rt, w, t, TurnFailed, nil, "prompt_too_large", bErr.Error())
		}
		return "", false, true
	}

	// Breakpoint 1+2: atomically mark snapshot dispatched and record candidate
	// NativeSessionID under s.mu without prematurely promoting Worker.NativeSessionID.
	s.mu.Lock()
	updatedW, updatedT, dErr := s.store.CommitSnapshotDispatched(w.ID, snap.SnapshotID, t.ID, w.SessionEpoch, handle.NativeSessionID, handle, now)
	if dErr == nil {
		rt.contextSnapshotID = snap.SnapshotID
		rt.contextDispatched = true
		rt.contextAttemptEpoch = updatedW.SessionEpoch
		rt.contextCandidateSID = handle.NativeSessionID
	}
	s.mu.Unlock()
	if dErr != nil {
		s.evictResidentByHandle(handle)
		killErr := adapter.ForceKill(handle)
		if killErr != nil {
			s.recordTurnStopErr(rt, killErr)
			_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Failed to persist snapshot dispatch (%v) and stop unconfirmed: %v", dErr, killErr))
		} else {
			_, _ = s.finalizeTurn(rt, w, t, TurnFailed, nil, "state_persist_failed", fmt.Sprintf("Failed to persist context dispatch: %v", dErr))
		}
		return "", false, true
	}
	*w = updatedW
	*t = updatedT
	return combinedPrompt, true, false
}

func (s *Service) isContextDispatched(rt *runningTurn) bool {
	if rt == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return rt.contextDispatched
}

func (s *Service) isContextAccepted(rt *runningTurn) bool {
	if rt == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return rt.contextAccepted
}
