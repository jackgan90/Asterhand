package workers

import (
	"strings"
	"time"
)

func (s *Service) handleTurnAdapterEvent(rt *runningTurn, w *Worker, t *Turn, ev AdapterEvent) {
	now := s.now().UTC()
	sz := ev.Bytes
	if sz <= 0 {
		sz = len(ev.Summary)
	}
	s.mu.Lock()
	rt.lastEventAt = now
	rt.streamEvents++
	if sz > 0 {
		rt.streamBytes += int64(sz)
	}
	if rt.preview != nil {
		rt.preview.observe(ev)
	}
	if ev.Kind == "delta" || (ev.Kind == "progress" && (ev.Summary == "" || !rt.waitingSince.IsZero() || rt.lastProgress == ev.Summary)) {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if ev.Kind != "delta" && ev.Kind != "progress" {
		entry := LogEntry{
			Timestamp: now,
			Kind:      ev.Kind,
			ItemID:    ev.ItemID,
			Phase:     ev.Phase,
			Summary:   ev.Summary,
		}
		if rt.preview != nil {
			entry.ToolStatus, entry.ExitCode = ev.ToolStatus, ev.ExitCode
		}
		_, _ = s.store.AppendLog(t.ID, entry)
	}
	switch ev.Kind {
	case "approval_mode":
		// Only reflect runtime fallback when worker was created with approval_mode="auto";
		// never let runtime init overwrite explicit strict_deny or read_only deny_escalation.
		if mode := strings.TrimSpace(ev.Summary); mode != "" && w.ApprovalMode == ApprovalModeAuto {
			s.updateWorkerState(w.ID, func(cur *Worker) {
				if cur.ApprovalMode == ApprovalModeAuto && cur.EffectiveApprovalMode != mode {
					cur.EffectiveApprovalMode = mode
					cur.UpdatedAt = now
				}
			})
		}
	case "commentary":
		fullText := ""
		if ev.Item != nil {
			fullText = strings.TrimSpace(ev.Item.Text)
		}
		if fullText == "" {
			fullText = strings.TrimSpace(ev.Summary)
		}
		seq := s.recordCommentary(rt, ev.ItemID, fullText, now)
		prog := firstNonEmpty(ev.Summary, truncateSummary(fullText, 160))
		if seq > 0 || prog != "" {
			s.persistTurnCommentary(rt, t.ID, seq, prog, now)
			s.notifyWaiters(t.ID)
		}
	case "progress", "command", "edit", "mcp", "search", "plan", "tool", "system", "approval_auto":
		if s.persistTurnProgress(rt, t.ID, ev.Summary, now) {
			s.notifyWaiters(t.ID)
		}
	}
}

func (s *Service) persistTurnCommentary(rt *runningTurn, turnID string, seq int64, prog string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.store.GetTurn(turnID)
	if err != nil || IsTurnTerminal(cur.State) || cur.State == TurnReconcile {
		return
	}
	if seq > cur.LatestCommentarySeq {
		cur.LatestCommentarySeq = seq
	}
	if prog != "" && cur.State != TurnWaitingApproval && cur.State != TurnWaitingInput {
		cur.Progress = prog
	}
	cur.UpdatedAt = now
	if s.store.SaveTurn(cur) == nil && rt != nil {
		rt.lastProgress = cur.Progress
	}
}

func (s *Service) persistTurnProgress(rt *runningTurn, turnID, summary string, now time.Time) bool {
	if summary == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rt != nil && (!rt.waitingSince.IsZero() || rt.lastProgress == summary) {
		return false
	}
	cur, err := s.store.GetTurn(turnID)
	if err != nil {
		return false
	}
	if cur.State == TurnWaitingApproval || cur.State == TurnWaitingInput || IsTurnTerminal(cur.State) || cur.State == TurnReconcile {
		if rt != nil {
			rt.lastProgress = cur.Progress
		}
		return false
	}
	if cur.Progress == summary {
		if rt != nil {
			rt.lastProgress = cur.Progress
		}
		return false
	}
	cur.Progress = summary
	cur.UpdatedAt = now
	if s.store.SaveTurn(cur) != nil {
		return false
	}
	if rt != nil {
		rt.lastProgress = summary
	}
	return true
}
