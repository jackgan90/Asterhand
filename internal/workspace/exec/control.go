package exec

import (
	"context"
	"sort"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func (m *Manager) PollExec(ctx context.Context, req contract.ExecPollRequest) (contract.ExecResult, error) {
	h, err := m.host.EnterExecCall(req.CallID, "process_control", false)
	if err != nil {
		return contract.ExecResult{}, err
	}
	defer h.Leave("stat")

	sess, err := m.lookupTurnSession(req.SessionID, h.Scope().Turn)
	if err != nil {
		return contract.ExecResult{}, err
	}

	offset, advanceCursor := m.resolvePollOffset(sess, req.Offset)
	waitDur := clampPollWait(req.WaitMs)
	if waitDur > 0 {
		deadline := time.Now().Add(waitDur)
		for {
			cur := sess.proc.OutputSnapshot(offset, 1)
			select {
			case <-sess.proc.Done():
				goto doneWait
			default:
			}
			if cur.Output != "" {
				break
			}
			rem := time.Until(deadline)
			if rem <= 0 {
				break
			}
			step := min(rem, 40*time.Millisecond)
			timer := time.NewTimer(step)
			select {
			case <-sess.proc.Done():
				timer.Stop()
				goto doneWait
			case <-ctx.Done():
				timer.Stop()
				return contract.ExecResult{}, contract.Fail("cancelled")
			case <-timer.C:
			}
		}
	}
doneWait:
	if sess.proc.ExitInfo().Exited {
		waitSessionProcessesStopped(sess.proc, 500*time.Millisecond)
		m.mu.Lock()
		m.releaseTurnSlotLocked(sess)
		m.mu.Unlock()
	}
	return m.snapshotExecResult(sess, offset, req.Limit, advanceCursor), nil
}

func (m *Manager) ControlExec(req contract.ExecControlRequest) (contract.ExecResult, error) {
	h, err := m.host.EnterExecCall(req.CallID, "process_control", false)
	if err != nil {
		return contract.ExecResult{}, err
	}
	defer h.Leave("stat")

	switch req.Action {
	case "list":
		return m.listTurnExecSessions(h.Scope().Turn), nil
	case "status", "log":
		sess, err := m.lookupTurnSession(req.SessionID, h.Scope().Turn)
		if err != nil {
			return contract.ExecResult{}, err
		}
		if sess.proc.ExitInfo().Exited {
			waitSessionProcessesStopped(sess.proc, 500*time.Millisecond)
			m.mu.Lock()
			m.releaseTurnSlotLocked(sess)
			m.mu.Unlock()
		}
		offset := max(int64(0), req.Offset)
		return m.snapshotExecResult(sess, offset, req.Limit, false), nil
	default:
		return contract.ExecResult{}, contract.Fail("invalid_request")
	}
}

func (m *Manager) KillExec(req contract.ExecKillRequest) (contract.ExecResult, error) {
	if m == nil {
		return contract.ExecResult{}, contract.Fail("not_found")
	}
	reason := req.Reason
	if reason == "" {
		reason = "cancelled"
	}
	if req.SessionID != "" {
		h, err := m.host.EnterExecCall(req.CallID, "process_control", false)
		if err != nil {
			return contract.ExecResult{}, err
		}
		defer h.Leave("stat")

		sess, err := m.lookupTurnSession(req.SessionID, h.Scope().Turn)
		if err != nil {
			return contract.ExecResult{}, err
		}
		m.mu.Lock()
		if sess.stopReason == "" {
			sess.stopReason = reason
		}
		m.mu.Unlock()
		sess.fgCancelOnce.Do(func() { close(sess.fgCancelCh) })
		sess.proc.Terminate(reason)
		select {
		case <-sess.proc.Done():
			waitSessionProcessesStopped(sess.proc, 500*time.Millisecond)
			m.mu.Lock()
			m.releaseTurnSlotLocked(sess)
			m.mu.Unlock()
		case <-time.After(1500 * time.Millisecond):
		}
		return m.snapshotExecResult(sess, -1, contract.MaxExecPollBytes, false), nil
	}
	if req.CallID != "" && m.host.HasActiveCall(req.CallID) {
		m.CancelForegroundCall(req.CallID, reason)
		return contract.ExecResult{Status: "cancelled", Reason: reason}, nil
	}
	return contract.ExecResult{}, contract.Fail("not_found")
}

func (m *Manager) lookupTurnSession(sessionID, turn string) (*session, error) {
	if m == nil || sessionID == "" || turn == "" {
		return nil, contract.Fail("not_found")
	}
	m.mu.Lock()
	sess := m.sessions[sessionID]
	hasProc := sess != nil && sess.turn == turn && sess.proc != nil
	m.mu.Unlock()
	if !hasProc {
		return nil, contract.Fail("not_found")
	}
	return sess, nil
}

func (m *Manager) listTurnExecSessions(turn string) contract.ExecResult {
	m.mu.Lock()
	var items []*session
	for _, sess := range m.sessions {
		if sess.turn == turn && sess.proc != nil {
			items = append(items, sess)
		}
	}
	m.mu.Unlock()
	out := make([]contract.ExecSessionSummary, 0, len(items))
	for _, sess := range items {
		res := m.snapshotExecResult(sess, 0, 0, false)
		out = append(out, contract.ExecSessionSummary{
			SessionID:    sess.id,
			Status:       res.Status,
			ExitCode:     res.ExitCode,
			DurationMs:   res.DurationMs,
			TotalBytes:   res.TotalBytes,
			Truncated:    res.Truncated,
			Escalated:    res.Escalated,
			ApprovalMode: res.ApprovalMode,
			TLSHint:      res.TLSHint,
			Warning:      res.Warning,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return contract.ExecResult{Status: "completed", Sessions: out}
}

func (m *Manager) resolvePollOffset(sess *session, rawOffset *int64) (int64, bool) {
	if rawOffset != nil {
		return max(int64(0), *rawOffset), false
	}
	m.mu.Lock()
	off := sess.pollCursor
	m.mu.Unlock()
	return off, true
}

func clampPollWait(waitMs *int) time.Duration {
	if waitMs == nil {
		return contract.MaxExecHttpPollMs * time.Millisecond
	}
	v := *waitMs
	if v < 0 {
		v = contract.MaxExecHttpPollMs
	}
	if v > contract.MaxExecHttpPollMs {
		v = contract.MaxExecHttpPollMs
	}
	return time.Duration(v) * time.Millisecond
}
