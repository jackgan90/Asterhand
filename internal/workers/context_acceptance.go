package workers

import (
	"errors"
	"fmt"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// handleContextTurnAccepted runs on the adapter's stdout reader goroutine, so
// it MUST NEVER read or mutate the runner's *Worker or *Turn pointers. All
// persistent Worker/Snapshot mutations serialize under s.mu alongside
// SetSessionAutoApproveHuman and commitTurnAndWorker.
func (s *Service) handleContextTurnAccepted(rt *runningTurn, workerID, turnID string, handle ThreadHandle, ev AdapterEvent) {
	if rt == nil {
		return
	}
	if ev.AttemptTurnID == "" || ev.AttemptTurnID != turnID {
		return
	}
	if ev.NativeSessionID == "" || ev.NativeSessionID != handle.NativeSessionID {
		return
	}
	now := s.now().UTC()
	s.mu.Lock()
	if !rt.contextDispatched || rt.contextAccepted {
		s.mu.Unlock()
		return
	}
	if rt.handle == nil || !sameHandle(*rt.handle, handle) {
		s.mu.Unlock()
		return
	}
	expectedEpoch := rt.contextAttemptEpoch
	sid := firstNonEmptyStr(ev.NativeSessionID, rt.contextCandidateSID)
	_, _, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(workerID, turnID, "", sid, expectedEpoch, false, now)
	rt.contextAccepted = true
	rt.contextDeliveredAt = now
	if sid != "" && rt.contextCandidateSID == "" {
		rt.contextCandidateSID = sid
	}
	// While the turn is actively executing, keep any transient ACK persistence
	// retry strictly on rt (flushed by ensureContextAcceptedPersisted at exit)
	// and NEVER insert an active turn into s.pendingReconcile.
	rt.contextAcceptPersisted = err == nil
	s.mu.Unlock()
}

func (s *Service) commitCodexContextAccepted(rt *runningTurn, w *Worker, t *Turn, nativeTurnID string, advanceRunning bool) bool {
	if rt == nil || w.HarnessID != harnesses.HarnessCodex || !s.isContextDispatched(rt) {
		return false
	}
	now := s.now().UTC()
	s.mu.Lock()
	expectedEpoch := rt.contextAttemptEpoch
	candidateSID := rt.contextCandidateSID
	if nativeTurnID != "" && rt.nativeTurnID == "" {
		rt.nativeTurnID = nativeTurnID
	}
	updatedT, updatedW, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(w.ID, t.ID, nativeTurnID, candidateSID, expectedEpoch, advanceRunning, now)
	rt.contextAccepted = true
	rt.contextDeliveredAt = now
	if err != nil {
		rt.contextAcceptPersisted = false
		s.mu.Unlock()
		return true
	}
	rt.contextAcceptPersisted = true
	s.mu.Unlock()
	*t = updatedT
	if updatedW.NativeSessionID != "" {
		w.NativeSessionID = updatedW.NativeSessionID
		w.UpdatedAt = updatedW.UpdatedAt
	}
	return true
}

// ensureContextAcceptedPersisted flushes any Breakpoint 5 in-memory confirmed
// acceptance before a turn transitions to terminal or reconciliation_required,
// ensuring DB recovery during an active turn never loses delivered + SID.
func (s *Service) ensureContextAcceptedPersisted(rt *runningTurn, w *Worker, t *Turn) error {
	if rt == nil {
		return nil
	}
	s.mu.Lock()
	if !rt.contextDispatched || !rt.contextAccepted || rt.contextAcceptPersisted {
		s.mu.Unlock()
		return nil
	}
	deliveredAt := rt.contextDeliveredAt
	if deliveredAt.IsZero() {
		deliveredAt = s.now().UTC()
	}
	nativeTurnID := firstNonEmptyStr(t.NativeTurnID, rt.nativeTurnID)
	_, updatedW, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(w.ID, t.ID, nativeTurnID, rt.contextCandidateSID, rt.contextAttemptEpoch, false, deliveredAt)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	rt.contextAcceptPersisted = true
	delete(s.pendingReconcile, t.ID)
	s.mu.Unlock()
	if updatedW.NativeSessionID != "" {
		w.NativeSessionID = updatedW.NativeSessionID
		w.UpdatedAt = updatedW.UpdatedAt
	}
	return nil
}

func (s *Service) handleLateStartResultWithContext(turnID, workerID, harnessID string, attemptEpoch int, isContextAttempt bool, late turnStartResult) {
	if late.err != nil || late.nativeID == "" {
		return
	}
	if harnessID == harnesses.HarnessCodex && isContextAttempt {
		now := s.now().UTC()
		s.mu.Lock()
		_, _, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(workerID, turnID, late.nativeID, "", attemptEpoch, false, now)
		if err != nil {
			s.pendingLateAcks[turnID] = pendingLateAckInfo{
				turnID:       turnID,
				workerID:     workerID,
				nativeTurnID: late.nativeID,
				attemptEpoch: attemptEpoch,
				deliveredAt:  now,
			}
		} else {
			delete(s.pendingLateAcks, turnID)
		}
		s.mu.Unlock()
		return
	}
	_ = s.updateTurnState(turnID, func(cur *Turn) {
		if cur.NativeTurnID == "" {
			cur.NativeTurnID = late.nativeID
			cur.UpdatedAt = s.now().UTC()
		}
	})
}

func (s *Service) flushPendingLateAck(turnID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushPendingLateAckLocked(turnID)
}

func (s *Service) flushPendingLateAckLocked(turnID string) error {
	la, ok := s.pendingLateAcks[turnID]
	if !ok {
		return nil
	}
	_, _, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(la.workerID, la.turnID, la.nativeTurnID, "", la.attemptEpoch, false, la.deliveredAt)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	delete(s.pendingLateAcks, turnID)
	return nil
}

func (s *Service) flushPendingLateAcksForWorker(workerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tid, la := range s.pendingLateAcks {
		if la.workerID != workerID {
			continue
		}
		_, _, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(la.workerID, la.turnID, la.nativeTurnID, "", la.attemptEpoch, false, la.deliveredAt)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		delete(s.pendingLateAcks, tid)
	}
	return nil
}

func (s *Service) flushAllPendingLateAcks() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for tid, la := range s.pendingLateAcks {
		_, _, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(la.workerID, la.turnID, la.nativeTurnID, "", la.attemptEpoch, false, la.deliveredAt)
		if err == nil || errors.Is(err, ErrNotFound) {
			delete(s.pendingLateAcks, tid)
		} else {
			errs = append(errs, fmt.Errorf("flush late ack %s: %w", tid, err))
		}
	}
	return errors.Join(errs...)
}
