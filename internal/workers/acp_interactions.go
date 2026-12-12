package workers

import (
	"context"
	"encoding/json"
	"strings"
)

// DeepSeek and Antigravity both use ACP session/request_permission.
type acpPermissionOption struct {
	OptionID string
	Kind     string
}

func normalizeACPOptionKind(raw string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), "-", "_")
}

func parseACPPermissionRequest(params, fallbackRaw json.RawMessage, fallbackTitle, fallbackKind string) (req InteractionRequest, opts []acpPermissionOption) {
	var p struct {
		ToolCall struct {
			ToolCallID string          `json:"toolCallId"`
			Name       string          `json:"name"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			Args       json.RawMessage `json:"args"`
			RawInput   json.RawMessage `json:"rawInput"`
			Locations  []struct {
				Path string `json:"path"`
			} `json:"locations"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
			Name     string `json:"name"`
		} `json:"options"`
	}
	_ = json.Unmarshal(params, &p)

	var nativeOpts []string
	for _, o := range p.Options {
		if o.OptionID == "" {
			continue
		}
		nativeOpts = append(nativeOpts, o.OptionID)
		opts = append(opts, acpPermissionOption{
			OptionID: o.OptionID,
			Kind:     normalizeACPOptionKind(o.Kind),
		})
	}

	rawInput := p.ToolCall.RawInput
	if len(strings.TrimSpace(string(rawInput))) == 0 || string(bytesTrim(rawInput)) == "null" || string(bytesTrim(rawInput)) == "{}" {
		rawInput = p.ToolCall.Args
	}
	if len(strings.TrimSpace(string(rawInput))) == 0 || string(bytesTrim(rawInput)) == "null" || string(bytesTrim(rawInput)) == "{}" {
		rawInput = fallbackRaw
	}
	var inFields struct {
		Command       string `json:"command"`
		CommandLine   string `json:"commandLine"`
		Cmd           string `json:"cmd"`
		Script        string `json:"script"`
		Cwd           string `json:"cwd"`
		Workdir       string `json:"workdir"`
		Path          string `json:"path"`
		FilePath      string `json:"file_path"`
		FilePathCamel string `json:"filePath"`
		TargetFile    string `json:"target_file"`
		Destination   string `json:"destination"`
		Reason        string `json:"reason"`
		Justification string `json:"justification"`
		Description   string `json:"description"`
		ToolSummary   string `json:"toolSummary"`
		Mode          string `json:"mode"`
	}
	if len(rawInput) > 0 {
		_ = json.Unmarshal(rawInput, &inFields)
	}
	cmd := firstNonEmptyStr(inFields.Command, inFields.CommandLine, inFields.Cmd, inFields.Script)
	var paths []string
	for _, cand := range []string{inFields.Path, inFields.FilePath, inFields.FilePathCamel, inFields.TargetFile, inFields.Destination} {
		if cand != "" && !containsString(paths, cand) {
			paths = append(paths, cand)
		}
	}
	for _, loc := range p.ToolCall.Locations {
		if loc.Path != "" && !containsString(paths, loc.Path) {
			paths = append(paths, loc.Path)
		}
	}
	title := firstNonEmptyStr(p.ToolCall.Title, fallbackTitle, p.ToolCall.Name, inFields.Mode, "permission request")
	titleHasCmdPrefix := false
	for _, pfx := range []string{"pwsh:", "powershell:", "bash:", "sh:", "cmd:"} {
		if len(title) > len(pfx) && strings.EqualFold(title[:len(pfx)], pfx) {
			titleHasCmdPrefix = true
			if cmd == "" {
				cmd = strings.TrimSpace(title[len(pfx):])
			}
			break
		}
	}
	summary := title
	if cmd != "" && !titleHasCmdPrefix && !strings.Contains(summary, cmd) {
		summary = title + ": " + truncateSummary(cmd, 120)
	}
	return InteractionRequest{
		Kind:          InteractionApproval,
		ToolName:      firstNonEmptyStr(p.ToolCall.Kind, p.ToolCall.Name, fallbackKind, "permission"),
		Summary:       truncateSummary(summary, 160),
		Command:       cmd,
		Workdir:       firstNonEmptyStr(inFields.Cwd, inFields.Workdir),
		Paths:         paths,
		Reason:        firstNonEmptyStr(inFields.Justification, inFields.Reason, inFields.Description, inFields.ToolSummary, inFields.Mode),
		NativeOptions: nativeOpts,
	}, opts
}

func bytesTrim(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func buildACPPermissionReply(opts []acpPermissionOption, dec InteractionDecision) (map[string]any, bool) {
	hasKind := false
	for _, o := range opts {
		if o.Kind != "" {
			hasKind = true
			break
		}
	}
	pickExact := func(wantKind string) string {
		for _, o := range opts {
			if o.Kind == wantKind {
				return o.OptionID
			}
		}
		if !hasKind {
			for _, o := range opts {
				if normalizeACPOptionKind(o.OptionID) == wantKind {
					return o.OptionID
				}
			}
		}
		return ""
	}
	switch dec.Decision {
	case DecisionAllowOnce, DecisionAllowSession:
		// Always select ACP allow_once even for allow_session so Asterhand's
		// Go hard-redline gate inspects every subsequent request and Web revoke
		// takes effect immediately. Never silently escalate to allow_always.
		if opt := pickExact("allow_once"); opt != "" {
			return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": opt}}, false
		}
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, false
	case DecisionDeny:
		if opt := pickExact("reject_once"); opt != "" {
			return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": opt}}, false
		}
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, false
	default:
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, true
	}
}

func resolveACPPermission(s *acpSession, proc workerProcess, idVal any, sid string, active *acpActiveTurn, handler InteractionHandler, turnCtx context.Context, ireq InteractionRequest, opts []acpPermissionOption) {
	dec, err := handler(turnCtx, ireq)
	if err != nil {
		dec = InteractionDecision{Decision: DecisionCancelTurn, Message: err.Error()}
	}
	res, shouldCancel := buildACPPermissionReply(opts, dec)
	if shouldCancel {
		s.mu.Lock()
		if s.active == active {
			if dec.Actor == "policy" {
				s.active.blockedCode, s.active.blockedMsg = TurnBlockedApproval, firstNonEmptyStr(dec.Message, "Blocked interactive approval")
			} else {
				s.active.interrupted = true
			}
		}
		s.mu.Unlock()
	}
	_ = s.writeJSONForProc(proc, map[string]any{"jsonrpc": "2.0", "id": idVal, "result": res})
	if shouldCancel && sid != "" {
		_ = s.sendTurnCancelOnce(proc, active, sid)
	}
}

func (s *acpSession) handleServerRequest(proc workerProcess, rawID json.RawMessage, method string, params json.RawMessage) {
	if s.adapter != nil && s.adapter.agy != nil {
		s.handleAgyServerRequest(proc, rawID, method, params)
		return
	}
	s.handleDeepSeekServerRequest(proc, rawID, method, params)
}
