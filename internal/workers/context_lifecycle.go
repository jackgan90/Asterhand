package workers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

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

// adjudicateBreakpoint3 commits the 2x2 orthogonal post-dispatch adjudication
// (zeroWrite x processStopConfirmed) in one SQLite transaction.
func (s *Service) adjudicateBreakpoint3(
	rt *runningTurn, w *Worker, t *Turn,
	zeroWrite bool, killErr error,
	turnState, errCode, errMsg string,
	revoked bool, revokeReason string,
) error {
	now := s.now().UTC()
	stopUnconfirmed := killErr != nil
	retainLock := stopUnconfirmed && w.AccessMode == harnesses.AccessWorkspaceWrite
	lockRoot, lockKey := "", ""
	if retainLock {
		lockRoot, lockKey = s.retainTurnWriteLock(rt, w)
	}
	if stopUnconfirmed {
		errCode = "process_stop_unconfirmed"
		errMsg = fmt.Sprintf("%s (process stop unconfirmed: %v)", errMsg, killErr)
	}
	var afterVCS *VCSSnapshot
	if zeroWrite && !stopUnconfirmed {
		afterVCS = CaptureVCSSnapshot(context.Background(), w.WorkspaceRoot)
	}
	latestSeq := s.turnCommentarySeq(rt)
	s.archiveTurnCommentaries(rt, "")

	s.mu.Lock()
	var (
		curTurn       Turn
		curWorker     Worker
		workerUpdated bool
		evicted       *residentProc
		err           error
	)
	runCommit := func() error {
		if revoked && zeroWrite && !stopUnconfirmed {
			turnState = TurnCancelledRevoked
			errCode = "authorization_revoked"
			errMsg = firstNonEmptyStr(revokeReason, "Authorization was revoked")
		}
		var cErr error
		curTurn, curWorker, workerUpdated, cErr = s.store.CommitBreakpoint3(breakpoint3Commit{
			workerID:        w.ID,
			turnID:          t.ID,
			zeroWrite:       zeroWrite,
			stopUnconfirmed: stopUnconfirmed,
			lockRoot:        lockRoot,
			lockKey:         lockKey,
			turnState:       turnState,
			errCode:         errCode,
			errMsg:          errMsg,
			revoked:         revoked,
			revokeReason:    revokeReason,
			nativeTurnID:    t.NativeTurnID,
			afterVCS:        afterVCS,
			latestSeq:       latestSeq,
			now:             now,
		})
		if cErr == nil {
			if rt != nil && (!zeroWrite || stopUnconfirmed) {
				rt.enteredReconcile = true
			}
			if !retainLock {
				if lk, ok := s.writeLocks[t.ID]; ok && lk.retained {
					s.removeWriteLockLocked(t.ID)
				}
			}
			if rp, ok := s.residents[w.ID]; ok {
				evicted = rp
				delete(s.residents, w.ID)
			}
		} else {
			s.recordPersistFailureLocked(rt, w.ID, t.ID, w.AccessMode, errCode, errMsg, retainLock, lockRoot, lockKey, t.NativeTurnID, revoked, revokeReason, true, zeroWrite, cErr)
		}
		return cErr
	}
	if !revoked && t.RevocationRequested {
		revoked = true
		revokeReason = firstNonEmptyStr(revokeReason, t.RevocationReason)
	}
	if revoked {
		err = runCommit()
	} else {
		err = s.withCompletionPolicyLocked(rt, w, func(rev bool, rsn string) error {
			if rev {
				revoked = true
				revokeReason = firstNonEmptyStr(revokeReason, rsn)
			}
			return runCommit()
		})
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	*t = curTurn
	if workerUpdated {
		*w = curWorker
	}
	s.closeDetachedResident(evicted)
	s.notifyWaiters(t.ID)
	return nil
}
