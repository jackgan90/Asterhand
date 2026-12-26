package exec

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
)

func (m *Manager) InitiateTurnStop(turn, reason string) {
	if m == nil || turn == "" {
		return
	}
	if reason == "" {
		reason = "cancelled"
	}
	m.mu.Lock()
	if prev := m.turnStopped[turn]; prev == "" || reason == "runtime_stopped" {
		m.turnStopped[turn] = reason
	}
	var procs []sandbox.SessionProcess
	var cancelFns []context.CancelFunc
	for _, sess := range m.sessions {
		// Exited sessions remain queryable until turn release. Their waiters
		// have already captured the stop reason for the terminal activity.
		if sess.turn != turn || sess.exited {
			continue
		}
		if sess.stopReason == "" || reason == "runtime_stopped" {
			sess.stopReason = reason
		}
		if sess.cancelLaunch != nil {
			cancelFns = append(cancelFns, sess.cancelLaunch)
		}
		sess.fgCancelOnce.Do(func() { close(sess.fgCancelCh) })
		if sess.proc != nil {
			procs = append(procs, sess.proc)
		}
	}
	wakeSched := false
	for _, tk := range m.approvals {
		if tk.scope.Turn == turn && m.cancelApprovalTicketLocked(tk, reason) {
			wakeSched = true
		}
	}
	m.mu.Unlock()
	// Windows keeps the first stop reason. Cancelling the launch context
	// also calls Terminate("cancelled"), which can hide a quota failure.
	for _, proc := range procs {
		proc.Terminate(reason)
	}
	for _, fn := range cancelFns {
		fn()
	}
	if wakeSched && m.host != nil {
		m.host.WakeScheduler()
	}
}

func waitSessionProcessesStopped(proc sandbox.SessionProcess, budget time.Duration) {
	if proc == nil {
		return
	}
	deadline := time.Now().Add(budget)
	for {
		stopped, err := proc.ProcessesStopped()
		if err != nil || stopped || time.Now().After(deadline) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// TurnSettled reports whether every session in turn has exited, drained OS
// process handles/pipes, and completed any detached es_*.json finalization.
func (m *Manager) TurnSettled(turn string) (bool, error) {
	if m == nil || turn == "" {
		return true, nil
	}
	m.mu.Lock()
	for _, tk := range m.approvals {
		if tk.scope.Turn == turn && !tk.settled {
			m.mu.Unlock()
			return false, nil
		}
	}
	for _, tk := range m.resolvedApprovals {
		if tk.scope.Turn == turn && !tk.settled {
			m.mu.Unlock()
			return false, nil
		}
	}
	list := make([]*session, 0)
	for _, sess := range m.sessions {
		if sess.turn == turn {
			if sess.inFgWait || !sess.exited || (sess.detached && !sess.finalized) {
				m.mu.Unlock()
				return false, nil
			}
			list = append(list, sess)
		}
	}
	m.mu.Unlock()
	for _, sess := range list {
		if sess.proc == nil {
			continue
		}
		stopped, err := sess.proc.ProcessesStopped()
		if err != nil {
			return false, err
		}
		if !stopped {
			return false, nil
		}
	}
	return true, nil
}

func (m *Manager) ReleaseTurnSessions(turn string) error {
	if m == nil || turn == "" {
		return nil
	}
	m.mu.Lock()
	var toClose []*session
	for id, sess := range m.sessions {
		if sess.turn == turn {
			sess.slotHeld = false
			toClose = append(toClose, sess)
			delete(m.sessions, id)
		}
	}
	wakeSched := false
	for id, tk := range m.approvals {
		if tk.scope.Turn == turn {
			if m.cancelApprovalTicketLocked(tk, "cancelled") {
				wakeSched = true
			}
			delete(m.fgApprovalsByCall, tk.callID)
			delete(m.approvals, id)
		}
	}
	for id, tk := range m.resolvedApprovals {
		if tk.scope.Turn == turn {
			delete(m.resolvedApprovals, id)
		}
	}
	delete(m.turnCounts, turn)
	delete(m.turnStopped, turn)
	m.mu.Unlock()
	if wakeSched && m.host != nil {
		m.host.WakeScheduler()
	}

	for _, sess := range toClose {
		if sess.proc != nil {
			_ = sess.proc.Close()
		}
		sess.closeLockedFiles()
	}
	return m.CleanupTemp(turn, true)
}

func (m *Manager) StopAll(budget time.Duration) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	turns := map[string]bool{}
	for _, sess := range m.sessions {
		if sess.turn != "" {
			turns[sess.turn] = true
		}
	}
	for _, tk := range m.approvals {
		if tk.scope.Turn != "" {
			turns[tk.scope.Turn] = true
		}
		m.cancelApprovalTicketLocked(tk, "runtime_stopped")
	}
	m.mu.Unlock()
	for turn := range turns {
		m.InitiateTurnStop(turn, "runtime_stopped")
	}

	m.waitAllExecSettled(budget)

	m.mu.Lock()
	toClose := make([]*session, 0, len(m.sessions))
	for id, sess := range m.sessions {
		sess.slotHeld = false
		toClose = append(toClose, sess)
		delete(m.sessions, id)
	}
	for _, tk := range m.approvals {
		m.cancelApprovalTicketLocked(tk, "runtime_stopped")
	}
	m.approvals = map[string]*approvalTicket{}
	m.fgApprovalsByCall = map[string]*approvalTicket{}
	m.resolvedApprovals = map[string]*approvalTicket{}
	m.fgByCall = map[string]*session{}
	m.turnCounts = map[string]int{}
	m.turnStopped = map[string]string{}
	m.canceledCalls = map[string]string{}
	m.mu.Unlock()

	if m.host != nil {
		m.host.StoreActiveExec(0)
		m.host.StoreAwaitingApproval(0)
		m.host.WakeScheduler()
	}
	for _, sess := range toClose {
		if sess.proc != nil {
			_ = sess.proc.Close()
		}
		sess.closeLockedFiles()
	}
	return m.CleanupTemp("", true)
}

func (m *Manager) waitAllExecSettled(budget time.Duration) {
	deadline := time.Now().Add(budget)
	for {
		settled := true
		m.mu.Lock()
		procs := make([]sandbox.SessionProcess, 0, len(m.sessions))
		for _, sess := range m.sessions {
			if sess.inFgWait || !sess.exited || (sess.detached && !sess.finalized) {
				settled = false
				break
			}
			if sess.proc != nil {
				procs = append(procs, sess.proc)
			}
		}
		if settled {
			for _, tk := range m.approvals {
				if !tk.settled {
					settled = false
					break
				}
			}
		}
		if settled {
			for _, tk := range m.resolvedApprovals {
				if !tk.settled {
					settled = false
					break
				}
			}
		}
		waitCh := m.settledNotify
		m.mu.Unlock()
		if settled {
			for _, p := range procs {
				stopped, err := p.ProcessesStopped()
				if err != nil || !stopped {
					settled = false
					break
				}
			}
		}
		if settled || time.Now().After(deadline) {
			return
		}
		step := min(time.Until(deadline), 25*time.Millisecond)
		timer := time.NewTimer(step)
		select {
		case <-waitCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}
