package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (s *deepseekSession) handleAgyServerRequest(proc workerProcess, rawID json.RawMessage, method string, params json.RawMessage) {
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

func (s *deepseekSession) handleAgyPermissionRequest(proc workerProcess, idVal any, params json.RawMessage) {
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
	effApproval := firstNonEmpty(s.agyEffectiveApproval, s.openSpec.ApprovalMode)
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

	ireq, permOpts := parseDeepSeekPermissionRequest(params, fallbackRaw, detail, fallbackKind)
	replyDecision := func(dec string) {
		res, _ := buildDeepSeekPermissionReply(permOpts, InteractionDecision{Decision: dec})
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
		go resolveDeepSeekPermission(s, proc, idVal, sid, active, handler, turnCtx, ireq, permOpts)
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

func pathsTouchHardRedline(paths []string, workspaceRoot, nodeHome string) bool {
	return pathsTouchHardRedlineInDir(paths, workspaceRoot, "", nodeHome)
}

func pathsTouchHardRedlineInDir(paths []string, workspaceRoot, workdir, nodeHome string) bool {
	canonWS, _ := harnesses.CanonicalPath(workspaceRoot)
	relBase, wdErrPath := resolveCommandBaseDir(canonWS, workdir)
	if wdErrPath != "" {
		resolved, rawAbs := expandCandidatePathWithRaw(wdErrPath, canonWS)
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			return true
		}
	}
	for _, p := range paths {
		clean := strings.TrimSpace(strings.Trim(p, `"'`+"`"))
		if clean == "" {
			continue
		}
		if canonWS == "" && (clean == "." || clean == "./" || clean == `.\`) {
			continue
		}
		resolved, rawAbs := expandCandidatePathWithRaw(clean, relBase)
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			return true
		}
	}
	return false
}

func commandTouchesHardRedline(cmd, workspaceRoot, nodeHome string) bool {
	return commandTouchesHardRedlineInDir(cmd, workspaceRoot, "", nodeHome)
}

func commandTouchesHardRedlineInDir(cmd, workspaceRoot, workdir, nodeHome string) bool {
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	canonWS, _ := harnesses.CanonicalPath(workspaceRoot)
	if hasSensitiveCredentialRef(cmd, canonWS) {
		return true
	}
	relBase, wdErrPath := resolveCommandBaseDir(canonWS, workdir)
	if wdErrPath != "" {
		resolved, rawAbs := expandCandidatePathWithRaw(wdErrPath, canonWS)
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			return true
		}
	}
	for _, raw := range extractCommandPaths(cmd) {
		clean := strings.TrimSpace(strings.Trim(raw, `"'`+"`"))
		if clean == "" {
			continue
		}
		resolved, rawAbs := expandCandidatePathWithRaw(clean, canonWS)
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			return true
		}
	}
	for _, item := range extractTrackedCommandPaths(cmd, relBase, canonWS, true) {
		resolved, rawAbs := expandCandidatePathWithRaw(item.raw, item.base)
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			return true
		}
	}
	for _, tok := range splitAgyCommandArgs(cmd) {
		clean := strings.TrimSpace(strings.Trim(tok, `"'`+"`"))
		if clean == "" || strings.HasPrefix(clean, "-") {
			continue
		}
		if clean == "." || clean == "./" || clean == `.\` {
			if canonWS == "" {
				continue
			}
			if isHardRedlineTarget(canonWS, "", nodeHome, canonWS) {
				return true
			}
			continue
		}
	}
	return false
}

// splitAgyCommandArgs splits a command string into tokens while preserving
// quoted paths containing spaces (single or double quotes).
func splitAgyCommandArgs(cmd string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			flush()
			continue
		}
		cur.WriteByte(c)
	}
	flush()
	return out
}

// isClaudeAlignedReadOnlyGitCommand matches Claude Code's ask_human auto-allow
// set: Bash(git status*), Bash(git diff*), Bash(git log*) without shell chaining
// or file-writing flags such as --output.
func isClaudeAlignedReadOnlyGitCommand(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || strings.ContainsAny(cmd, "|&;><$`\r\n") {
		return false
	}
	fields := splitAgyCommandArgs(cmd)
	if len(fields) < 2 || !strings.EqualFold(fields[0], "git") {
		return false
	}
	sub := strings.ToLower(fields[1])
	if sub != "status" && sub != "diff" && sub != "log" {
		return false
	}
	return !hasGitWriteFlag(fields[2:])
}

func hasGitWriteFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		la := strings.ToLower(a)
		if la == "--output" || strings.HasPrefix(la, "--output=") {
			return true
		}
	}
	return false
}

// isSafeReadOnlyAgyCommand permits common inspection commands (git read-only,
// rg, Select-String, Get-ChildItem, ls, dir, Get-Content, findstr, etc.) in
// read_only workers while blocking redirections, chaining, subshells, and writes.
func isSafeReadOnlyAgyCommand(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || strings.ContainsAny(cmd, ";><`\r\n") || strings.Contains(cmd, "&&") || strings.Contains(cmd, "||") || strings.Contains(cmd, "$(") {
		return false
	}
	segments := strings.Split(cmd, "|")
	for i, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			return false
		}
		fields := splitAgyCommandArgs(seg)
		if len(fields) == 0 {
			return false
		}
		head := strings.ToLower(strings.TrimSuffix(fields[0], ".exe"))
		if i > 0 && isSafeReadOnlyPipeFilter(head) {
			continue
		}
		if !isSafeReadOnlySegment(head, fields[1:]) {
			return false
		}
	}
	return true
}

func isSafeReadOnlyPipeFilter(head string) bool {
	switch head {
	case "select-object", "select", "sort-object", "sort", "where-object", "where", "?",
		"measure-object", "measure", "format-table", "ft", "format-list", "fl",
		"findstr", "rg", "grep", "select-string", "sls", "head", "tail", "wc", "uniq":
		return true
	}
	return false
}

func isSafeReadOnlySegment(head string, args []string) bool {
	switch head {
	case "rg", "grep", "select-string", "sls", "findstr", "get-childitem", "gci", "dir", "ls",
		"get-content", "gc", "cat", "type", "head", "tail", "wc", "tree", "pwd", "get-location", "which", "where.exe", "where":
		return true
	case "git":
		return isSafeReadOnlyGitArgs(args)
	case "go":
		if len(args) == 0 {
			return false
		}
		switch strings.ToLower(args[0]) {
		case "list", "version", "doc":
			return true
		case "env":
			for _, a := range args[1:] {
				la := strings.ToLower(a)
				if la == "-w" || la == "-u" || strings.HasPrefix(la, "-w=") || strings.HasPrefix(la, "-u=") {
					return false
				}
			}
			return true
		}
		return false
	case "node", "python", "python3":
		return len(args) == 1 && (args[0] == "-v" || args[0] == "--version")
	default:
		return false
	}
}

func isSafeReadOnlyGitArgs(args []string) bool {
	// Skip harmless global read flags like --no-pager.
	i := 0
	for i < len(args) {
		a := strings.ToLower(args[i])
		if a == "--no-pager" {
			i++
			continue
		}
		if a == "-c" || a == "--git-dir" || a == "--work-tree" || strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree=") {
			return false
		}
		break
	}
	if i >= len(args) {
		return false
	}
	sub := strings.ToLower(args[i])
	rest := args[i+1:]
	switch sub {
	case "diff", "log", "show":
		return !hasGitWriteFlag(rest)
	case "status", "rev-parse", "ls-files", "grep", "describe", "blame", "shortlog":
		return true
	case "branch", "tag":
		return isSafeReadOnlyGitBranchOrTag(sub, rest)
	default:
		return false
	}
}

func isSafeReadOnlyGitBranchOrTag(sub string, rest []string) bool {
	if len(rest) == 0 {
		return true
	}
	listMode, expectRequired, allowOptional := false, false, false
	for _, raw := range rest {
		if expectRequired {
			expectRequired = false
			continue
		}
		la := strings.ToLower(raw)
		if !strings.HasPrefix(la, "-") {
			if allowOptional {
				allowOptional = false
				continue
			}
			if !listMode {
				return false
			}
			continue
		}
		allowOptional = false
		switch la {
		case "-l", "--list":
			listMode = true
		case "--contains", "--no-contains", "--merged", "--no-merged", "--points-at":
			allowOptional = true
		case "--sort", "--format":
			expectRequired = true
		case "-i", "--ignore-case", "--color", "--no-color", "--column", "--no-column":
		default:
			if !isSafeReadOnlyGitListFlag(sub, la) {
				return false
			}
		}
	}
	return !expectRequired
}

func isSafeReadOnlyGitListFlag(sub, la string) bool {
	if sub == "branch" {
		switch la {
		case "-a", "--all", "-r", "--remotes", "-v", "-vv", "--verbose", "--show-current", "--abbrev", "--no-abbrev":
			return true
		}
	} else if la == "-n" || strings.HasPrefix(la, "-n") {
		return true
	}
	for _, pfx := range []string{"--contains=", "--no-contains=", "--merged=", "--no-merged=", "--points-at=", "--sort=", "--format=", "--color=", "--abbrev="} {
		if strings.HasPrefix(la, pfx) {
			return true
		}
	}
	return false
}

// --- Native ACP elicitation/create (ask_question) ---

type agyElicitationField struct {
	key        string
	otherKey   string
	multi      bool
	optionByID map[string]string // label/const -> const value
	question   InteractionQuestion
}

type agyElicitationSchema struct {
	SessionID       string `json:"sessionId"`
	ToolCallID      string `json:"toolCallId"`
	Mode            string `json:"mode"`
	Message         string `json:"message"`
	RequestedSchema struct {
		Properties map[string]agySchemaProperty `json:"properties"`
		Required   []string                     `json:"required"`
	} `json:"requestedSchema"`
}

type agySchemaProperty struct {
	Type        string `json:"type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Enum        []string `json:"enum"`
	OneOf       []struct {
		Const string `json:"const"`
		Title string `json:"title"`
	} `json:"oneOf"`
	Items *struct {
		Type  string   `json:"type"`
		Enum  []string `json:"enum"`
		OneOf []struct {
			Const string `json:"const"`
			Title string `json:"title"`
		} `json:"oneOf"`
	} `json:"items"`
}

func (s *deepseekSession) handleAgyElicitationRequest(proc workerProcess, idVal any, params json.RawMessage) {
	var ep agyElicitationSchema
	if err := json.Unmarshal(params, &ep); err != nil {
		_ = s.writeJSONForProc(proc, map[string]any{
			"jsonrpc": "2.0",
			"id":      idVal,
			"error":   map[string]any{"code": -32602, "message": "invalid elicitation/create params"},
		})
		return
	}
	if ep.Mode != "" && ep.Mode != "form" {
		_ = s.writeJSONForProc(proc, map[string]any{
			"jsonrpc": "2.0",
			"id":      idVal,
			"error":   map[string]any{"code": -32602, "message": "unsupported elicitation mode"},
		})
		return
	}

	s.mu.Lock()
	active, sid := s.active, s.sessionID
	var handler InteractionHandler
	var turnCtx context.Context
	if active != nil {
		handler, turnCtx = active.onInteraction, active.turnCtx
	}
	live := active != nil && !active.interrupted && (ep.SessionID == "" || ep.SessionID == sid)
	s.mu.Unlock()

	if !live || handler == nil {
		_ = s.writeJSONForProc(proc, map[string]any{"jsonrpc": "2.0", "id": idVal, "result": map[string]any{"action": "cancel"}})
		return
	}

	fields, qs := parseAgyElicitationFields(ep)
	summary := firstNonEmpty(ep.Message, "Antigravity requested user input")
	if len(qs) > 0 && qs[0].Question != "" {
		summary = qs[0].Question
	}
	ireq := InteractionRequest{
		Kind:             InteractionInput,
		ToolName:         "ask_question",
		Summary:          truncateSummary(summary, 160),
		ExplicitRequired: len(ep.RequestedSchema.Properties) > 0,
		Questions:        qs,
	}
	if turnCtx == nil {
		turnCtx = context.Background()
	}

	go func() {
		dec, err := handler(turnCtx, ireq)
		if err != nil {
			dec = InteractionDecision{Decision: DecisionCancelTurn, Message: err.Error()}
		}
		switch dec.Decision {
		case DecisionAnswer:
			content := buildAgyElicitationContent(fields, dec)
			_ = s.writeJSONForProc(proc, map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result": map[string]any{
					"action":  "accept",
					"content": content,
				},
			})
		case DecisionDeny:
			_ = s.writeJSONForProc(proc, map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result":  map[string]any{"action": "decline"},
			})
		default:
			s.mu.Lock()
			if s.active == active {
				if dec.Actor == "policy" {
					s.active.blockedCode = TurnBlockedUserInput
					s.active.blockedMsg = firstNonEmptyStr(dec.Message, "Blocked interactive question")
				} else {
					s.active.interrupted = true
				}
			}
			s.mu.Unlock()
			_ = s.writeJSONForProc(proc, map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result":  map[string]any{"action": "cancel"},
			})
			if sid != "" {
				_ = s.sendTurnCancelOnce(proc, active, sid)
			}
		}
	}()
}

func parseAgyElicitationFields(ep agyElicitationSchema) ([]agyElicitationField, []InteractionQuestion) {
	props := ep.RequestedSchema.Properties
	otherKeys := map[string]bool{}
	var baseKeys []string
	for k := range props {
		if strings.HasSuffix(k, "_other") {
			base := strings.TrimSuffix(k, "_other")
			if _, ok := props[base]; ok {
				otherKeys[k] = true
				continue
			}
		}
		baseKeys = append(baseKeys, k)
	}
	sort.Slice(baseKeys, func(i, j int) bool {
		ni, oki := parseQIndex(baseKeys[i])
		nj, okj := parseQIndex(baseKeys[j])
		if oki && okj {
			return ni < nj
		}
		if oki != okj {
			return oki
		}
		return baseKeys[i] < baseKeys[j]
	})

	reqSet := map[string]bool{}
	for _, rk := range ep.RequestedSchema.Required {
		reqSet[rk] = true
	}
	fields := make([]agyElicitationField, 0, len(baseKeys))
	qs := make([]InteractionQuestion, 0, len(baseKeys))
	for _, k := range baseKeys {
		prop := props[k]
		f := agyElicitationField{
			key:        k,
			multi:      prop.Type == "array",
			optionByID: map[string]string{},
		}
		if otherKeys[k+"_other"] {
			f.otherKey = k + "_other"
		}
		q := InteractionQuestion{
			ID:       k,
			Question: firstNonEmpty(prop.Title, prop.Description, k),
			Multi:    f.multi,
			IsOther:  f.otherKey != "" || (len(prop.OneOf) == 0 && len(prop.Enum) == 0 && prop.Items == nil),
			Required: reqSet[k],
		}
		addOpt := func(c, title string) {
			label := firstNonEmpty(title, c)
			if label == "" {
				return
			}
			val := firstNonEmpty(c, label)
			q.Options = append(q.Options, InteractionOption{Label: label})
			f.optionByID[strings.ToLower(label)] = val
			f.optionByID[strings.ToLower(val)] = val
		}
		for _, o := range prop.OneOf {
			addOpt(o.Const, o.Title)
		}
		for _, e := range prop.Enum {
			addOpt(e, e)
		}
		if prop.Items != nil {
			for _, o := range prop.Items.OneOf {
				addOpt(o.Const, o.Title)
			}
			for _, e := range prop.Items.Enum {
				addOpt(e, e)
			}
		}
		f.question = q
		fields = append(fields, f)
		qs = append(qs, q)
	}
	if len(qs) == 0 {
		q := InteractionQuestion{ID: "answer", Question: firstNonEmpty(ep.Message, "Provide input"), IsOther: true}
		fields = append(fields, agyElicitationField{key: "answer", question: q})
		qs = append(qs, q)
	}
	return fields, qs
}

func parseQIndex(k string) (int, bool) {
	if !strings.HasPrefix(k, "q") || len(k) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(k[1:])
	return n, err == nil
}

func buildAgyElicitationContent(fields []agyElicitationField, dec InteractionDecision) map[string]any {
	content := map[string]any{}
	fallbackText := strings.TrimSpace(dec.Text)
	usedFallback := false
	for _, f := range fields {
		rawVals := dec.Answers[f.key]
		if len(rawVals) == 0 && f.question.Question != "" {
			rawVals = dec.Answers[f.question.Question]
		}
		var vals []string
		for _, v := range rawVals {
			if tv := strings.TrimSpace(v); tv != "" {
				vals = append(vals, tv)
			}
		}
		if len(vals) == 0 && !usedFallback && fallbackText != "" {
			vals = []string{fallbackText}
			usedFallback = true
		}
		if len(vals) == 0 {
			continue
		}
		if f.multi {
			var chosen []string
			var custom []string
			for _, v := range vals {
				v = strings.TrimSpace(v)
				if v == "" {
					continue
				}
				if mapped, ok := f.optionByID[strings.ToLower(v)]; ok {
					chosen = append(chosen, mapped)
				} else if f.otherKey != "" {
					custom = append(custom, v)
				} else {
					chosen = append(chosen, v)
				}
			}
			if len(chosen) > 0 {
				content[f.key] = chosen
			}
			if len(custom) > 0 && f.otherKey != "" {
				content[f.otherKey] = strings.Join(custom, ", ")
			}
			continue
		}
		v := ""
		for i := len(vals) - 1; i >= 0; i-- {
			if cand := strings.TrimSpace(vals[i]); cand != "" {
				v = cand
				break
			}
		}
		if v == "" {
			continue
		}
		if mapped, ok := f.optionByID[strings.ToLower(v)]; ok {
			content[f.key] = mapped
		} else if f.otherKey != "" {
			content[f.otherKey] = v
		} else {
			content[f.key] = v
		}
	}
	if len(content) == 0 && fallbackText != "" {
		content["answer"] = fallbackText
	}
	return content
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
