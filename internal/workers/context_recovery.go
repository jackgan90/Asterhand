package workers

import (
	"time"

	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (s *Service) recordPersistFailureWithContext(
	rt *runningTurn, w *Worker, t *Turn,
	errCode, errMsg string, retainLock bool,
	lockRoot, lockKey, nativeTurnID string,
	revoked bool, revokeReason string,
	ctxAttempt, ctxZeroWrite bool,
	persistErr error,
) {
	if rt == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !revoked && t != nil && t.RevocationRequested {
		revoked = true
		revokeReason = firstNonEmptyStr(revokeReason, t.RevocationReason)
	}
	if !revoked {
		if rev, rsn := s.effectiveRevocationLocked(rt, w); rev {
			revoked = true
			revokeReason = firstNonEmptyStr(revokeReason, rsn)
		}
	}
	s.recordPersistFailureLocked(rt, w.ID, t.ID, w.AccessMode, errCode, errMsg, retainLock, lockRoot, lockKey, nativeTurnID, revoked, revokeReason, ctxAttempt, ctxZeroWrite, persistErr)
}

func (s *Service) recordPersistFailureLocked(
	rt *runningTurn, workerID, turnID, accessMode string,
	errCode, errMsg string, retainLock bool,
	lockRoot, lockKey, nativeTurnID string,
	revoked bool, revokeReason string,
	ctxAttempt, ctxZeroWrite bool,
	persistErr error,
) {
	if rt == nil {
		return
	}
	rt.enteredReconcile = true
	shouldRetain := retainLock && accessMode == harnesses.AccessWorkspaceWrite
	if lockRoot == "" {
		lockRoot = rt.workspaceRoot
	}
	if lockKey == "" {
		lockKey = rt.worktreeKey
	}
	if persistErr != nil && rt.persistErr == nil {
		rt.persistErr = persistErr
	}
	if shouldRetain {
		if lk, ok := s.writeLocks[rt.turnID]; ok {
			lk.retained = true
			s.writeLocks[rt.turnID] = lk
		}
	}
	info := pendingReconcileInfo{
		turnID:           turnID,
		workerID:         workerID,
		errCode:          errCode,
		errMsg:           errMsg,
		retainLock:       shouldRetain,
		lockRoot:         lockRoot,
		lockKey:          lockKey,
		nativeTurnID:     nativeTurnID,
		revoked:          revoked,
		revokeReason:     revokeReason,
		contextAttempt:   ctxAttempt || rt.contextDispatched,
		contextAccepted:  rt.contextAccepted,
		contextZeroWrite: ctxZeroWrite && !rt.contextAccepted,
		attemptEpoch:     rt.contextAttemptEpoch,
		attemptNativeSID: rt.contextCandidateSID,
		deliveredAt:      rt.contextDeliveredAt,
	}
	s.pendingReconcile[turnID] = info
}

func (s *Service) protectedSnapshotWorkersLocked() []string {
	seen := map[string]bool{}
	var out []string
	for wid := range s.workerTurn {
		if !seen[wid] {
			seen[wid] = true
			out = append(out, wid)
		}
	}
	for _, pr := range s.pendingReconcile {
		if pr.workerID != "" && !seen[pr.workerID] {
			seen[pr.workerID] = true
			out = append(out, pr.workerID)
		}
	}
	for _, la := range s.pendingLateAcks {
		if la.workerID != "" && !seen[la.workerID] {
			seen[la.workerID] = true
			out = append(out, la.workerID)
		}
	}
	return out
}

func (s *Service) pruneContextSnapshots(now time.Time) {
	s.mu.Lock()
	protected := s.protectedSnapshotWorkersLocked()
	s.mu.Unlock()
	_ = s.store.PruneContextSnapshots(now, protected)
}

func (s *Service) startupContextRecovery(now time.Time) error {
	contexts.CleanupStaleMirrorDirs()
	if err := s.store.RecoverStartupDispatchedSnapshots(now); err != nil {
		return err
	}
	s.pruneContextSnapshots(now)
	return nil
}
