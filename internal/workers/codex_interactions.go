package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

type codexFileSystemSpecialPath struct {
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Subpath string `json:"subpath"`
}

type codexFileSystemPath struct {
	Type    string                      `json:"type"` // path | glob_pattern | special
	Path    string                      `json:"path"`
	Pattern string                      `json:"pattern"`
	Value   *codexFileSystemSpecialPath `json:"value"`
}

type codexFileSystemEntry struct {
	Access string              `json:"access"` // read | write | deny
	Path   codexFileSystemPath `json:"path"`
}

type codexPermissionProfile struct {
	FileSystem *struct {
		Write   []string               `json:"write"`
		Read    []string               `json:"read"`
		Entries []codexFileSystemEntry `json:"entries"`
	} `json:"fileSystem"`
	Network *struct {
		Enabled *bool `json:"enabled"`
	} `json:"network"`
}

type codexNetworkApprovalContext struct {
	Host     string `json:"host"`
	Protocol string `json:"protocol"`
}

func appendUniquePath(dst []string, raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" || slices.Contains(dst, s) {
		return dst
	}
	return append(dst, s)
}

func globBasePrefix(pattern string) (string, bool) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return "", false
	}
	idx := strings.IndexAny(pattern, "*?[")
	if idx < 0 {
		return pattern, false
	}
	prefix := strings.TrimRight(pattern[:idx], `/\`)
	if prefix == "" || (len(prefix) == 2 && prefix[1] == ':') {
		return "", true
	}
	return prefix, false
}

func formatCodexFileSystemPath(p codexFileSystemPath) (display, riskPath string, broadScope bool) {
	switch strings.TrimSpace(p.Type) {
	case "path":
		s := strings.TrimSpace(p.Path)
		return s, s, false
	case "glob_pattern":
		s := strings.TrimSpace(p.Pattern)
		if s == "" {
			return "", "", false
		}
		base, broad := globBasePrefix(s)
		return s, base, broad
	case "special":
		if p.Value == nil {
			return "special", "", true
		}
		kind := strings.TrimSpace(p.Value.Kind)
		sub := strings.TrimSpace(p.Value.Subpath)
		switch kind {
		case "root":
			return "special:root", "", true
		case "minimal":
			return "special:minimal", "", false
		case "project_roots":
			if sub != "" {
				return "project_roots/" + strings.TrimLeft(sub, `/\`), "", false
			}
			return "project_roots", "", false
		case "tmpdir":
			return "tmpdir", os.TempDir(), false
		case "slash_tmp":
			return "/tmp", "/tmp", false
		case "unknown":
			target := strings.TrimSpace(p.Value.Path)
			if target != "" && sub != "" {
				target = filepath.Join(target, sub)
			}
			if target == "" {
				return "special:unknown", "", true
			}
			return target, target, false
		default:
			if kind == "" {
				kind = "unknown"
			}
			return "special:" + kind, "", true
		}
	default:
		if s := strings.TrimSpace(p.Path); s != "" {
			return s, s, false
		}
		return "", "", false
	}
}

func extractCodexPermissions(prof *codexPermissionProfile) (paths, readPaths, writePaths []string, network, broadScope bool) {
	if prof == nil {
		return nil, nil, nil, false, false
	}
	if prof.FileSystem != nil {
		for _, w := range prof.FileSystem.Write {
			writePaths = appendUniquePath(writePaths, w)
			paths = appendUniquePath(paths, w)
		}
		for _, r := range prof.FileSystem.Read {
			readPaths = appendUniquePath(readPaths, r)
			paths = appendUniquePath(paths, r)
		}
		for _, entry := range prof.FileSystem.Entries {
			access := strings.ToLower(strings.TrimSpace(entry.Access))
			if access == "deny" {
				continue
			}
			disp, riskPath, broad := formatCodexFileSystemPath(entry.Path)
			if broad {
				broadScope = true
			}
			if riskPath != "" {
				paths = appendUniquePath(paths, riskPath)
			}
			switch access {
			case "read":
				readPaths = appendUniquePath(readPaths, disp)
			case "write":
				writePaths = appendUniquePath(writePaths, disp)
			default:
				if disp != "" {
					writePaths = appendUniquePath(writePaths, disp)
					broadScope = true
				}
			}
		}
	}
	if prof.Network != nil && prof.Network.Enabled != nil && *prof.Network.Enabled {
		network = true
	}
	return paths, readPaths, writePaths, network, broadScope
}

func formatCodexNetworkTarget(nc *codexNetworkApprovalContext) string {
	if nc == nil {
		return ""
	}
	host := strings.TrimSpace(nc.Host)
	if host == "" {
		return ""
	}
	proto := strings.TrimSpace(nc.Protocol)
	if proto == "" {
		return host
	}
	return proto + "://" + host
}

func parseCodexInteractionRequest(method string, params json.RawMessage) InteractionRequest {
	return parseCodexInteractionRequestWithItems(method, params, nil)
}

func parseCodexInteractionRequestWithItems(method string, params json.RawMessage, itemPaths map[string][]string) InteractionRequest {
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
			Command                string                       `json:"command"`
			Cwd                    string                       `json:"cwd"`
			Reason                 string                       `json:"reason"`
			Paths                  []string                     `json:"paths"`
			AdditionalPermissions  *codexPermissionProfile      `json:"additionalPermissions"`
			NetworkApprovalContext *codexNetworkApprovalContext `json:"networkApprovalContext"`
		}
		_ = json.Unmarshal(params, &p)
		paths := append([]string(nil), p.Paths...)
		extraPaths, readPaths, writePaths, network, broadScope := extractCodexPermissions(p.AdditionalPermissions)
		for _, ep := range extraPaths {
			paths = appendUniquePath(paths, ep)
		}
		netTarget := formatCodexNetworkTarget(p.NetworkApprovalContext)
		if netTarget != "" {
			network = true
		}
		summary := firstNonEmpty(truncateSummary(p.Command, 160), p.Reason, "Run command")
		return InteractionRequest{
			Kind:             InteractionApproval,
			ToolName:         "commandExecution",
			Summary:          summary,
			Command:          p.Command,
			Workdir:          strings.TrimSpace(p.Cwd),
			Paths:            paths,
			ReadPaths:        readPaths,
			WritePaths:       writePaths,
			NetworkRequested: network,
			NetworkTarget:    netTarget,
			BroadScope:       broadScope,
			Reason:           p.Reason,
		}

	case "item/fileChange/requestApproval", "applyPatchApproval":
		var p struct {
			ItemID    string                 `json:"itemId"`
			Reason    string                 `json:"reason"`
			GrantRoot string                 `json:"grantRoot"`
			Changes   []codexFileChangeEntry `json:"changes"`
		}
		_ = json.Unmarshal(params, &p)
		var paths, writePaths []string
		if p.GrantRoot != "" {
			paths = appendUniquePath(paths, p.GrantRoot)
			writePaths = appendUniquePath(writePaths, p.GrantRoot)
		}
		for _, c := range p.Changes {
			paths = appendUniquePath(paths, c.Path)
			writePaths = appendUniquePath(writePaths, c.Path)
			if c.Kind != nil {
				paths = appendUniquePath(paths, c.Kind.MovePath)
				writePaths = appendUniquePath(writePaths, c.Kind.MovePath)
			}
		}
		if p.ItemID != "" && len(itemPaths) > 0 {
			for _, ip := range itemPaths[p.ItemID] {
				paths = appendUniquePath(paths, ip)
				writePaths = appendUniquePath(writePaths, ip)
			}
		}
		scopeIncomplete := len(paths) == 0
		summary := firstNonEmpty(p.Reason, strings.Join(writePaths, ", "), "Modify files")
		return InteractionRequest{
			Kind:            InteractionApproval,
			ToolName:        "fileChange",
			Summary:         truncateSummary(summary, 160),
			Paths:           paths,
			WritePaths:      writePaths,
			ScopeIncomplete: scopeIncomplete,
			Reason:          p.Reason,
		}

	case "item/permissions/requestApproval":
		var p struct {
			Cwd         string                 `json:"cwd"`
			Reason      string                 `json:"reason"`
			Permissions codexPermissionProfile `json:"permissions"`
		}
		_ = json.Unmarshal(params, &p)
		paths, readPaths, writePaths, networkRequested, broadScope := extractCodexPermissions(&p.Permissions)
		summary := firstNonEmpty(p.Reason, "Grant additional permissions")
		if networkRequested {
			summary = firstNonEmpty(p.Reason, "Enable network access")
		}
		return InteractionRequest{
			Kind:             InteractionApproval,
			ToolName:         "permissions",
			Summary:          truncateSummary(summary, 160),
			Workdir:          strings.TrimSpace(p.Cwd),
			Paths:            paths,
			ReadPaths:        readPaths,
			WritePaths:       writePaths,
			NetworkRequested: networkRequested,
			BroadScope:       broadScope,
			Reason:           p.Reason,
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

	return nil, map[string]any{"code": -32001, "message": firstNonEmpty(dec.Message, "Unsupported interactive request")}, true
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
	key := firstNonEmpty(item.ID, item.Text)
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
			Question: firstNonEmpty(q.Title, item.Text),
			IsOther:  true,
			Options:  opts,
		})
	}
	req := InteractionRequest{
		Kind:      InteractionInput,
		ToolName:  "request_user_input_async",
		Summary:   truncateSummary(firstNonEmpty(qs[0].Question, item.Text, "Codex asked a question"), 160),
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
