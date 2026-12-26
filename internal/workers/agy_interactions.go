package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (s *acpSession) handleAgyServerRequest(proc workerProcess, rawID json.RawMessage, method string, params json.RawMessage) {
	var idVal any
	_ = json.Unmarshal(rawID, &idVal)
	s.mu.Lock()
	stale := s.proc != proc || s.closed
	s.mu.Unlock()
	if stale {
		return
	}
	switch method {
	case "session/request_permission":
		s.handleAgyPermissionRequest(proc, idVal, params)
	case "elicitation/create":
		s.handleAgyElicitationRequest(proc, idVal, params)
	default:
		_ = s.writeJSONForProc(proc, map[string]any{
			"jsonrpc": "2.0",
			"id":      idVal,
			"error":   map[string]any{"code": -32601, "message": "unsupported ACP client request"},
		})
	}
}

func (s *acpSession) handleAgyPermissionRequest(proc workerProcess, idVal any, params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string          `json:"toolCallId"`
			Name       string          `json:"name"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			Args       json.RawMessage `json:"args"`
			RawInput   json.RawMessage `json:"rawInput"`
		} `json:"toolCall"`
	}
	_ = json.Unmarshal(params, &p)

	s.mu.Lock()
	active, sid := s.active, s.sessionID
	effApproval := firstNonEmpty(s.agyStateLocked().effectiveApproval, s.openSpec.ApprovalMode)
	wsRoot := s.openSpec.WorkspaceRoot
	nodeHome := s.openSpec.NodeHome
	detail := p.ToolCall.Title
	var fallbackRaw json.RawMessage
	var fallbackKind string
	if active != nil && p.ToolCall.ToolCallID != "" {
		if detail == "" {
			detail = active.toolTitles[p.ToolCall.ToolCallID]
		}
		fallbackRaw = active.toolRawInputs[p.ToolCall.ToolCallID]
		fallbackKind = active.toolKinds[p.ToolCall.ToolCallID]
	}
	var handler InteractionHandler
	var turnCtx context.Context
	if active != nil {
		handler, turnCtx = active.onInteraction, active.turnCtx
	}
	live := active != nil && !active.interrupted && (p.SessionID == "" || p.SessionID == sid)
	s.mu.Unlock()

	ireq, permOpts := parseACPPermissionRequest(params, fallbackRaw, detail, fallbackKind)
	replyDecision := func(dec string) {
		res, _ := buildACPPermissionReply(permOpts, InteractionDecision{Decision: dec})
		_ = s.writeJSONForProc(proc, map[string]any{"jsonrpc": "2.0", "id": idVal, "result": res})
	}

	// Never allow recursive calls back into Asterhand MCP, even if an older binary is registered.
	if !live || isAgyAsterhandMCPCall(p.ToolCall.Name, p.ToolCall.Args, p.ToolCall.RawInput) {
		replyDecision(DecisionDeny)
		return
	}

	toolName := strings.ToLower(strings.TrimSpace(p.ToolCall.Name))
	toolKind := strings.ToLower(strings.TrimSpace(p.ToolCall.Kind))

	if s.openSpec.AccessMode == harnesses.AccessReadOnly {
		if isAgyWriteTool(toolName, toolKind) {
			replyDecision(DecisionDeny)
			return
		}
		if toolName == "run_command" || toolKind == "execute" {
			if isSafeReadOnlyAgyCommand(ireq.Command) && !commandTouchesHardRedlineInDir(ireq.Command, wsRoot, ireq.Workdir, nodeHome) {
				replyDecision(DecisionAllowOnce)
			} else {
				replyDecision(DecisionDeny)
			}
			return
		}
		if toolName == "read_file" || toolName == "search_web" || toolKind == "read" || toolKind == "search" {
			if !pathsTouchHardRedlineInDir(ireq.Paths, wsRoot, ireq.Workdir, nodeHome) {
				replyDecision(DecisionAllowOnce)
				return
			}
			replyDecision(DecisionDeny)
			return
		}
	}

	// Align workspace_write + ask_human (including downgraded auto) with Claude Code:
	// auto-allow read-only git inspection commands.
	if s.openSpec.AccessMode == harnesses.AccessWorkspaceWrite &&
		effApproval == ApprovalModeAskHuman &&
		(toolName == "run_command" || toolKind == "execute") &&
		isClaudeAlignedReadOnlyGitCommand(ireq.Command) {
		replyDecision(DecisionAllowOnce)
		return
	}

	if handler != nil && active != nil {
		if turnCtx == nil {
			turnCtx = context.Background()
		}
		go resolveACPPermission(s, proc, idVal, sid, active, handler, turnCtx, ireq, permOpts)
		return
	}
	replyDecision(DecisionDeny)
}

func isAgyWriteTool(name, kind string) bool {
	switch name {
	case "edit_file", "write_file":
		return true
	}
	return kind == "edit" || kind == "write" || kind == "delete"
}

func isAgyAsterhandMCPCall(name string, args, rawInput json.RawMessage) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(lower, "mcp_asterhand_") || lower == "mcp_asterhand" {
		return true
	}
	if lower != "call_mcp_tool" {
		return false
	}
	for _, raw := range []json.RawMessage{args, rawInput} {
		if len(raw) == 0 {
			continue
		}
		var call struct {
			ServerName string `json:"ServerName"`
			Server     string `json:"serverName"`
		}
		if json.Unmarshal(raw, &call) == nil {
			srv := firstNonEmpty(call.ServerName, call.Server)
			if strings.EqualFold(strings.TrimSpace(srv), "asterhand") {
				return true
			}
		}
	}
	return false
}

// Helper for human-readable test/diagnostic summaries.
func formatAgyPermissionSummary(name, cmd string, paths []string) string {
	if cmd != "" {
		return fmt.Sprintf("%s: %s", firstNonEmpty(name, "command"), truncateSummary(cmd, 120))
	}
	if len(paths) > 0 {
		return fmt.Sprintf("%s %s", firstNonEmpty(name, "tool"), paths[0])
	}
	return firstNonEmpty(name, "permission")
}
