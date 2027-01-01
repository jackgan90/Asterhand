package workers

import (
	"encoding/json"
	"strings"

	"github.com/jackgan90/Asterhand/internal/model"
)

func (s *claudeSession) handleLine(proc workerProcess, line string) {
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	expectedSID := s.sessionID
	s.mu.Unlock()

	var env struct {
		Type           string          `json:"type"`
		Subtype        string          `json:"subtype"`
		RequestID      string          `json:"request_id"`
		SessionID      string          `json:"session_id"`
		Model          string          `json:"model"`
		PermissionMode string          `json:"permissionMode"`
		IsError        *bool           `json:"is_error"`
		Result         string          `json:"result"`
		Errors         []string        `json:"errors"`
		Request        json.RawMessage `json:"request"`
		Response       json.RawMessage `json:"response"`
		Message        json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		return
	}
	envSID := strings.TrimSpace(env.SessionID)
	expectedSID = strings.TrimSpace(expectedSID)
	// Positive session identity proof required for native turn_accepted evidence.
	sessionMatch := expectedSID != "" && envSID != "" && envSID == expectedSID
	// Explicit wrong session_id must never mutate or terminate the active turn.
	sessionMismatch := expectedSID != "" && envSID != "" && envSID != expectedSID
	switch env.Type {
	case "control_response":
		s.handleControlResponse(env.Response)
	case "control_request":
		s.handleControlRequest(env.RequestID, env.Request)
	case "system":
		if sessionMismatch {
			return
		}
		if env.Subtype == "init" {
			summary := "Claude session initialized"
			if env.Model != "" {
				summary = "Claude session initialized (" + env.Model + ")"
			}
			s.emit(AdapterEvent{Kind: "system", Summary: summary})
			if mapped := mapClaudePermissionMode(env.PermissionMode); mapped != "" {
				s.emit(AdapterEvent{Kind: "approval_mode", Summary: mapped})
			}
		}
	case "stream_event":
		if sessionMismatch {
			return
		}
		if sessionMatch && isClaudeMessageStart(line) {
			s.emitAcceptedForProc(proc)
		}
		s.emit(AdapterEvent{Kind: "delta", Bytes: len(line)})
		if prog := summarizeClaudeStreamStart(line); prog != "" {
			s.emit(AdapterEvent{Kind: "progress", Summary: prog})
		}
	case "assistant":
		if sessionMismatch {
			return
		}
		s.handleAssistant(proc, env.Message, sessionMatch)
	case "user":
		if sessionMismatch {
			return
		}
		s.handleUserToolResults(proc, env.Message)
	case "result":
		if sessionMismatch {
			return
		}
		isErr := env.IsError != nil && *env.IsError
		explicitNotErr := env.IsError != nil && !*env.IsError
		s.handleResult(proc, env.Subtype, isErr, explicitNotErr, env.Result, env.Errors, sessionMatch)
	}
}

func mapClaudePermissionMode(raw string) string {
	switch strings.TrimSpace(raw) {
	case "auto":
		return ApprovalModeAuto
	case "acceptEdits", "default", "manual":
		return ApprovalModeAskHuman
	case "dontAsk":
		return ApprovalModeDenyEscalation
	default:
		return ""
	}
}

func (s *claudeSession) handleAssistant(proc workerProcess, raw json.RawMessage, sessionMatch bool) {
	var msg struct {
		ID      string `json:"id"`
		Content []struct {
			Type     string          `json:"type"`
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Text     string          `json:"text"`
			Thinking string          `json:"thinking"`
			Input    json.RawMessage `json:"input"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}
	hasBusinessPayload := false
	for _, b := range msg.Content {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				hasBusinessPayload = true
			}
		case "thinking":
			if strings.TrimSpace(b.Thinking) != "" || strings.TrimSpace(b.Text) != "" {
				hasBusinessPayload = true
			}
		case "tool_use":
			if strings.TrimSpace(b.Name) != "" && strings.TrimSpace(b.ID) != "" {
				hasBusinessPayload = true
			}
		}
	}
	if sessionMatch && hasBusinessPayload {
		s.emitAcceptedForProc(proc)
	}
	for _, b := range msg.Content {
		switch b.Type {
		case "thinking":
			s.emit(AdapterEvent{Kind: "progress", ItemID: msg.ID, Summary: "Thinking..."})
		case "tool_use":
			kind, summary := summarizeClaudeToolUse(b.Name, b.Input)
			id := strings.TrimSpace(b.ID)
			if id != "" {
				s.mu.Lock()
				if s.proc == proc && s.active != nil {
					if s.active.toolKinds == nil {
						s.active.toolKinds = map[string]string{}
					}
					if s.active.toolSummaries == nil {
						s.active.toolSummaries = map[string]string{}
					}
					s.active.toolKinds[id] = kind
					s.active.toolSummaries[id] = summary
				}
				s.mu.Unlock()
			}
			s.emit(AdapterEvent{Kind: kind, ItemID: id, Summary: summary, ToolStatus: "running"})
		case "text":
			txt := strings.TrimSpace(b.Text)
			if txt == "" {
				continue
			}
			item := NativeItem{
				ItemID: firstNonEmpty(msg.ID, "clmsg_"+model.ID()[:8]),
				Type:   "agentMessage",
				Phase:  "partial_answer",
				Text:   txt,
			}
			s.mu.Lock()
			if s.proc == proc && s.active != nil {
				s.active.items = append(s.active.items, item)
			}
			s.mu.Unlock()
			s.emit(AdapterEvent{Kind: "commentary", ItemID: item.ItemID, Summary: truncateSummary(txt, 160), Item: &item})
		}
	}
}

func (s *claudeSession) handleUserToolResults(proc workerProcess, raw json.RawMessage) {
	results := extractClaudeToolResults(raw)
	if len(results) == 0 {
		return
	}
	for _, tr := range results {
		if tr.ToolUseID == "" {
			continue
		}
		kind, summary := "tool", "Tool"
		s.mu.Lock()
		if s.proc == proc && s.active != nil {
			if k := s.active.toolKinds[tr.ToolUseID]; k != "" {
				kind = k
			}
			if sum := s.active.toolSummaries[tr.ToolUseID]; sum != "" {
				summary = sum
			}
		}
		s.mu.Unlock()
		status := "completed"
		if tr.IsError {
			status = "failed"
		}
		s.emit(AdapterEvent{
			Kind:       kind,
			ItemID:     tr.ToolUseID,
			Summary:    summary,
			ToolStatus: status,
		})
	}
	s.emit(AdapterEvent{Kind: "progress", Summary: "Tool completed; waiting for model..."})
}

func (s *claudeSession) handleResult(proc workerProcess, subtype string, isError, explicitNotError bool, resultText string, errList []string, sessionMatch bool) {
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	active := s.active
	s.active = nil
	stderrText := s.transport.stderrString()
	s.mu.Unlock()
	if active == nil {
		return
	}
	if sessionMatch && explicitNotError && !isError {
		s.emitAcceptedFor(active)
	}

	if active.blockedCode != "" {
		active.finish(TurnOutcome{
			State:        active.blockedCode,
			NativeTurnID: active.turnID,
			Items:        active.items,
			ErrorCode:    active.blockedCode,
			ErrorMessage: active.blockedMsg,
		})
		return
	}
	if active.interrupted {
		active.finish(TurnOutcome{
			State:        TurnInterrupted,
			NativeTurnID: active.turnID,
			Items:        active.items,
			ErrorCode:    "cancelled",
			ErrorMessage: "Interrupted",
		})
		return
	}
	if isError {
		errMsg := firstNonEmpty(strings.TrimSpace(resultText), strings.Join(errList, "; "), stderrText, subtype, "Claude turn failed")
		code := "claude_turn_failed"
		if isClaudeSessionMissing(errMsg, stderrText) {
			code = "native_session_unrecoverable"
		}
		active.finish(TurnOutcome{
			State:        TurnFailed,
			NativeTurnID: active.turnID,
			Items:        active.items,
			ErrorCode:    code,
			ErrorMessage: errMsg,
		})
		return
	}
	if txt := strings.TrimSpace(resultText); txt != "" {
		finalItem := NativeItem{
			ItemID: active.turnID + "_final",
			Type:   "agentMessage",
			Phase:  "final_answer",
			Text:   txt,
		}
		active.items = append(active.items, finalItem)
		if active.onEvent != nil {
			active.onEvent(AdapterEvent{Kind: "item", ItemID: finalItem.ItemID, Phase: "final_answer", Summary: truncateSummary(txt, 160), Item: &finalItem})
		}
	}
	active.finish(TurnOutcome{
		State:        TurnCompleted,
		NativeTurnID: active.turnID,
		Items:        active.items,
	})
}

func (s *claudeSession) emit(ev AdapterEvent) {
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if active != nil && active.onEvent != nil {
		active.onEvent(ev)
	}
}

func (s *claudeSession) emitAcceptedForProc(proc workerProcess) {
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	active := s.active
	s.mu.Unlock()
	s.emitAcceptedFor(active)
}

func (s *claudeSession) emitAcceptedFor(active *claudeActiveTurn) {
	if active == nil {
		return
	}
	s.mu.Lock()
	if active.acceptedSent || active.onEvent == nil {
		s.mu.Unlock()
		return
	}
	active.acceptedSent = true
	ev := AdapterEvent{
		Kind:            "turn_accepted",
		NativeSessionID: active.sessionID,
		AttemptTurnID:   active.attemptTurnID,
	}
	fn := active.onEvent
	s.mu.Unlock()
	fn(ev)
}
