package workers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/model"
)

// CreateContextSummary returns the immutable creation-time snapshot summary for
// a worker (or nil when the worker was created without context sharing).
func (s *Service) CreateContextSummary(workerID string) (*CreateContextSummary, error) {
	return s.store.GetCreateContextSummary(workerID)
}

func (s *Service) createWorkerWithOptionalContext(
	ctx context.Context,
	in CreateInput,
	caps harnesses.Capabilities,
	wsID, canonRoot, wtKey, alias, reqApprovalMode, effApprovalMode, memoryMode, protLevel, effort string,
) (Worker, error) {
	hasContext := in.ContextSource != nil && in.ContextSource.Mode != "" && in.ContextSource.Mode != contexts.ModeNone
	if hasContext && !caps.SupportsContextReceive {
		return Worker{}, automation.Fail("unsupported_context_receive", "Target harness does not support receiving shared context snapshots")
	}

	opKey := dedupKey(in.OperationKey, in.OperationID)
	s.mu.Lock()
	if s.stopping || s.closed {
		s.mu.Unlock()
		return Worker{}, automation.Fail("unavailable", "Node is stopping")
	}
	if opKey != "" {
		if existing, err := s.store.WorkerByOperationID(opKey); err == nil {
			s.hydrateWorkerSnapshot(&existing)
			sum, sErr := s.store.GetCreateContextSummary(existing.ID)
			s.mu.Unlock()
			if sErr != nil {
				return Worker{}, sErr
			}
			existing.CreateContextSummary = sum
			return existing, nil
		}
	}
	if alias != "" {
		if _, err := s.store.FindActiveWorkerByAlias(wsID, alias); err == nil {
			s.mu.Unlock()
			return Worker{}, automation.Fail("conflict", "An active worker with this alias already exists in this workspace")
		}
	}
	sampledWorkerEpoch, sampledWriteEpoch, err := s.checkCollabAdmit(in.CallerID, in.CollabCallerEpoch, in.HarnessID, in.AccessMode, 0, 0, hasContext)
	if err != nil {
		s.mu.Unlock()
		return Worker{}, err
	}
	extractBaseCtx := s.extractCtx
	if hasContext {
		s.wg.Add(1)
	}
	s.mu.Unlock()

	var (
		frozen   contexts.FrozenSnapshot
		exCtx    context.Context
		exCancel context.CancelFunc
	)
	if hasContext {
		defer s.wg.Done()
		exCtx, exCancel = context.WithTimeout(ctx, contextExtractTimeout)
		defer exCancel()
		if extractBaseCtx != nil {
			stopWatch := context.AfterFunc(extractBaseCtx, exCancel)
			defer stopWatch()
		}
		var exErr error
		frozen, exErr = s.extractContextSnapshotForCreate(exCtx, in.ContextSource, wsID, canonRoot, extractBaseCtx)
		if exErr != nil {
			return Worker{}, exErr
		}
		if bErr := validateCreateSnapshotBudget(in.HarnessID, in.AccessMode, effApprovalMode, canonRoot, strings.TrimSpace(in.RoleHint), strings.TrimSpace(in.Model), effort, frozen.XMLBody); bErr != nil {
			return Worker{}, bErr
		}
		if err := exCtx.Err(); err != nil {
			if extractBaseCtx != nil && extractBaseCtx.Err() != nil {
				return Worker{}, automation.Fail("unavailable", "Node is stopping")
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return Worker{}, automation.Fail("context_extract_timeout", "Context extraction exceeded 10s timeout before commit")
			}
			return Worker{}, err
		}
	}

	now := s.now().UTC()
	w := Worker{
		ID:                    "wkr_" + model.ID()[:16],
		WorkspaceID:           wsID,
		WorkspaceRoot:         canonRoot,
		WorktreeKey:           wtKey,
		Alias:                 alias,
		HarnessID:             in.HarnessID,
		AccessMode:            in.AccessMode,
		ApprovalMode:          reqApprovalMode,
		EffectiveApprovalMode: effApprovalMode,
		MemoryMode:            memoryMode,
		ProtectionLevel:       protLevel,
		RoleHint:              strings.TrimSpace(in.RoleHint),
		Model:                 strings.TrimSpace(in.Model),
		ReasoningEffort:       effort,
		State:                 WorkerIdle,
		SessionEpoch:          1,
		OperationID:           in.OperationID,
		OperationKey:          opKey,
		ActorID:               in.ActorID,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	var snapRec *ContextSnapshotRecord
	if hasContext {
		rec := newSnapshotRecord("snap_"+model.ID()[:16], w.ID, in.ContextSource.Mode, frozen, now)
		snapRec = &rec
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.closed {
		return Worker{}, automation.Fail("unavailable", "Node is stopping")
	}
	if hasContext {
		if err := exCtx.Err(); err != nil {
			if extractBaseCtx != nil && extractBaseCtx.Err() != nil {
				return Worker{}, automation.Fail("unavailable", "Node is stopping")
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return Worker{}, automation.Fail("context_extract_timeout", "Context extraction exceeded 10s timeout before commit")
			}
			return Worker{}, err
		}
	}
	commitCtx := ctx
	if hasContext {
		commitCtx = exCtx
	}
	protected := s.protectedSnapshotWorkersLocked()
	var (
		committed Worker
		snapView  *ContextSnapshotView
		createSum *CreateContextSummary
	)
	commitFn := func() error {
		var cErr error
		committed, snapView, createSum, _, cErr = s.store.CreateWorkerWithSnapshot(commitCtx, w, snapRec, now, protected)
		return cErr
	}
	if s.harnesses != nil {
		err = s.harnesses.WithCollabPolicyAdmit(in.CallerID, in.HarnessID, func(snap harnesses.CollabPolicySnapshot) error {
			if err := validateCollabPolicySnapshot(snap, in.CallerID, in.CollabCallerEpoch, in.AccessMode, sampledWorkerEpoch, sampledWriteEpoch, hasContext); err != nil {
				return err
			}
			return commitFn()
		})
	} else {
		err = commitFn()
	}
	if err != nil {
		if hasContext {
			if extractBaseCtx != nil && extractBaseCtx.Err() != nil {
				return Worker{}, automation.Fail("unavailable", "Node is stopping")
			}
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(exCtx.Err(), context.DeadlineExceeded) {
				return Worker{}, automation.Fail("context_extract_timeout", "Context extraction exceeded 10s timeout before commit")
			}
		}
		return Worker{}, err
	}
	committed.ContextSnapshot = snapView
	committed.CreateContextSummary = createSum
	if committed.HarnessID == harnesses.HarnessDeepSeek {
		committed.Warnings = checkDeepSeekWorkspaceACL(committed.WorkspaceRoot)
	}
	return committed, nil
}

func (s *Service) finalizePreStartContextCancel(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, revoked bool, reason string) {
	s.evictResidentByHandle(handle)
	killErr := adapter.ForceKill(handle)
	if killErr != nil {
		s.recordTurnStopErr(rt, killErr)
	}
	if revoked {
		_ = s.adjudicateBreakpoint3(rt, w, t, true, killErr, TurnCancelledRevoked, "authorization_revoked", reason, true, reason)
		return
	}
	_ = s.adjudicateBreakpoint3(rt, w, t, true, killErr, TurnCancelled, "cancelled", "Turn cancelled before dispatch", false, "")
}

func (s *Service) handleContextStartError(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, startErr error) {
	s.evictResidentByHandle(handle)
	killErr := adapter.ForceKill(handle)
	if killErr != nil {
		s.recordTurnStopErr(rt, killErr)
	}
	if errors.Is(startErr, ErrPreStartFailed) {
		if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
			if revoked {
				_ = s.adjudicateBreakpoint3(rt, w, t, true, killErr, TurnCancelledRevoked, "authorization_revoked", reason, true, reason)
				return
			}
			_ = s.adjudicateBreakpoint3(rt, w, t, true, killErr, TurnCancelled, "cancelled", "Turn cancelled before dispatch", false, "")
			return
		}
		code := "adapter_start_failed"
		if errors.Is(startErr, errAgyLoginRequired) {
			code = "login_required"
		} else if strings.Contains(startErr.Error(), "prompt_too_large") {
			code = "prompt_too_large"
		} else if strings.Contains(startErr.Error(), "native_session_unrecoverable") {
			code = "native_session_unrecoverable"
		}
		_ = s.adjudicateBreakpoint3(rt, w, t, true, killErr, TurnFailed, code, startErr.Error(), false, "")
		return
	}
	if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
		if revoked {
			_ = s.adjudicateBreakpoint3(rt, w, t, false, killErr, TurnReconcile, "authorization_revoked", reason, true, reason)
			return
		}
		_ = s.adjudicateBreakpoint3(rt, w, t, false, killErr, TurnReconcile, "cancelled", fmt.Sprintf("Turn cancelled during unacknowledged start: %v", startErr), false, "")
		return
	}
	_ = s.adjudicateBreakpoint3(rt, w, t, false, killErr, TurnReconcile, "turn_start_unacknowledged", startErr.Error(), false, "")
}

func (s *Service) handleContextCancelAfterStart(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, sr turnStartResult, revoked bool, reason string) {
	t.NativeTurnID = sr.nativeID
	if revoked {
		t.RevocationRequested = true
		t.RevocationReason = reason
	}
	if w.HarnessID == harnesses.HarnessCodex {
		s.commitCodexContextAccepted(rt, w, t, sr.nativeID, false)
	}
	_ = s.updateTurnState(t.ID, func(cur *Turn) {
		if cur.NativeTurnID == "" {
			cur.NativeTurnID = sr.nativeID
		}
		if revoked {
			cur.RevocationRequested = true
			cur.RevocationReason = reason
		}
	})
	_ = adapter.InterruptTurn(rt.forceKillCtx, handle, sr.nativeID)
	out, ok, killErr := s.waitStopOrKill(rt, adapter, handle, sr.doneCh)
	if killErr != nil {
		s.recordTurnStopErr(rt, killErr)
	}
	if !s.isContextAccepted(rt) {
		code, msg := "cancelled", "Cancelled before context delivery confirmation"
		if revoked {
			code, msg = "authorization_revoked", reason
		}
		alreadyKilled := !ok || out.LocalClose
		s.handleUnacceptedExecutionExit(rt, w, t, adapter, handle, killErr, alreadyKilled, code, msg, revoked, reason)
		return
	}
	if killErr != nil {
		_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Unable to confirm worker process stopped after cancellation: %v", killErr))
		return
	}
	if revoked {
		_, _ = s.finalizeRevoked(rt, w, t, reason, sr.nativeID)
		return
	}
	_, _ = s.finalizeTurn(rt, w, t, TurnCancelled, nil, "cancelled", "Cancelled by caller or node shutdown")
}

func (s *Service) finishContextCancelDuringStart(
	rt *runningTurn, w *Worker, t *Turn,
	adapter Adapter, handle ThreadHandle,
	sr *turnStartResult, killErr error, alreadyKilled bool,
	revoked bool, reason string,
) {
	if killErr != nil {
		s.recordTurnStopErr(rt, killErr)
	}
	if sr != nil && sr.err != nil && errors.Is(sr.err, ErrPreStartFailed) {
		if revoked {
			_ = s.adjudicateBreakpoint3(rt, w, t, true, killErr, TurnCancelledRevoked, "authorization_revoked", reason, true, reason)
			return
		}
		_ = s.adjudicateBreakpoint3(rt, w, t, true, killErr, TurnCancelled, "cancelled", "Turn cancelled before dispatch", false, "")
		return
	}
	if s.isContextAccepted(rt) {
		if killErr != nil {
			_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Unable to confirm worker process stopped during start cancellation: %v", killErr))
			return
		}
		if revoked {
			_, _ = s.finalizeRevoked(rt, w, t, reason, t.NativeTurnID)
			return
		}
		_, _ = s.finalizeTurn(rt, w, t, TurnCancelled, nil, "cancelled", "Turn cancelled after native acknowledgment")
		return
	}
	code, msg := "cancelled", "Turn cancelled before context delivery confirmation"
	if revoked {
		code, msg = "authorization_revoked", reason
	}
	s.handleUnacceptedExecutionExit(rt, w, t, adapter, handle, killErr, alreadyKilled, code, msg, revoked, reason)
}

func (s *Service) handleUnacceptedExecutionExit(
	rt *runningTurn, w *Worker, t *Turn,
	adapter Adapter, handle ThreadHandle,
	stopErr error, alreadyKilled bool,
	errCode, errMsg string,
	revoked bool, revokeReason string,
) {
	s.evictResidentByHandle(handle)
	if stopErr == nil && !alreadyKilled {
		stopErr = adapter.ForceKill(handle)
	}
	if stopErr != nil {
		s.recordTurnStopErr(rt, stopErr)
	}
	_ = s.adjudicateBreakpoint3(rt, w, t, false, stopErr, TurnReconcile, errCode, errMsg, revoked, revokeReason)
}

func (s *Service) resolveTurnWithContext(turnID, workerID, actor, reason string) (Turn, error) {
	now := s.now().UTC()
	s.mu.Lock()
	if _, active := s.activeTurns[turnID]; active {
		s.mu.Unlock()
		return Turn{}, automation.Fail("conflict", "Turn is still actively executing and cannot be manually resolved")
	}
	if lErr := s.flushPendingLateAckLocked(turnID); lErr != nil {
		s.mu.Unlock()
		return Turn{}, lErr
	}
	curTurn, _, evictResident, err := s.store.ResolveTurnWithSnapshotBranch(turnID, workerID, actor, reason, now)
	var evicted *residentProc
	if err == nil {
		if lk, ok := s.writeLocks[turnID]; ok && lk.retained {
			delete(s.writeLocks, turnID)
		}
		if evictResident {
			if rp, ok := s.residents[workerID]; ok {
				evicted = rp
				delete(s.residents, workerID)
			}
		}
	}
	s.mu.Unlock()
	if err != nil {
		return Turn{}, err
	}
	s.releaseRetainedWriteLock(curTurn.ID)
	s.closeDetachedResident(evicted)
	s.notifyWaiters(curTurn.ID)
	return curTurn, nil
}

func (s *Service) commitReconciledMatch(w *Worker, t *Turn, matched NativeTurnRecord, candidateSID string) (Turn, error) {
	now := s.now().UTC()
	expectedEpoch := w.SessionEpoch
	if !IsTurnTerminal(matched.Status) {
		s.mu.Lock()
		curTurn, _, _, err := s.store.CommitReconcileTurnWorkerAndSnapshot(t.ID, w.ID, candidateSID, expectedEpoch, now, requireReconcileState, func(cur *Turn) {
			cur.NativeTurnID = matched.NativeTurnID
			cur.UpdatedAt = now
		}, nil)
		s.mu.Unlock()
		if errors.Is(err, errTurnStateStale) {
			return curTurn, nil
		}
		if err != nil {
			return Turn{}, err
		}
		return curTurn, nil
	}
	if t.RevocationRequested {
		s.mu.Lock()
		curTurn, _, _, err := s.store.CommitReconcileTurnWorkerAndSnapshot(t.ID, w.ID, candidateSID, expectedEpoch, now, requireReconcileState, func(cur *Turn) {
			cur.NativeTurnID = matched.NativeTurnID
			cur.State = TurnCancelledRevoked
			cur.AnswerAvailable = false
			cur.AnswerSource = AnswerSourceNone
			cur.ErrorCode = "authorization_revoked"
			if cur.RevocationReason != "" {
				cur.ErrorMessage = cur.RevocationReason
			}
			cur.WriteLockRetained = false
			cur.WriteLockRoot = ""
			cur.WriteLockKey = ""
			cur.WriteLockReason = ""
			cur.UpdatedAt = now
			cur.FinishedAt = &now
		}, func(cur *Worker) bool {
			if cur.ActiveTurnID != t.ID {
				return false
			}
			cur.State = WorkerIdle
			cur.ActiveTurnID = ""
			cur.UpdatedAt = now
			return true
		})
		var evicted *residentProc
		if err == nil {
			if rp, ok := s.residents[w.ID]; ok {
				evicted = rp
				delete(s.residents, w.ID)
			}
		}
		s.mu.Unlock()
		if errors.Is(err, errTurnStateStale) {
			return curTurn, nil
		}
		if err != nil {
			return Turn{}, err
		}
		s.releaseRetainedWriteLock(t.ID)
		s.closeDetachedResident(evicted)
		s.notifyWaiters(t.ID)
		return curTurn, nil
	}

	answer, source, avail, partial := SelectFinalAnswer(matched.Status, matched.Items)
	var (
		resultBytes     int
		resultTruncated bool
	)
	bodyToSave := ""
	if avail && answer != "" {
		bodyToSave = answer
	} else if !avail && partial != "" {
		bodyToSave = partial
	}
	if bodyToSave != "" {
		n, trunc, err := s.store.SaveResultText(t.ID, bodyToSave, now)
		if err != nil {
			return Turn{}, err
		}
		resultBytes, resultTruncated = n, trunc
	}
	afterVCS := CaptureVCSSnapshot(context.Background(), w.WorkspaceRoot)
	s.mu.Lock()
	if _, stillActive := s.activeTurns[t.ID]; stillActive {
		s.mu.Unlock()
		if latest, gErr := s.store.GetTurn(t.ID); gErr == nil {
			return latest, nil
		}
		return *t, nil
	}
	curTurn, curWorker, workerUpdated, err := s.store.CommitReconcileTurnWorkerAndSnapshot(t.ID, w.ID, candidateSID, expectedEpoch, now, requireReconcileState, func(cur *Turn) {
		cur.NativeTurnID = matched.NativeTurnID
		if cur.RevocationRequested {
			cur.State = TurnCancelledRevoked
			cur.PendingInteraction = nil
			cur.AnswerSource = AnswerSourceNone
			cur.AnswerAvailable = false
			cur.PartialOutput = ""
			cur.Progress = ""
			cur.ResultBytes = 0
			cur.ResultTruncated = false
			cur.ErrorCode = "authorization_revoked"
			cur.ErrorMessage = firstNonEmptyStr(cur.RevocationReason, "Authorization was revoked")
		} else {
			cur.State = matched.Status
			cur.PendingInteraction = nil
			cur.AnswerSource = source
			cur.AnswerAvailable = avail
			cur.PartialOutput = truncateSummary(partial, 4096)
			cur.ErrorCode = ""
			cur.ErrorMessage = ""
			if bodyToSave != "" {
				if avail && matched.Status == TurnCompleted {
					cur.Progress = truncateSummary(answer, 160)
				}
				cur.ResultBytes = resultBytes
				cur.ResultTruncated = resultTruncated
			}
		}
		cur.WriteLockRetained = false
		cur.WriteLockRoot = ""
		cur.WriteLockKey = ""
		cur.WriteLockReason = ""
		cur.AfterVCS = afterVCS
		cur.UpdatedAt = now
		cur.FinishedAt = &now
	}, func(cur *Worker) bool {
		if cur.ActiveTurnID != t.ID {
			return false
		}
		cur.State = WorkerIdle
		cur.ActiveTurnID = ""
		cur.UpdatedAt = now
		return true
	})
	var evicted *residentProc
	if err == nil && workerUpdated {
		if rp, ok := s.residents[w.ID]; ok {
			if curTurn.State == TurnCompleted {
				rp.lastUsedAt = curTurn.UpdatedAt
			} else {
				evicted = rp
				delete(s.residents, w.ID)
			}
		}
	}
	s.mu.Unlock()
	if errors.Is(err, errTurnStateStale) {
		return curTurn, nil
	}
	if err != nil {
		return Turn{}, err
	}
	*t = curTurn
	if workerUpdated {
		*w = curWorker
	}
	s.releaseRetainedWriteLock(t.ID)
	s.closeDetachedResident(evicted)
	s.notifyWaiters(t.ID)
	return curTurn, nil
}

func requireNonTerminalTurn(cur Turn) error {
	if IsTurnTerminal(cur.State) {
		return errTurnStateStale
	}
	return nil
}

func checkCompletionPolicyRevoked(snap harnesses.CollabPolicySnapshot, rt *runningTurn, accessMode string) (bool, string) {
	if !snap.WorkerEnabled || (rt.targetDisableEpoch > 0 && snap.WorkerDisableEpoch != rt.targetDisableEpoch) {
		return true, "Worker harness collaboration authorization was disabled"
	}
	if accessMode == harnesses.AccessWorkspaceWrite && (!snap.AllowWorkspaceWrite || (rt.targetWriteEpoch > 0 && snap.WorkerWriteEpoch != rt.targetWriteEpoch)) {
		return true, "Worker harness workspace_write authorization was disabled"
	}
	if rt.callerID != "" && rt.callerEpoch > 0 {
		if !snap.CallerEnabled || !snap.CallerCredActive || snap.CollabCallerEpoch != rt.callerEpoch {
			return true, "Caller collaboration authorization or credential was revoked or rotated"
		}
	}
	return false, ""
}

func (s *Service) effectiveRevocationLocked(rt *runningTurn, w *Worker) (bool, string) {
	if rt == nil {
		return false, ""
	}
	if rt.revoked {
		return true, firstNonEmptyStr(rt.revokeReason, "Authorization was revoked")
	}
	if s.harnesses != nil && w != nil {
		var rev bool
		var rsn string
		_ = s.harnesses.WithCollabPolicyAdmit(rt.callerID, w.HarnessID, func(snap harnesses.CollabPolicySnapshot) error {
			rev, rsn = checkCompletionPolicyRevoked(snap, rt, w.AccessMode)
			return nil
		})
		if rev {
			rt.revoked = true
			rt.cancelled = true
			rt.revokeReason = rsn
			return true, rsn
		}
	}
	return false, ""
}

func (s *Service) effectiveRevocation(rt *runningTurn, w *Worker) (bool, string) {
	if rt == nil {
		return false, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effectiveRevocationLocked(rt, w)
}

// commitFinalizedTurn commits a terminal turn under s.mu while atomically
// re-verifying live revocation/policy state for ALL active terminal transitions
// so concurrent revocation never publishes a normal answer or partial output.
// On non-stale persistence failure, it queues pendingReconcile inside the same
// critical section with the merged revocation state.
func (s *Service) commitFinalizedTurn(
	rt *runningTurn, w *Worker, t *Turn,
	state, answer, source string, avail bool, partial, bodyToSave, errCode, errMsg string,
	resultBytes int, resultTruncated bool, latestSeq int64, afterVCS *VCSSnapshot, now time.Time,
) (Turn, bool, *residentProc, bool, string, error) {
	checkTurn := requireReconcileState
	if rt != nil {
		checkTurn = requireNonTerminalTurn
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		curTurn       Turn
		workerUpdated bool
		evicted       *residentProc
		revokedCommit = t.RevocationRequested
		revokeReason  = t.RevocationReason
		err           error
	)
	runCommit := func() error {
		resAction := residentActionEvict
		if state == TurnCompleted && !revokedCommit {
			resAction = residentActionTouch
		}
		var cErr error
		curTurn, workerUpdated, evicted, cErr = s.commitTurnAndWorkerLocked(t.ID, w.ID, resAction, checkTurn, func(cur *Turn) {
			if revokedCommit {
				cur.RevocationRequested = true
				cur.RevocationReason = firstNonEmptyStr(cur.RevocationReason, revokeReason, "Authorization was revoked")
				if t.NativeTurnID != "" && cur.NativeTurnID == "" {
					cur.NativeTurnID = t.NativeTurnID
				}
				if latestSeq > cur.LatestCommentarySeq {
					cur.LatestCommentarySeq = latestSeq
				}
				cur.State = TurnCancelledRevoked
				cur.PendingInteraction = nil
				cur.AnswerSource = AnswerSourceNone
				cur.AnswerAvailable = false
				cur.PartialOutput = ""
				cur.Progress = ""
				cur.ResultBytes = 0
				cur.ResultTruncated = false
				cur.ErrorCode = "authorization_revoked"
				cur.ErrorMessage = cur.RevocationReason
			} else {
				cur.State = state
				cur.PendingInteraction = nil
				cur.AnswerSource = source
				cur.AnswerAvailable = avail
				cur.PartialOutput = truncateSummary(partial, 4096)
				cur.ErrorCode = errCode
				cur.ErrorMessage = errMsg
				if t.NativeTurnID != "" && cur.NativeTurnID == "" {
					cur.NativeTurnID = t.NativeTurnID
				}
				if latestSeq > cur.LatestCommentarySeq {
					cur.LatestCommentarySeq = latestSeq
				}
				if bodyToSave != "" {
					if avail && state == TurnCompleted {
						cur.Progress = truncateSummary(answer, 160)
					}
					cur.ResultBytes = resultBytes
					cur.ResultTruncated = resultTruncated
				}
			}
			cur.WriteLockRetained = false
			cur.WriteLockRoot = ""
			cur.WriteLockKey = ""
			cur.WriteLockReason = ""
			cur.AfterVCS = afterVCS
			cur.UpdatedAt = now
			cur.FinishedAt = &now
		}, func(cur *Worker) bool {
			if cur.ActiveTurnID != t.ID {
				return false
			}
			cur.State = WorkerIdle
			cur.ActiveTurnID = ""
			cur.UpdatedAt = now
			return true
		})
		if cErr != nil && !errors.Is(cErr, errTurnStateStale) {
			failMsg := fmt.Sprintf("Failed to persist terminal state (%s): %v", state, cErr)
			if revokedCommit {
				failMsg = fmt.Sprintf("Failed to persist revoked state: %v", cErr)
			}
			s.recordPersistFailureLocked(rt, w.ID, t.ID, w.AccessMode, "state_persist_failed", failMsg, true, "", "", t.NativeTurnID, revokedCommit, revokeReason, false, false, cErr)
		}
		return cErr
	}

	if rt != nil {
		if rt.revoked {
			revokedCommit = true
			revokeReason = firstNonEmptyStr(revokeReason, rt.revokeReason, "Authorization was revoked")
			err = runCommit()
		} else if s.harnesses != nil {
			err = s.harnesses.WithCollabPolicyAdmit(rt.callerID, w.HarnessID, func(snap harnesses.CollabPolicySnapshot) error {
				if rev, rsn := checkCompletionPolicyRevoked(snap, rt, w.AccessMode); rev {
					rt.revoked = true
					rt.cancelled = true
					rt.revokeReason = rsn
					revokedCommit = true
					revokeReason = firstNonEmptyStr(revokeReason, rsn)
				}
				return runCommit()
			})
		} else {
			err = runCommit()
		}
	} else {
		err = runCommit()
	}
	return curTurn, workerUpdated, evicted, revokedCommit, revokeReason, err
}

// commitReconciliationWithEffectiveRevocation merges live revocation state under
// the same s.mu + collaboration-policy lock that commits TurnReconcile (or queues
// pendingReconcile on DB failure), so a concurrent revocation cannot be dropped.
func (s *Service) commitReconciliationWithEffectiveRevocation(
	rt *runningTurn, w *Worker, t *Turn,
	errCode, errMsg string, retainLock bool,
	lockRoot, lockKey string, now time.Time,
) (Turn, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	revFlag := t.RevocationRequested
	revReason := t.RevocationReason
	var (
		curTurn       Turn
		workerUpdated bool
		err           error
	)
	runCommit := func() error {
		var cErr error
		curTurn, workerUpdated, _, cErr = s.commitTurnAndWorkerLocked(t.ID, w.ID, residentActionNone, nil, func(cur *Turn) {
			cur.State = TurnReconcile
			cur.PendingInteraction = nil
			cur.AnswerAvailable = false
			cur.AnswerSource = AnswerSourceNone
			cur.ErrorCode = errCode
			cur.ErrorMessage = errMsg
			if t.NativeTurnID != "" && cur.NativeTurnID == "" {
				cur.NativeTurnID = t.NativeTurnID
			}
			if revFlag {
				cur.RevocationRequested = true
				cur.RevocationReason = firstNonEmptyStr(cur.RevocationReason, revReason, "Authorization was revoked")
			}
			if retainLock && cur.AccessMode == harnesses.AccessWorkspaceWrite {
				cur.WriteLockRetained = true
				if cur.WriteLockRoot == "" {
					cur.WriteLockRoot = lockRoot
				}
				if cur.WriteLockKey == "" {
					cur.WriteLockKey = lockKey
				}
				cur.WriteLockReason = errCode
			} else {
				cur.WriteLockRetained = false
				cur.WriteLockRoot = ""
				cur.WriteLockKey = ""
				cur.WriteLockReason = ""
			}
			cur.UpdatedAt = now
		}, func(cur *Worker) bool {
			if cur.ActiveTurnID != t.ID && cur.ActiveTurnID != "" {
				return false
			}
			cur.State = WorkerReconcile
			cur.ActiveTurnID = t.ID
			cur.UpdatedAt = now
			return true
		})
		if cErr != nil {
			s.recordPersistFailureLocked(rt, w.ID, t.ID, w.AccessMode, errCode, errMsg, retainLock, lockRoot, lockKey, t.NativeTurnID, revFlag, revReason, false, false, cErr)
		} else if rt != nil {
			rt.enteredReconcile = true
		}
		return cErr
	}

	if rt != nil {
		if rt.revoked {
			revFlag = true
			revReason = firstNonEmptyStr(revReason, rt.revokeReason, "Authorization was revoked")
			err = runCommit()
		} else if s.harnesses != nil && w != nil {
			err = s.harnesses.WithCollabPolicyAdmit(rt.callerID, w.HarnessID, func(snap harnesses.CollabPolicySnapshot) error {
				if rev, rsn := checkCompletionPolicyRevoked(snap, rt, w.AccessMode); rev {
					rt.revoked = true
					rt.cancelled = true
					rt.revokeReason = rsn
					revFlag = true
					revReason = firstNonEmptyStr(revReason, rsn)
				}
				return runCommit()
			})
		} else {
			err = runCommit()
		}
	} else {
		err = runCommit()
	}
	return curTurn, workerUpdated, err
}
