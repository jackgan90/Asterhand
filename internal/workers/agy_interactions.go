package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/i18n"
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
	if !live || isAgyAsterhandMCPCall(p.ToolCall.Name, p.ToolCall.Args, p.ToolCall.RawInput, fallbackRaw) {
		replyDecision(DecisionDeny)
		return
	}

	toolName := strings.ToLower(strings.TrimSpace(p.ToolCall.Name))
	toolKind := strings.ToLower(strings.TrimSpace(p.ToolCall.Kind))

	if s.openSpec.AccessMode == harnesses.AccessReadOnly {
		scope := agyReadScope{root: wsRoot, workdir: ireq.Workdir, nodeHome: nodeHome}
		if err := scope.checkTool(toolName, toolKind, ireq, p.ToolCall.RawInput, p.ToolCall.Args, fallbackRaw); err != nil {
			s.recordReadOnlyDenial(active, p.ToolCall.ToolCallID, err)
			replyDecision(DecisionDeny)
		} else {
			replyDecision(DecisionAllowOnce)
		}
		return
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

func (scope agyReadScope) checkTool(name, kind string, req InteractionRequest, inputs ...json.RawMessage) error {
	if isAgyWriteTool(name, kind) {
		return i18n.Err("err.worker.readonly_tool")
	}
	// Read-only AGY executes shell queries exclusively through the host-managed
	// OS-sandboxed asterhand_ro/readonly_exec MCP tool, never native run_command.
	if cmd, wd, ok := parseAgyReadOnlyMCPCall(name, inputs...); ok {
		return scope.checkReadOnlyExecArgs(cmd, wd)
	}
	// Native ACP can put file targets or sandbox overrides on the original
	// tool call instead of repeating them in the permission request.
	for _, raw := range inputs {
		if len(raw) == 0 {
			continue
		}
		var args struct {
			BypassSandbox                           bool
			AbsolutePath, TargetFile, DirectoryPath string
			Paths                                   []string
		}
		if err := json.Unmarshal(raw, &args); err != nil || args.BypassSandbox {
			return i18n.Err("err.worker.readonly_tool")
		}
		req.Paths = append(req.Paths, args.AbsolutePath, args.TargetFile, args.DirectoryPath)
		req.Paths = append(req.Paths, args.Paths...)
	}
	if err := scope.checkReadOnlyPaths(req.Paths); err != nil {
		return err
	}
	switch {
	case name == "read_file" || name == "search_web" || (name == "" && (kind == "read" || kind == "search")):
		return nil
	default:
		return i18n.Err("err.worker.readonly_tool")
	}
}

func parseAgyReadOnlyMCPCall(name string, inputs ...json.RawMessage) (cmd, workdir string, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	directName := "mcp_" + ReadOnlyMCPServerName + "_" + ReadOnlyMCPToolName
	if lower == directName {
		for _, raw := range inputs {
			if len(raw) == 0 {
				continue
			}
			var args struct {
				Command string `json:"command"`
				Workdir string `json:"workdir"`
			}
			if json.Unmarshal(raw, &args) == nil && strings.TrimSpace(args.Command) != "" {
				return args.Command, args.Workdir, true
			}
		}
		return "", "", true
	}
	if lower != "call_mcp_tool" && lower != "" {
		return "", "", false
	}
	for _, raw := range inputs {
		if len(raw) == 0 {
			continue
		}
		var call struct {
			ServerName string `json:"ServerName"`
			Server     string `json:"serverName"`
			ToolName   string `json:"ToolName"`
			Tool       string `json:"toolName"`
			Arguments  struct {
				Command string `json:"command"`
				Workdir string `json:"workdir"`
			} `json:"Arguments"`
			ArgsLower struct {
				Command string `json:"command"`
				Workdir string `json:"workdir"`
			} `json:"arguments"`
		}
		if json.Unmarshal(raw, &call) != nil {
			continue
		}
		srv := strings.TrimSpace(firstNonEmpty(call.ServerName, call.Server))
		tool := strings.TrimSpace(firstNonEmpty(call.ToolName, call.Tool))
		if strings.EqualFold(srv, ReadOnlyMCPServerName) && strings.EqualFold(tool, ReadOnlyMCPToolName) {
			return firstNonEmpty(call.Arguments.Command, call.ArgsLower.Command),
				firstNonEmpty(call.Arguments.Workdir, call.ArgsLower.Workdir), true
		}
	}
	return "", "", false
}

// AGY may end normally with no answer after rejecting a tool. Remember the
// first denial on this turn only. Keep raw shell arguments out of the error.
func (s *acpSession) recordReadOnlyDenial(active *acpActiveTurn, callID string, reason error) {
	message := reason.Error()
	if callID != "" {
		message += " [" + firstLine(callID, 80) + "]"
	}
	s.mu.Lock()
	if active == nil || active != s.active || active.interrupted || s.closed {
		s.mu.Unlock()
		return
	}
	if active.permissionDenial == "" {
		active.permissionDenial = message
	}
	onEvent := active.onEvent
	s.mu.Unlock()
	if onEvent != nil {
		onEvent(AdapterEvent{Kind: "permission_denied", ItemID: callID, Summary: message, ToolStatus: "failed"})
	}
}

func isAgyWriteTool(name, kind string) bool {
	switch name {
	case "edit_file", "write_file":
		return true
	}
	return kind == "edit" || kind == "write" || kind == "delete"
}

func isAgyAsterhandMCPCall(name string, inputs ...json.RawMessage) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "mcp_"+ReadOnlyMCPServerName+"_"+ReadOnlyMCPToolName {
		return false
	}
	if strings.HasPrefix(lower, "mcp_asterhand_") || lower == "mcp_asterhand" {
		return true
	}
	if lower != "call_mcp_tool" && lower != "" {
		return false
	}
	for _, raw := range inputs {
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
