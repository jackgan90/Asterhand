package workspace

import (
	"context"
	"sort"
	"time"
)

func (s *Service) PollExec(ctx context.Context, req ExecPollRequest) (ExecResult, error) {
	_, e, scope, _, _, _, err := s.enterExecCall(req.CallID, "process_control", false)
	if err != nil {
		return ExecResult{}, err
	}
	defer s.leaveCallIO(e, EffectStat, DefaultRoot, "")

	sess, err := s.lookupTurnSession(req.SessionID, scope.Turn)
	if err != nil {
		return ExecResult{}, err
	}

	offset, advanceCursor := s.resolvePollOffset(sess, req.Offset)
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
				return ExecResult{}, fail("cancelled")
			case <-timer.C:
			}
		}
	}
doneWait:
	if sess.proc.ExitInfo().Exited {
		waitSessionProcessesStopped(sess.proc, 500*time.Millisecond)
		s.exec.mu.Lock()
		s.exec.releaseTurnSlotLocked(sess)
		s.exec.mu.Unlock()
	}
	return s.snapshotExecResult(sess, offset, req.Limit, advanceCursor), nil
}

func (s *Service) ControlExec(req ExecControlRequest) (ExecResult, error) {
	_, e, scope, _, _, _, err := s.enterExecCall(req.CallID, "process_control", false)
	if err != nil {
		return ExecResult{}, err
	}
	defer s.leaveCallIO(e, EffectStat, DefaultRoot, "")

	switch req.Action {
	case "list":
		return s.listTurnExecSessions(scope.Turn), nil
	case "status", "log":
		sess, err := s.lookupTurnSession(req.SessionID, scope.Turn)
		if err != nil {
			return ExecResult{}, err
		}
		if sess.proc.ExitInfo().Exited {
			waitSessionProcessesStopped(sess.proc, 500*time.Millisecond)
			s.exec.mu.Lock()
			s.exec.releaseTurnSlotLocked(sess)
			s.exec.mu.Unlock()
		}
		offset := max(int64(0), req.Offset)
		return s.snapshotExecResult(sess, offset, req.Limit, false), nil
	default:
		return ExecResult{}, fail("invalid_request")
	}
}

func (s *Service) KillExec(req ExecKillRequest) (ExecResult, error) {
	m := s.exec
	if m == nil {
		return ExecResult{}, fail("not_found")
	}
	reason := req.Reason
	if reason == "" {
		reason = "cancelled"
	}
	if req.SessionID != "" {
		_, e, scope, _, _, _, err := s.enterExecCall(req.CallID, "process_control", false)
		if err != nil {
			return ExecResult{}, err
		}
		defer s.leaveCallIO(e, EffectStat, DefaultRoot, "")

		sess, err := s.lookupTurnSession(req.SessionID, scope.Turn)
		if err != nil {
			return ExecResult{}, err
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
		return s.snapshotExecResult(sess, -1, MaxExecPollBytes, false), nil
	}
	s.mu.Lock()
	active := s.callsByID[req.CallID]
	s.mu.Unlock()
	if req.CallID != "" && active != nil {
		m.CancelForegroundCall(req.CallID, reason)
		return ExecResult{Status: "cancelled", Reason: reason}, nil
	}
	return ExecResult{}, fail("not_found")
}

func (s *Service) lookupTurnSession(sessionID, turn string) (*execSession, error) {
	if s.exec == nil || sessionID == "" || turn == "" {
		return nil, fail("not_found")
	}
	s.exec.mu.Lock()
	sess := s.exec.sessions[sessionID]
	hasProc := sess != nil && sess.turn == turn && sess.proc != nil
	s.exec.mu.Unlock()
	if !hasProc {
		return nil, fail("not_found")
	}
	return sess, nil
}

func (s *Service) listTurnExecSessions(turn string) ExecResult {
	s.exec.mu.Lock()
	var items []*execSession
	for _, sess := range s.exec.sessions {
		if sess.turn == turn && sess.proc != nil {
			items = append(items, sess)
		}
	}
	s.exec.mu.Unlock()
	out := make([]ExecSessionSummary, 0, len(items))
	for _, sess := range items {
		res := s.snapshotExecResult(sess, 0, 0, false)
		out = append(out, ExecSessionSummary{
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
	sortExecSessionSummaries(out)
	return ExecResult{Status: "completed", Sessions: out}
}

func (s *Service) resolvePollOffset(sess *execSession, rawOffset *int64) (int64, bool) {
	if rawOffset != nil {
		return max(int64(0), *rawOffset), false
	}
	s.exec.mu.Lock()
	off := sess.pollCursor
	s.exec.mu.Unlock()
	return off, true
}

func clampPollWait(waitMs *int) time.Duration {
	if waitMs == nil {
		return MaxExecHttpPollMs * time.Millisecond
	}
	v := *waitMs
	if v < 0 {
		v = MaxExecHttpPollMs
	}
	if v > MaxExecHttpPollMs {
		v = MaxExecHttpPollMs
	}
	return time.Duration(v) * time.Millisecond
}

func sortExecSessionSummaries(items []ExecSessionSummary) {
	sort.Slice(items, func(i, j int) bool { return items[i].SessionID < items[j].SessionID })
}
