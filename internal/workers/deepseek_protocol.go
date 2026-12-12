package workers

import (
	"context"
	"encoding/json"
	"fmt"
)

func (s *acpSession) handleDeepSeekServerRequest(proc workerProcess, rawID json.RawMessage, method string, params json.RawMessage) {
	var idVal any
	_ = json.Unmarshal(rawID, &idVal)
	if method != "session/request_permission" {
		s.mu.Lock()
		stale := s.proc != proc
		s.mu.Unlock()
		if stale {
			return
		}
		_ = s.writeJSON(map[string]any{"jsonrpc": "2.0", "id": idVal, "error": map[string]any{"code": -32601, "message": "unsupported client request"}})
		return
	}
	var req struct {
		ToolCall struct {
			ToolCallID string `json:"toolCallId"`
			Title      string `json:"title"`
		} `json:"toolCall"`
	}
	_ = json.Unmarshal(params, &req)
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	active, sid := s.active, s.sessionID
	detail := req.ToolCall.Title
	var fallbackRaw json.RawMessage
	var fallbackKind string
	if active != nil && req.ToolCall.ToolCallID != "" {
		if detail == "" {
			detail = active.toolTitles[req.ToolCall.ToolCallID]
		}
		fallbackRaw = active.toolRawInputs[req.ToolCall.ToolCallID]
		fallbackKind = active.toolKinds[req.ToolCall.ToolCallID]
	}
	var handler InteractionHandler
	var turnCtx context.Context
	if active != nil {
		handler, turnCtx = active.onInteraction, active.turnCtx
	}
	s.mu.Unlock()
	if handler != nil && active != nil {
		ireq, permOpts := parseACPPermissionRequest(params, fallbackRaw, detail, fallbackKind)
		if turnCtx == nil {
			turnCtx = context.Background()
		}
		go resolveACPPermission(s, proc, idVal, sid, active, handler, turnCtx, ireq, permOpts)
		return
	}
	rejectDeepSeekLegacyPermission(s, proc, idVal, sid, active, detail)
}

// Only DeepSeek uses this fallback when no interaction handler is available.
func rejectDeepSeekLegacyPermission(s *acpSession, proc workerProcess, idVal any, sid string, active *acpActiveTurn, detail string) {
	blockedMsg := "DeepSeek Harness requested interactive permission approval, which is not supported in this milestone"
	if detail != "" {
		blockedMsg = fmt.Sprintf("DeepSeek Harness requested interactive permission approval (%s), which is not supported in this milestone", truncateSummary(detail, 120))
	}
	s.mu.Lock()
	if active != nil && active.blockedCode == "" {
		active.blockedCode, active.blockedMsg = TurnBlockedApproval, blockedMsg
	}
	s.mu.Unlock()
	if active != nil && active.onEvent != nil {
		active.onEvent(AdapterEvent{Kind: "system", Summary: blockedMsg})
	}
	_ = s.writeJSONForProc(proc, map[string]any{"jsonrpc": "2.0", "id": idVal, "result": map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}})
	if sid != "" {
		go func() { _ = s.sendTurnCancelOnce(proc, active, sid) }()
	}
}
