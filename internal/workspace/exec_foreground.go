package workspace

import (
	"context"
	"time"
)

func (s *Service) runForegroundExecWait(ctx context.Context, e *schedEntry, sess *execSession, yieldDur time.Duration) (ExecResult, bool, error) {
	if yieldDur == 0 {
		if ctx.Err() != nil {
			res, err := s.abortSyncExec(sess)
			return res, false, err
		}
		select {
		case <-sess.proc.Done():
			res, err := s.finishSyncExec(sess)
			return res, false, err
		case <-sess.fgCancelCh:
			res, err := s.abortSyncExec(sess)
			return res, false, err
		case <-ctx.Done():
			res, err := s.abortSyncExec(sess)
			return res, false, err
		default:
			if e.isAdmissionClosed(s.sched) {
				res, err := s.abortSyncExec(sess)
				return res, false, err
			}
			return s.detachExec(sess)
		}
	}
	timer := time.NewTimer(yieldDur)
	defer timer.Stop()
	select {
	case <-sess.proc.Done():
		res, err := s.finishSyncExec(sess)
		return res, false, err
	case <-sess.fgCancelCh:
		res, err := s.abortSyncExec(sess)
		return res, false, err
	case <-ctx.Done():
		res, err := s.abortSyncExec(sess)
		return res, false, err
	case <-timer.C:
		if e.isAdmissionClosed(s.sched) {
			res, err := s.abortSyncExec(sess)
			return res, false, err
		}
		return s.detachExec(sess)
	}
}

func (s *Service) finishSyncExec(sess *execSession) (ExecResult, error) {
	waitSessionProcessesStopped(sess.proc, 1500*time.Millisecond)
	sess.closeLockedFiles()
	m := s.exec
	m.mu.Lock()
	delete(m.fgByCall, sess.callID)
	sess.exited = true
	sess.inFgWait = false
	m.releaseTurnSlotLocked(sess)
	stopReason := sess.stopReason
	meta := sess.approvalMetaLocked()
	close(sess.detachCh)
	m.broadcastSettledLocked()
	m.mu.Unlock()

	unsafe, _, recErr := s.reconcileAfterExec(sess.turn, false)
	m.mu.Lock()
	sess.unsafeLinks = unsafe
	m.mu.Unlock()
	res := buildExecResult(sess, stopReason, meta)
	if recErr != nil {
		return res, recErr
	}
	return res, nil
}

func (s *Service) abortSyncExec(sess *execSession) (ExecResult, error) {
	m := s.exec
	m.mu.Lock()
	if sess.stopReason == "" {
		sess.stopReason = "cancelled"
	}
	reason := sess.stopReason
	m.mu.Unlock()

	sess.proc.Terminate(reason)
	select {
	case <-sess.proc.Done():
	case <-time.After(3 * time.Second):
	}
	waitSessionProcessesStopped(sess.proc, 1500*time.Millisecond)
	sess.closeLockedFiles()

	m.mu.Lock()
	delete(m.fgByCall, sess.callID)
	sess.exited = true
	sess.inFgWait = false
	m.releaseTurnSlotLocked(sess)
	close(sess.detachCh)
	m.broadcastSettledLocked()
	m.mu.Unlock()

	_, _, _ = s.reconcileAfterExec(sess.turn, false)
	return ExecResult{}, fail(reason)
}
