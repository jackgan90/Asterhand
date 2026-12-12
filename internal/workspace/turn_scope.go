package workspace

import (
	"time"
)

func (s *Service) AcquireTurn(turn, policy string) error {
	return s.AcquireTurnScope(Scope{Turn: turn, Policy: policy})
}

func (s *Service) AcquireTurnScope(scope Scope) error {
	s.mu.Lock()
	turn := scope.Turn
	if !s.enabled || scope.Policy != s.policy || !platformSupported() {
		s.mu.Unlock()
		return fail("not_authorized")
	}
	if s.blocked {
		s.mu.Unlock()
		return fail("reconciliation_required")
	}
	if s.turn == turn && turn != "" {
		s.mu.Unlock()
		return nil
	}
	if !validStrictID(turn) || s.turn != "" || s.publicMutating || len(s.callsByID) > 0 {
		s.mu.Unlock()
		return fail("busy")
	}
	s.turn, s.scope, s.calls, s.turnCancelled = turn, scope, 0, false
	s.platformClosed = s.platformShutdown
	execMgr := s.exec
	s.mu.Unlock()

	if execMgr != nil {
		execMgr.clearTurnForStart(turn)
		if err := execMgr.PrepareAndClean(); err != nil {
			s.mu.Lock()
			if s.turn == turn {
				s.turn = ""
			}
			s.mu.Unlock()
			return err
		}
	}
	return nil
}

// ReleaseTurn requires a trusted adapter's proof of native termination.
func (s *Service) ReleaseTurn(turn string, stopped bool) error {
	s.mu.Lock()
	if s.turn != turn {
		s.mu.Unlock()
		return nil
	}
	if !stopped {
		s.mu.Unlock()
		return fail("cleanup_pending")
	}
	readIDs := s.closeTurnAdmissionLocked(turn, "turn_released", true)
	s.closeAdmissionsLocked("turn_released", func(e *schedEntry) bool { return e.scope.Turn == turn && isPlatformTool(e.tool) })
	execMgr := s.exec
	s.mu.Unlock()
	readErr := s.finishStoppedNonBlockingCalls(readIDs, "turn_released")

	var settleErr error
	if execMgr != nil {
		execMgr.InitiateTurnStop(turn, "cancelled")
		var settled bool
		settled, settleErr = execMgr.TurnSettled(turn)
		if !settled {
			return fail("cleanup_pending")
		}
	}

	if err := s.finishPlatformTurn(turn, "turn_released"); err != nil {
		return err
	}
	s.mu.Lock()
	if s.turn != turn {
		s.mu.Unlock()
		return nil
	}

	if s.sched.hasActiveTurnCalls(turn) || len(s.callsByID) > 0 {
		s.mu.Unlock()
		return fail("cleanup_pending")
	}
	scope := s.scope
	s.mu.Unlock()

	_, _, recErr := s.reconcileAfterExec(turn, true)
	var relErr error
	if execMgr != nil {
		relErr = execMgr.ReleaseTurnSessions(turn)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn != turn {
		return nil
	}
	s.sched.forgetTurnBatches(turn)
	if settleErr != nil || recErr != nil || relErr != nil {
		s.recordReleaseUnknownLocked(turn, scope, settleErr, recErr, relErr)
	}
	s.turn = ""
	return readErr
}

func (s *Service) recordReleaseUnknownLocked(turn string, scope Scope, errs ...error) {
	s.blocked = true
	for _, op := range s.records {
		if op.Scope.Turn == turn && op.State == "unknown" {
			return
		}
	}
	code := "io_error"
	for _, err := range errs {
		if err != nil {
			code = Code(err)
			break
		}
	}
	id := "rel_" + turn
	if len(id) > 150 {
		id = id[:150]
	}
	s.sequence++
	op := Operation{
		ID:          id,
		Scope:       scope,
		Tool:        "exec_command",
		Fingerprint: "release:" + turn,
		Sequence:    s.sequence,
		Started:     time.Now().UTC(),
		Finished:    time.Now().UTC(),
		State:       "unknown",
		Phase:       PhaseTerminal,
		Detail:      code,
		Changes:     []Change{},
	}
	if raw, err := s.persist(op); err == nil {
		s.journalSizes[id] = int64(len(raw))
	}
	s.records[id] = publicOperation(op)
}

func (sc *scheduler) hasActiveTurnCalls(turn string) bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for _, e := range sc.entries {
		if !e.system && e.scope.Turn == turn && e.phase != PhaseTerminal {
			return true
		}
	}
	return false
}

func (sc *scheduler) forgetTurnBatches(turn string) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for id, b := range sc.batches {
		if b.scope.Turn == turn {
			delete(sc.batches, id)
		}
	}
}
