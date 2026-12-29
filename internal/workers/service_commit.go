package workers

import (
	"errors"
	"fmt"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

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
		return true, firstNonEmpty(rt.revokeReason, "Authorization was revoked")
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

// The caller holds s.mu. Keep the policy lock across the actual commit:
// sampling revocation before entering the transaction would leave a gap.
func (s *Service) withCompletionPolicyLocked(rt *runningTurn, w *Worker, commit func(bool, string) error) error {
	if rt == nil {
		return commit(false, "")
	}
	if rt.revoked {
		return commit(true, firstNonEmpty(rt.revokeReason, "Authorization was revoked"))
	}
	if s.harnesses == nil || w == nil {
		return commit(false, "")
	}
	return s.harnesses.WithCollabPolicyAdmit(rt.callerID, w.HarnessID, func(snap harnesses.CollabPolicySnapshot) error {
		revoked, reason := checkCompletionPolicyRevoked(snap, rt, w.AccessMode)
		if revoked {
			rt.revoked = true
			rt.cancelled = true
			rt.revokeReason = reason
		}
		return commit(revoked, reason)
	})
}

// commitFinalizedTurn commits a terminal turn under s.mu while atomically
// re-verifying live revocation/policy state for ALL active terminal transitions
// so concurrent revocation never publishes a normal answer or partial output.
// On non-stale persistence failure, it queues pendingReconcile inside the same
// critical section with the merged revocation state.
func (s *Service) commitFinalizedTurn(
	rt *runningTurn, w *Worker, t *Turn,
	state, answer, source string, avail bool, partial string, answerItemIDs []string, bodyToSave, errCode, errMsg string,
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
	)
	err := s.withCompletionPolicyLocked(rt, w, func(revoked bool, reason string) error {
		if revoked {
			revokedCommit = true
			revokeReason = firstNonEmpty(revokeReason, reason)
		}
		resAction := residentActionEvict
		if state == TurnCompleted && !revokedCommit {
			resAction = residentActionTouch
		}
		var cErr error
		curTurn, workerUpdated, evicted, cErr = s.commitTurnAndWorkerLocked(t.ID, w.ID, resAction, checkTurn, func(cur *Turn) {
			if revokedCommit {
				cur.RevocationRequested = true
				cur.RevocationReason = firstNonEmpty(cur.RevocationReason, revokeReason, "Authorization was revoked")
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
				cur.panelAnswerItemIDs = answerItemIDs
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
	})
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
	)
	err := s.withCompletionPolicyLocked(rt, w, func(revoked bool, reason string) error {
		if revoked {
			revFlag = true
			revReason = firstNonEmpty(revReason, reason)
		}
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
				cur.RevocationReason = firstNonEmpty(cur.RevocationReason, revReason, "Authorization was revoked")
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
	})
	return curTurn, workerUpdated, err
}
