package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func codexTurnPolicies(accessMode, approvalMode string, sessionAutoApprove bool, workspaceRoot string) (sandbox string, sandboxPolicy map[string]any, approvalPolicy, reviewer string) {
	if accessMode != harnesses.AccessWorkspaceWrite {
		return "read-only",
			map[string]any{"type": "readOnly", "networkAccess": false},
			"never",
			"user"
	}
	if sessionAutoApprove {
		// Codex app-server contract: danger-full-access + untrusted + user
		// routes every untrusted command through Asterhand's hard-redline gate.
		return "danger-full-access",
			map[string]any{"type": "dangerFullAccess"},
			"untrusted",
			"user"
	}
	wsPolicy := map[string]any{
		"type":          "workspaceWrite",
		"writableRoots": []string{workspaceRoot},
	}
	switch approvalMode {
	case ApprovalModeStrictDeny:
		return "workspace-write", wsPolicy, "never", "user"
	case ApprovalModeAskHuman:
		return "workspace-write", wsPolicy, "on-request", "user"
	default: // ApprovalModeAuto
		return "workspace-write", wsPolicy, "on-request", "auto_review"
	}
}

func parseCodexInteractionRequest(method string, params json.RawMessage) InteractionRequest {
	switch method {
	case "item/tool/requestUserInput":
		var p struct {
			Questions []struct {
				ID       string `json:"id"`
				Header   string `json:"header"`
				Question string `json:"question"`
				IsOther  bool   `json:"isOther"`
				IsSecret bool   `json:"isSecret"`
				Options  []struct {
					Label       string `json:"label"`
					Description string `json:"description"`
				} `json:"options"`
			} `json:"questions"`
		}
		_ = json.Unmarshal(params, &p)
		qs := make([]InteractionQuestion, 0, len(p.Questions))
		for _, q := range p.Questions {
			opts := make([]InteractionOption, 0, len(q.Options))
			for _, o := range q.Options {
				opts = append(opts, InteractionOption{Label: o.Label, Description: o.Description})
			}
			qs = append(qs, InteractionQuestion{
				ID:       q.ID,
				Header:   q.Header,
				Question: q.Question,
				IsOther:  q.IsOther,
				IsSecret: q.IsSecret,
				Options:  opts,
			})
		}
		summary := "Codex requested user input"
		if len(qs) > 0 && strings.TrimSpace(qs[0].Question) != "" {
			summary = truncateSummary(qs[0].Question, 160)
		}
		return InteractionRequest{
			Kind:      InteractionInput,
			ToolName:  "requestUserInput",
			Summary:   summary,
			Questions: qs,
		}

	case "item/commandExecution/requestApproval", "execCommandApproval":
		var p struct {
			Command string   `json:"command"`
			Cwd     string   `json:"cwd"`
			Reason  string   `json:"reason"`
			Paths   []string `json:"paths"`
		}
		_ = json.Unmarshal(params, &p)
		summary := firstNonEmptyStr(truncateSummary(p.Command, 160), p.Reason, "Run command")
		return InteractionRequest{
			Kind:     InteractionApproval,
			ToolName: "commandExecution",
			Summary:  summary,
			Command:  p.Command,
			Workdir:  p.Cwd,
			Paths:    p.Paths,
			Reason:   p.Reason,
		}

	case "item/fileChange/requestApproval", "applyPatchApproval":
		var p struct {
			Reason    string `json:"reason"`
			GrantRoot string `json:"grantRoot"`
			Changes   []struct {
				Path string `json:"path"`
			} `json:"changes"`
		}
		_ = json.Unmarshal(params, &p)
		var paths []string
		if p.GrantRoot != "" {
			paths = append(paths, p.GrantRoot)
		}
		for _, c := range p.Changes {
			if c.Path != "" {
				paths = append(paths, c.Path)
			}
		}
		summary := firstNonEmptyStr(p.Reason, strings.Join(paths, ", "), "Modify files")
		return InteractionRequest{
			Kind:     InteractionApproval,
			ToolName: "fileChange",
			Summary:  truncateSummary(summary, 160),
			Paths:    paths,
			Reason:   p.Reason,
		}

	case "item/permissions/requestApproval":
		var p struct {
			Reason      string `json:"reason"`
			Permissions struct {
				FileSystem *struct {
					Write []string `json:"write"`
					Read  []string `json:"read"`
				} `json:"fileSystem"`
				Network *struct {
					Enabled *bool `json:"enabled"`
				} `json:"network"`
			} `json:"permissions"`
		}
		_ = json.Unmarshal(params, &p)
		var paths []string
		if p.Permissions.FileSystem != nil {
			paths = append(paths, p.Permissions.FileSystem.Write...)
			paths = append(paths, p.Permissions.FileSystem.Read...)
		}
		summary := firstNonEmptyStr(p.Reason, "Grant additional permissions")
		if p.Permissions.Network != nil && p.Permissions.Network.Enabled != nil && *p.Permissions.Network.Enabled {
			summary = firstNonEmptyStr(p.Reason, "Enable network access")
		}
		return InteractionRequest{
			Kind:     InteractionApproval,
			ToolName: "permissions",
			Summary:  truncateSummary(summary, 160),
			Paths:    paths,
			Reason:   p.Reason,
		}
	}

	isApproval := strings.Contains(method, "Approval") || strings.Contains(method, "requestApproval")
	kind := InteractionInput
	if isApproval {
		kind = InteractionApproval
	}
	return InteractionRequest{
		Kind:     kind,
		ToolName: method,
		Summary:  "Codex requested " + method,
	}
}

func buildCodexInteractionReply(method string, params json.RawMessage, req InteractionRequest, dec InteractionDecision) (result any, rpcErr any, shouldInterrupt bool) {
	if method == "item/tool/requestUserInput" {
		if dec.Decision == DecisionCancelTurn {
			return nil, map[string]any{"code": -32001, "message": "Cancelled by user"}, true
		}
		answers := map[string]map[string][]string{}
		for _, q := range req.Questions {
			vals := dec.Answers[q.ID]
			if len(vals) == 0 && dec.Text != "" {
				vals = []string{dec.Text}
			}
			answers[q.ID] = map[string][]string{"answers": vals}
		}
		if len(answers) == 0 && len(dec.Answers) > 0 {
			for k, vals := range dec.Answers {
				answers[k] = map[string][]string{"answers": vals}
			}
		}
		return map[string]any{"answers": answers}, nil, false
	}

	if method == "item/permissions/requestApproval" {
		if dec.Decision == DecisionCancelTurn {
			return map[string]any{"permissions": map[string]any{}}, nil, true
		}
		if dec.Decision == DecisionDeny {
			return map[string]any{"permissions": map[string]any{}}, nil, false
		}
		var p struct {
			Permissions any `json:"permissions"`
		}
		_ = json.Unmarshal(params, &p)
		// Always grant at most per-turn scope to Codex; Asterhand's Go Service
		// owns revocable session auto-approve and hard-redline gating.
		scope := "turn"
		if p.Permissions == nil {
			p.Permissions = map[string]any{}
		}
		return map[string]any{"permissions": p.Permissions, "scope": scope}, nil, false
	}

	if method == "item/commandExecution/requestApproval" || method == "item/fileChange/requestApproval" || method == "execCommandApproval" || method == "applyPatchApproval" {
		switch dec.Decision {
		case DecisionAllowOnce, DecisionAllowSession:
			// Always approve one request at a time on the native harness so
			// revoking session_auto_approve in Web UI takes effect immediately
			// and every subsequent request still passes Go's hard-redline gate.
			return map[string]any{"decision": "accept"}, nil, false
		case DecisionDeny:
			return map[string]any{"decision": "decline"}, nil, false
		default:
			return map[string]any{"decision": "cancel"}, nil, true
		}
	}

	return nil, map[string]any{"code": -32001, "message": firstNonEmptyStr(dec.Message, "Unsupported interactive request")}, true
}

type codexAsyncQuestion struct {
	Title   string   `json:"title"`
	Options []string `json:"options"`
}

func formatInteractionAnswerText(req InteractionRequest, dec InteractionDecision) string {
	var parts []string
	for _, q := range req.Questions {
		if vals := dec.Answers[q.ID]; len(vals) > 0 {
			if q.Question != "" {
				parts = append(parts, fmt.Sprintf("%s: %s", q.Question, strings.Join(vals, ", ")))
			} else {
				parts = append(parts, strings.Join(vals, ", "))
			}
		}
	}
	if len(parts) == 0 {
		for _, vals := range dec.Answers {
			if len(vals) > 0 {
				parts = append(parts, strings.Join(vals, ", "))
			}
		}
	}
	if txt := strings.TrimSpace(dec.Text); txt != "" {
		parts = append(parts, txt)
	}
	if len(parts) == 0 {
		return "Proceed with your best judgment."
	}
	return strings.Join(parts, "\n")
}

func handleCodexAsyncQuestions(s *codexSession, at *codexActiveTurn, item codexThreadItem) {
	s.mu.Lock()
	if at == nil || at.onInteraction == nil || len(item.Questions) == 0 {
		s.mu.Unlock()
		return
	}
	if at.handledQuestions == nil {
		at.handledQuestions = map[string]bool{}
	}
	key := firstNonEmptyStr(item.ID, item.Text)
	if at.handledQuestions[key] {
		s.mu.Unlock()
		return
	}
	at.handledQuestions[key] = true
	handler := at.onInteraction
	turnCtx := at.turnCtx
	tid := at.turnID
	threadID := s.threadID
	s.mu.Unlock()

	if turnCtx == nil {
		turnCtx = context.Background()
	}
	qs := make([]InteractionQuestion, 0, len(item.Questions))
	for i, q := range item.Questions {
		opts := make([]InteractionOption, 0, len(q.Options))
		for _, o := range q.Options {
			if strings.TrimSpace(o) != "" {
				opts = append(opts, InteractionOption{Label: o})
			}
		}
		qs = append(qs, InteractionQuestion{
			ID:       fmt.Sprintf("q%d", i+1),
			Question: firstNonEmptyStr(q.Title, item.Text),
			IsOther:  true,
			Options:  opts,
		})
	}
	req := InteractionRequest{
		Kind:      InteractionInput,
		ToolName:  "request_user_input_async",
		Summary:   truncateSummary(firstNonEmptyStr(qs[0].Question, item.Text, "Codex asked a question"), 160),
		Questions: qs,
	}

	go func() {
		dec, err := handler(turnCtx, req)
		if err != nil || dec.Decision == DecisionCancelTurn {
			if tid != "" {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_, _ = s.request(ctx, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": tid})
			}
			return
		}
		ansText := formatInteractionAnswerText(req, dec)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = s.request(ctx, "turn/steer", map[string]any{
			"threadId":       threadID,
			"expectedTurnId": tid,
			"input": []map[string]any{
				{"type": "text", "text": ansText},
			},
		})
	}()
}
