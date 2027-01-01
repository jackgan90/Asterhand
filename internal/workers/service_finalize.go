package workers

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (s *Service) finalizeRevoked(rt *runningTurn, w *Worker, t *Turn, reason, nativeTurnID string) (bool, error) {
	now := s.now().UTC()
	afterVCS := CaptureVCSSnapshot(context.Background(), w.WorkspaceRoot)
	latestSeq := s.turnCommentarySeq(rt)
	s.archiveTurnCommentaries(rt, "", nil)
	checkTurn := requireNonTerminalTurn
	if rt == nil {
		checkTurn = requireReconcileState
	}
	if err := s.ensureContextAcceptedPersisted(rt, w, t); err != nil {
		s.recordPersistFailure(rt, w, t, "state_persist_failed", fmt.Sprintf("Failed to flush confirmed context acceptance: %v", err), true, "", "", nativeTurnID, true, reason, err)
		return false, err
	}
	curTurn, workerUpdated, evicted, err := s.commitTurnAndWorker(t.ID, w.ID, residentActionEvict, checkTurn, func(cur *Turn) {
		cur.RevocationRequested = true
		cur.RevocationReason = reason
		if nativeTurnID != "" && cur.NativeTurnID == "" {
			cur.NativeTurnID = nativeTurnID
		} else if t.NativeTurnID != "" && cur.NativeTurnID == "" {
			cur.NativeTurnID = t.NativeTurnID
		}
		if latestSeq > cur.LatestCommentarySeq {
			cur.LatestCommentarySeq = latestSeq
		}
		cur.State = TurnCancelledRevoked
		cur.AnswerAvailable = false
		cur.AnswerSource = AnswerSourceNone
		cur.ErrorCode = "authorization_revoked"
		cur.ErrorMessage = reason
		cur.PendingInteraction = nil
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
	if err != nil {
		if errors.Is(err, errTurnStateStale) {
			*t = curTurn
			return false, nil
		}
		s.recordPersistFailure(rt, w, t, "state_persist_failed", fmt.Sprintf("Failed to persist revoked state: %v", err), true, "", "", nativeTurnID, true, reason, err)
		return false, err
	}
	*t = curTurn
	if workerUpdated {
		w.State = WorkerIdle
		w.ActiveTurnID = ""
		w.UpdatedAt = now
	}
	s.closeDetachedResident(evicted)
	s.notifyWaiters(t.ID)
	return true, nil
}

func (s *Service) finalizeTurn(rt *runningTurn, w *Worker, t *Turn, state string, items []NativeItem, errCode, errMsg string) (bool, error) {
	now := s.now().UTC()
	if state == "" {
		state = TurnFailed
	}
	if rt == nil {
		cur, err := s.store.GetTurn(t.ID)
		if err != nil {
			return false, err
		}
		if cur.State != TurnReconcile {
			*t = cur
			return false, nil
		}
	}
	answer, source, avail, partial, answerItemIDs := selectFinalAnswerWithItems(state, items)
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
			s.recordPersistFailure(rt, w, t, "state_persist_failed", fmt.Sprintf("Failed to persist turn result: %v", err), true, "", "", t.NativeTurnID, false, "", err)
			return false, err
		}
		resultBytes = n
		resultTruncated = trunc
	}
	afterVCS := CaptureVCSSnapshot(context.Background(), w.WorkspaceRoot)
	latestSeq := s.turnCommentarySeq(rt)
	archivedAnswer := ""
	if state == TurnCompleted && avail {
		archivedAnswer = answer
	}
	s.archiveTurnCommentaries(rt, archivedAnswer, answerItemIDs)

	if err := s.ensureContextAcceptedPersisted(rt, w, t); err != nil {
		s.recordPersistFailure(rt, w, t, "state_persist_failed", fmt.Sprintf("Failed to flush confirmed context acceptance: %v", err), true, "", "", t.NativeTurnID, false, "", err)
		return false, err
	}
	curTurn, workerUpdated, evicted, _, _, err := s.commitFinalizedTurn(
		rt, w, t, state, answer, source, avail, partial, answerItemIDs, bodyToSave, errCode, errMsg,
		resultBytes, resultTruncated, latestSeq, afterVCS, now,
	)
	if err != nil {
		if errors.Is(err, errTurnStateStale) {
			*t = curTurn
			return false, nil
		}
		return false, err
	}
	*t = curTurn
	if workerUpdated {
		w.State = WorkerIdle
		w.ActiveTurnID = ""
		w.UpdatedAt = now
	}
	s.closeDetachedResident(evicted)
	s.notifyWaiters(t.ID)
	return true, nil
}

func (s *Service) enterReconciliation(rt *runningTurn, w *Worker, t *Turn, errCode, errMsg string) error {
	return s.enterReconciliationInternal(rt, w, t, errCode, errMsg, false)
}

func (s *Service) enterReconciliationRetained(rt *runningTurn, w *Worker, t *Turn, errCode, errMsg string) error {
	return s.enterReconciliationInternal(rt, w, t, errCode, errMsg, true)
}

func (s *Service) retainTurnWriteLock(rt *runningTurn, w *Worker) (string, string) {
	lockRoot, lockKey := w.WorkspaceRoot, w.WorktreeKey
	if rt != nil {
		if rt.workspaceRoot != "" {
			lockRoot = rt.workspaceRoot
		}
		if rt.worktreeKey != "" {
			lockKey = rt.worktreeKey
		}
		s.retainWriteLock(rt.turnID)
	}
	return lockRoot, lockKey
}

func (s *Service) enterReconciliationInternal(rt *runningTurn, w *Worker, t *Turn, errCode, errMsg string, retainLock bool) error {
	now := s.now().UTC()
	lockRoot := ""
	lockKey := ""
	if retainLock && w.AccessMode == harnesses.AccessWorkspaceWrite {
		lockRoot, lockKey = s.retainTurnWriteLock(rt, w)
	}
	if err := s.ensureContextAcceptedPersisted(rt, w, t); err != nil {
		s.recordPersistFailure(rt, w, t, errCode, errMsg, retainLock, lockRoot, lockKey, t.NativeTurnID, t.RevocationRequested, t.RevocationReason, err)
		return err
	}
	curTurn, workerUpdated, err := s.commitReconciliationWithEffectiveRevocation(rt, w, t, errCode, errMsg, retainLock, lockRoot, lockKey, now)
	if err != nil {
		return err
	}
	*t = curTurn
	if workerUpdated {
		w.State = WorkerReconcile
		w.ActiveTurnID = t.ID
		w.UpdatedAt = now
	}
	s.notifyWaiters(t.ID)
	return nil
}

func (s *Service) releaseTurnLocks(rt *runningTurn) {
	s.mu.Lock()
	syncAndClear := func() {
		if rt.enteredReconcile && rt.revoked {
			reason := firstNonEmpty(rt.revokeReason, "Authorization was revoked")
			if !s.contextDelivery.markPendingReconcileRevokedLocked(rt.turnID, reason) {
				if err := s.store.MarkReconcileTurnRevoked(rt.turnID, reason, s.now().UTC()); err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, errTurnStateStale) {
					s.contextDelivery.setPendingReconcileLocked(rt.turnID, pendingReconcileInfo{
						turnID:       rt.turnID,
						workerID:     rt.workerID,
						revoked:      true,
						revokeReason: reason,
					})
				}
			}
		}
		delete(s.activeTurns, rt.turnID)
		if s.workerTurn[rt.workerID] == rt.turnID {
			delete(s.workerTurn, rt.workerID)
		}
		if lk, ok := s.writeLocks[rt.turnID]; ok && !lk.retained {
			s.removeWriteLockLocked(rt.turnID)
		}
	}
	if rt.enteredReconcile && !rt.revoked && s.harnesses != nil {
		_ = s.harnesses.WithCollabPolicyAdmit(rt.callerID, rt.harnessID, func(snap harnesses.CollabPolicySnapshot) error {
			if rev, rsn := checkCompletionPolicyRevoked(snap, rt, rt.accessMode); rev {
				rt.revoked = true
				rt.cancelled = true
				rt.revokeReason = rsn
			}
			syncAndClear()
			return nil
		})
	} else {
		syncAndClear()
	}
	s.mu.Unlock()
	// ActiveTurnsSnapshot must no longer include this runner. A turn needing
	// reconciliation remains visible through the persisted non-terminal list.
	s.notifyActiveTurnsChanged()
}
