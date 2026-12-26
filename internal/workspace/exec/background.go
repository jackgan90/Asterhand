package exec

import (
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func (m *Manager) detachExec(sess *session) (contract.ExecResult, bool, error) {
	m.mu.Lock()
	stopping := m.turnStopped[sess.turn] != "" || sess.stopReason != ""
	m.mu.Unlock()
	if stopping {
		res, err := m.abortSyncExec(sess)
		return res, false, err
	}

	if err := m.host.PersistDetachedStart(sess.id, sess.scope, sess.summary, sess.started); err != nil {
		res, _ := m.abortSyncExec(sess)
		return res, false, err
	}

	slice := sess.proc.OutputSnapshot(0, contract.MaxExecPollBytes)
	m.mu.Lock()
	delete(m.fgByCall, sess.callID)
	sess.detached = true
	sess.inFgWait = false
	sess.pollCursor = slice.NextOffset
	sess.activeDec = true
	meta := sess.approvalMetaLocked()
	// Publish the active count before the exit waiter can decrement it.
	m.host.AddActiveExec(1)
	close(sess.detachCh)
	m.mu.Unlock()

	return contract.ExecResult{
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

func (m *Manager) waitDetachedSession(sess *session) {
	<-sess.detachCh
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

	unsafe, recErr := m.host.ReconcileAfterExec(sess.turn, false)

	m.mu.Lock()
	sess.unsafeLinks = unsafe
	m.mu.Unlock()

	state, detail := classifyExecTerminal(info, stopReason, unsafe, recErr)
	m.host.PersistDetachedTerminal(sess.id, sess.scope, sess.summary, sess.started, state, detail)

	m.mu.Lock()
	sess.finalized = true
	if sess.activeDec {
		sess.activeDec = false
		m.host.AddActiveExec(-1)
	}
	m.broadcastSettledLocked()
	m.mu.Unlock()
	m.host.WakeScheduler()
}
