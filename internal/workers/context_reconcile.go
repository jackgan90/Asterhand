package workers

import (
	"context"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
)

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
		return s.commitRevokedMatch(w, t, matched, candidateSID, expectedEpoch, now)
	}
	return s.commitTerminalMatch(w, t, matched, candidateSID, expectedEpoch, now)
}

func (s *Service) commitRevokedMatch(w *Worker, t *Turn, matched NativeTurnRecord, candidateSID string, expectedEpoch int, now time.Time) (Turn, error) {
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

func (s *Service) commitTerminalMatch(w *Worker, t *Turn, matched NativeTurnRecord, candidateSID string, expectedEpoch int, now time.Time) (Turn, error) {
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
