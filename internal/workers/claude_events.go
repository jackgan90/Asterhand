package workers

import (
	"encoding/json"
	"fmt"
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
		Type            string          `json:"type"`
		Subtype         string          `json:"subtype"`
		RequestID       string          `json:"request_id"`
		SessionID       string          `json:"session_id"`
		ParentToolUseID string          `json:"parent_tool_use_id"`
		Model           string          `json:"model"`
		PermissionMode  string          `json:"permissionMode"`
		IsError         *bool           `json:"is_error"`
		Result          string          `json:"result"`
		Errors          []string        `json:"errors"`
		Request         json.RawMessage `json:"request"`
		Response        json.RawMessage `json:"response"`
		Message         json.RawMessage `json:"message"`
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
		s.handleStreamEvent(proc, line, sessionMatch)
	case "assistant":
		if sessionMismatch || strings.TrimSpace(env.ParentToolUseID) != "" {
			return
		}
		s.handleAssistant(proc, env.Message, sessionMatch)
	case "user":
		if sessionMismatch || strings.TrimSpace(env.ParentToolUseID) != "" {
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

func (t *claudeActiveTurn) ensureStreamMsgIDLocked() string {
	if t.streamMsgID == "" {
		t.streamFallbackSeq++
		t.streamMsgID = fmt.Sprintf("%s:stream:%d", t.turnID, t.streamFallbackSeq)
	}
	return t.streamMsgID
}

func (t *claudeActiveTurn) allocStreamTextItemIDLocked(index int) string {
	msgID := t.ensureStreamMsgIDLocked()
	if t.streamTextOrd == nil {
		t.streamTextOrd = map[string]int{}
	}
	if t.streamBlockItemID == nil {
		t.streamBlockItemID = map[int]string{}
	}
	ord := t.streamTextOrd[msgID]
	t.streamTextOrd[msgID] = ord + 1
	id := claudeTextItemID(msgID, ord)
	t.streamBlockItemID[index] = id
	return id
}

func (t *claudeActiveTurn) markTrailingTextCommentaryLocked() {
	for _, idx := range t.trailingTextIndices {
		if idx >= 0 && idx < len(t.items) {
			t.items[idx].Phase = "commentary"
		}
	}
	t.trailingTextIndices = nil
}

func (s *claudeSession) handleStreamEvent(proc workerProcess, line string, sessionMatch bool) {
	ev, ok := parseClaudeStreamEvent(line)
	if !ok || ev.ParentToolUseID != "" {
		s.emit(AdapterEvent{Kind: "delta", Bytes: len(line)})
		return
	}
	switch ev.EventType {
	case "message_start":
		if sessionMatch {
			s.emitAcceptedForProc(proc)
		}
		s.mu.Lock()
		if s.proc == proc && s.active != nil {
			msgID := ev.MessageID
			if msgID == "" {
				s.active.streamFallbackSeq++
				msgID = fmt.Sprintf("%s:stream:%d", s.active.turnID, s.active.streamFallbackSeq)
			}
			s.active.streamMsgID = msgID
			s.active.streamBlockItemID = map[int]string{}
		}
		s.mu.Unlock()
		s.emit(AdapterEvent{Kind: "delta", Bytes: len(line)})
	case "content_block_start":
		switch ev.ContentBlockType {
		case "text":
			s.mu.Lock()
			if s.proc == proc && s.active != nil {
				s.active.allocStreamTextItemIDLocked(ev.Index)
			}
			s.mu.Unlock()
		case "tool_use":
			s.mu.Lock()
			if s.proc == proc && s.active != nil {
				s.active.markTrailingTextCommentaryLocked()
			}
			s.mu.Unlock()
		}
		s.emit(AdapterEvent{Kind: "delta", Bytes: len(line)})
		if prog := summarizeClaudeStreamEventStart(ev); prog != "" {
			s.emit(AdapterEvent{Kind: "progress", Summary: prog})
		}
	case "content_block_delta":
		if ev.DeltaType == "text_delta" && ev.DeltaText != "" {
			var itemID string
			s.mu.Lock()
			if s.proc == proc && s.active != nil {
				itemID = s.active.streamBlockItemID[ev.Index]
				if itemID == "" {
					itemID = s.active.allocStreamTextItemIDLocked(ev.Index)
				}
			}
			s.mu.Unlock()
			s.emit(AdapterEvent{Kind: "delta", ItemID: itemID, VisibleDelta: ev.DeltaText, Bytes: len(line)})
			return
		}
		s.emit(AdapterEvent{Kind: "delta", Bytes: len(line)})
	case "content_block_stop":
		s.mu.Lock()
		if s.proc == proc && s.active != nil && s.active.streamBlockItemID != nil {
			delete(s.active.streamBlockItemID, ev.Index)
		}
		s.mu.Unlock()
		s.emit(AdapterEvent{Kind: "delta", Bytes: len(line)})
	default:
		s.emit(AdapterEvent{Kind: "delta", Bytes: len(line)})
	}
}

type claudeAssistantBlock struct {
	Type     string          `json:"type"`
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Text     string          `json:"text"`
	Thinking string          `json:"thinking"`
	Input    json.RawMessage `json:"input"`
}

func claudeAssistantHasPayload(blocks []claudeAssistantBlock) bool {
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				return true
			}
		case "thinking":
			if strings.TrimSpace(b.Thinking) != "" || strings.TrimSpace(b.Text) != "" {
				return true
			}
		case "tool_use":
			if strings.TrimSpace(b.Name) != "" && strings.TrimSpace(b.ID) != "" {
				return true
			}
		}
	}
	return false
}

func (s *claudeSession) resolveAssistantMsgID(proc workerProcess, rawID string) string {
	if msgID := strings.TrimSpace(rawID); msgID != "" {
		return msgID
	}
	s.mu.Lock()
	var streamID string
	if s.proc == proc && s.active != nil {
		streamID = s.active.streamMsgID
	}
	s.mu.Unlock()
	if streamID != "" {
		return streamID
	}
	return "clmsg_" + model.ID()[:8]
}

func (s *claudeSession) handleAssistant(proc workerProcess, raw json.RawMessage, sessionMatch bool) {
	var msg struct {
		ID      string                 `json:"id"`
		Content []claudeAssistantBlock `json:"content"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}
	if sessionMatch && claudeAssistantHasPayload(msg.Content) {
		s.emitAcceptedForProc(proc)
	}
	msgID := s.resolveAssistantMsgID(proc, msg.ID)
	for _, b := range msg.Content {
		switch b.Type {
		case "thinking":
			s.emit(AdapterEvent{Kind: "progress", ItemID: msg.ID, Summary: "Thinking..."})
		case "tool_use":
			kind, summary := summarizeClaudeToolUse(b.Name, b.Input)
			id := strings.TrimSpace(b.ID)
			s.mu.Lock()
			if s.proc == proc && s.active != nil {
				s.active.markTrailingTextCommentaryLocked()
				if id != "" {
					if s.active.toolKinds == nil {
						s.active.toolKinds = map[string]string{}
					}
					if s.active.toolSummaries == nil {
						s.active.toolSummaries = map[string]string{}
					}
					s.active.toolKinds[id] = kind
					s.active.toolSummaries[id] = summary
				}
			}
			s.mu.Unlock()
			s.emit(AdapterEvent{Kind: kind, ItemID: id, Summary: summary, ToolStatus: "running"})
		case "text":
			s.handleAssistantTextBlock(proc, msgID, b.Text)
		}
	}
}

func (s *claudeSession) handleAssistantTextBlock(proc workerProcess, msgID, rawText string) {
	var itemID string
	s.mu.Lock()
	if s.proc == proc && s.active != nil {
		if s.active.assistantTextOrd == nil {
			s.active.assistantTextOrd = map[string]int{}
		}
		ord := s.active.assistantTextOrd[msgID]
		s.active.assistantTextOrd[msgID] = ord + 1
		itemID = claudeTextItemID(msgID, ord)
	}
	s.mu.Unlock()
	txt := strings.TrimSpace(rawText)
	if txt == "" {
		return
	}
	if itemID == "" {
		itemID = claudeTextItemID(msgID, 0)
	}
	item := NativeItem{
		ItemID: itemID,
		Type:   "agentMessage",
		Phase:  "partial_answer",
		Text:   txt,
	}
	s.mu.Lock()
	if s.proc == proc && s.active != nil {
		s.active.items = append(s.active.items, item)
		s.active.trailingTextIndices = append(s.active.trailingTextIndices, len(s.active.items)-1)
	}
	s.mu.Unlock()
	s.emit(AdapterEvent{Kind: "commentary", ItemID: item.ItemID, Summary: truncateSummary(txt, 160), Item: &item})
}

func (s *claudeSession) handleUserToolResults(proc workerProcess, raw json.RawMessage) {
	results := extractClaudeToolResults(raw)
	if len(results) == 0 {
		return
	}
	s.mu.Lock()
	if s.proc == proc && s.active != nil {
		s.active.markTrailingTextCommentaryLocked()
	}
	s.mu.Unlock()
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

func promoteClaudeFinalAnswer(active *claudeActiveTurn, txt string) NativeItem {
	n := len(active.trailingTextIndices)
	if n > 0 {
		lastIdx := active.trailingTextIndices[n-1]
		if lastIdx >= 0 && lastIdx < len(active.items) && active.items[lastIdx].Text == txt {
			active.items[lastIdx].Phase = "final_answer"
			return active.items[lastIdx]
		}
		if n > 1 {
			parts := make([]string, 0, n)
			valid := true
			for _, idx := range active.trailingTextIndices {
				if idx < 0 || idx >= len(active.items) {
					valid = false
					break
				}
				parts = append(parts, active.items[idx].Text)
			}
			if valid && strings.Join(parts, "\n\n") == txt {
				for _, idx := range active.trailingTextIndices {
					active.items[idx].Phase = "final_answer"
				}
				return active.items[lastIdx]
			}
		}
	}
	finalItem := NativeItem{
		ItemID: active.turnID + "_final",
		Type:   "agentMessage",
		Phase:  "final_answer",
		Text:   txt,
	}
	active.items = append(active.items, finalItem)
	return finalItem
}

func (s *claudeSession) handleResult(proc workerProcess, subtype string, isError, explicitNotError bool, resultText string, errList []string, sessionMatch bool) {
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	active := s.active
	s.active = nil
	var blockedCode, blockedMsg string
	var interrupted, localClose bool
	if active != nil {
		blockedCode = active.blockedCode
		blockedMsg = active.blockedMsg
		interrupted = active.interrupted
		localClose = active.steered || active.steerInFlight > 0
	}
	stderrText := s.transport.stderrString()
	s.mu.Unlock()
	if active == nil {
		return
	}
	if sessionMatch && explicitNotError && !isError {
		s.emitAcceptedFor(active)
	}

	if blockedCode != "" {
		active.finish(TurnOutcome{
			State:        blockedCode,
			NativeTurnID: active.turnID,
			Items:        active.items,
			ErrorCode:    blockedCode,
			ErrorMessage: blockedMsg,
			LocalClose:   localClose,
		})
		return
	}
	if interrupted {
		active.finish(TurnOutcome{
			State:        TurnInterrupted,
			NativeTurnID: active.turnID,
			Items:        active.items,
			ErrorCode:    "cancelled",
			ErrorMessage: "Interrupted",
			LocalClose:   localClose,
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
			LocalClose:   localClose,
		})
		return
	}
	if txt := strings.TrimSpace(resultText); txt != "" {
		finalItem := promoteClaudeFinalAnswer(active, txt)
		if active.onEvent != nil {
			active.onEvent(AdapterEvent{Kind: "item", ItemID: finalItem.ItemID, Phase: "final_answer", Summary: truncateSummary(txt, 160), Item: &finalItem})
		}
	}
	active.finish(TurnOutcome{
		State:        TurnCompleted,
		NativeTurnID: active.turnID,
		Items:        active.items,
		LocalClose:   localClose,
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
