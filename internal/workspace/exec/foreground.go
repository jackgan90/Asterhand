package exec

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func (m *Manager) runForegroundExecWait(ctx context.Context, h CallHandle, sess *session, yieldDur time.Duration) (contract.ExecResult, bool, error) {
	if yieldDur == 0 {
		if ctx.Err() != nil {
			res, err := m.abortSyncExec(sess)
			return res, false, err
		}
		select {
		case <-sess.proc.Done():
			res, err := m.finishSyncExec(sess)
			return res, false, err
		case <-sess.fgCancelCh:
			res, err := m.abortSyncExec(sess)
			return res, false, err
		case <-ctx.Done():
			res, err := m.abortSyncExec(sess)
			return res, false, err
		default:
			if h.IsAdmissionClosed() {
				res, err := m.abortSyncExec(sess)
				return res, false, err
			}
			return m.detachExec(sess)
		}
	}
	timer := time.NewTimer(yieldDur)
	defer timer.Stop()
	select {
	case <-sess.proc.Done():
		res, err := m.finishSyncExec(sess)
		return res, false, err
	case <-sess.fgCancelCh:
		res, err := m.abortSyncExec(sess)
		return res, false, err
	case <-ctx.Done():
		res, err := m.abortSyncExec(sess)
		return res, false, err
	case <-timer.C:
		if h.IsAdmissionClosed() {
			res, err := m.abortSyncExec(sess)
			return res, false, err
		}
		return m.detachExec(sess)
	}
}

func (m *Manager) finishSyncExec(sess *session) (contract.ExecResult, error) {
	waitSessionProcessesStopped(sess.proc, 1500*time.Millisecond)
	sess.closeLockedFiles()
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

	unsafe, recErr := m.host.ReconcileAfterExec(sess.turn, false)
	m.mu.Lock()
	sess.unsafeLinks = unsafe
	m.mu.Unlock()
	res := buildExecResult(sess, stopReason, meta)
	if recErr != nil {
		return res, recErr
	}
	return res, nil
}

func (m *Manager) abortSyncExec(sess *session) (contract.ExecResult, error) {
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

	_, _ = m.host.ReconcileAfterExec(sess.turn, false)
	return contract.ExecResult{}, contract.Fail(reason)
}
