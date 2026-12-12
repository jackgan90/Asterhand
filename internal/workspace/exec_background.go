package workspace

import (
	"time"
)

func (s *Service) detachExec(sess *execSession) (ExecResult, bool, error) {
	m := s.exec
	m.mu.Lock()
	stopping := m.turnStopped[sess.turn] != "" || sess.stopReason != ""
	m.mu.Unlock()
	if stopping {
		res, err := s.abortSyncExec(sess)
		return res, false, err
	}

	s.mu.Lock()
	s.sequence++
	bgOp := Operation{
		ID:          sess.id,
		Scope:       sess.scope,
		Tool:        "exec_command",
		Summary:     sess.summary,
		Fingerprint: "exec:" + sess.id,
		Sequence:    s.sequence,
		Started:     sess.started,
		State:       "started",
		Phase:       PhaseRunning,
		Changes:     []Change{},
	}
	s.mu.Unlock()

	raw, err := s.persist(bgOp)
	if err != nil {
		res, _ := s.abortSyncExec(sess)
		return res, false, err
	}

	s.mu.Lock()
	s.pinJournalLocked(sess.id)
	s.journalSizes[sess.id] = int64(len(raw))
	s.records[sess.id] = publicOperation(bgOp)
	s.mu.Unlock()

	slice := sess.proc.OutputSnapshot(0, MaxExecPollBytes)
	m.mu.Lock()
	delete(m.fgByCall, sess.callID)
	sess.detached = true
	sess.inFgWait = false
	sess.pollCursor = slice.NextOffset
	sess.activeDec = true
	meta := sess.approvalMetaLocked()
	// Publish the active count before the exit waiter can decrement it.
	s.sched.activeExec.Add(1)
	close(sess.detachCh)
	m.mu.Unlock()

	return ExecResult{
		Status:           "running",
		SessionID:        sess.id,
		Output:           slice.Output,
		NextOffset:       slice.NextOffset,
		TotalBytes:       slice.TotalBytes,
		Truncated:        slice.Truncated,
		Escalated:        sess.escalated,
		ApprovalMode:     meta.approvalMode,
		UserApproved:     meta.userApproved,
		ApprovalDecision: meta.approvalDecision,
		ApprovalWaitMs:   meta.approvalWaitMs,
	}, true, nil
}

func (s *Service) waitDetachedSession(sess *execSession) {
	<-sess.detachCh
	m := s.exec
	m.mu.Lock()
	detached := sess.detached
	m.mu.Unlock()
	if !detached {
		return
	}
	<-sess.proc.Done()
	waitSessionProcessesStopped(sess.proc, 1500*time.Millisecond)
	sess.closeLockedFiles()
	info := sess.proc.ExitInfo()

	m.mu.Lock()
	sess.exited = true
	// Exit frees a process slot. Keep activeExec until reconciliation and
	// terminal activity recording finish, even if no one polls the session.
	m.releaseTurnSlotLocked(sess)
	stopReason := sess.stopReason
	m.mu.Unlock()

	unsafe, _, recErr := s.reconcileAfterExec(sess.turn, false)

	m.mu.Lock()
	sess.unsafeLinks = unsafe
	m.mu.Unlock()

	state, detail := classifyExecTerminal(info, stopReason, unsafe, recErr)
	s.persistDetachedTerminal(sess, state, detail)

	m.mu.Lock()
	sess.finalized = true
	if sess.activeDec {
		sess.activeDec = false
		if s.sched.activeExec.Add(-1) < 0 {
			s.sched.activeExec.Store(0)
		}
	}
	m.broadcastSettledLocked()
	m.mu.Unlock()
	s.sched.wake()
}

func (s *Service) persistDetachedTerminal(sess *execSession, state, detail string) {
	s.mu.Lock()
	op, exists := s.records[sess.id]
	if !exists {
		op = Operation{
			ID:          sess.id,
			Scope:       sess.scope,
			Tool:        "exec_command",
			Summary:     sess.summary,
			Fingerprint: "exec:" + sess.id,
			Started:     sess.started,
			Changes:     []Change{},
		}
	}
	if op.State != "started" && state != "unknown" {
		if s.reservedActivityBytes >= MaxOperationBytes {
			s.reservedActivityBytes -= MaxOperationBytes
		} else {
			s.reservedActivityBytes = 0
		}
		s.unpinJournalLocked(sess.id)
		_ = s.pruneLocked()
		s.mu.Unlock()
		return
	}
	op.State = state
	op.Phase = PhaseTerminal
	op.WaitReason = ""
	op.Detail = detail
	op.Finished = time.Now().UTC()
	s.sequence++
	op.Sequence = s.sequence
	s.mu.Unlock()

	raw, persistErr := s.persist(op)
	if persistErr != nil {
		op.State = "unknown"
	}

	s.mu.Lock()
	if cur, ok := s.records[sess.id]; !ok || cur.State == "started" || op.State == "unknown" {
		if op.Sequence < s.sequence {
			s.sequence++
			op.Sequence = s.sequence
		}
		if persistErr == nil {
			s.journalSizes[sess.id] = int64(len(raw))
		}
		s.records[sess.id] = publicOperation(op)
		if op.State == "unknown" {
			s.blocked = true
			s.closeOtherModifyingAdmissionsLocked(sess.id)
		}
	}
	if s.reservedActivityBytes >= MaxOperationBytes {
		s.reservedActivityBytes -= MaxOperationBytes
	} else {
		s.reservedActivityBytes = 0
	}
	s.unpinJournalLocked(sess.id)
	_ = s.pruneLocked()
	s.mu.Unlock()
}
