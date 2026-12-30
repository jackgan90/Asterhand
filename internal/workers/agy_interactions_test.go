package workers

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestAgyReadOnlyAndClaudeGitCommandFilters(t *testing.T) {
	scope := agyReadScope{root: t.TempDir(), nodeHome: t.TempDir()}
	for _, okCmd := range []string{
		"git status --short",
		"git diff HEAD~1",
		"git diff -- .",
		"git log -n 5 --oneline",
		"git -C F:/other/repo log -2 --oneline",
		"git log; git diff",
		"rg TODO . | Select-Object -First 20",
		"Get-ChildItem -Recurse | Select-Object -First 20",
		"git branch -a",
		"git tag -l v*",
		"go list ./...",
	} {
		if err := scope.checkReadOnlyExecArgs(okCmd, ""); err != nil {
			t.Errorf("expected readonly_exec command allowed: %q (%v)", okCmd, err)
		}
	}
	if scope.checkReadOnlyExecArgs("", "") == nil {
		t.Fatal("expected empty readonly_exec command denied")
	}
	ws := t.TempDir()
	nodeHome := t.TempDir()
	if commandTouchesHardRedline("git diff -- .", ws, nodeHome) {
		t.Fatal("git diff -- . inside normal workspace must NOT trigger hard redline")
	}
	if commandTouchesHardRedline("rg TODO .", ws, nodeHome) {
		t.Fatal("rg TODO . inside normal workspace must NOT trigger hard redline")
	}
	if !commandTouchesHardRedline("Get-Content "+filepath.Join(nodeHome, "node.json"), ws, nodeHome) {
		t.Fatal("command referencing nodeHome must trigger hard redline")
	}
	if !commandTouchesHardRedline("rg secret ~/.ssh/id_rsa", ws, nodeHome) {
		t.Fatal("command referencing ~/.ssh must trigger hard redline")
	}
	if pathsTouchHardRedline([]string{"."}, ws, nodeHome) {
		t.Fatal("relative '.' path inside normal workspace must NOT trigger hard redline")
	}
	if !pathsTouchHardRedline([]string{filepath.Join(nodeHome, "secrets.json")}, ws, nodeHome) {
		t.Fatal("nodeHome path must trigger hard redline")
	}
	for _, okGit := range []string{"git status", "git status --short", "git diff main", "git log -n 3"} {
		if !isClaudeAlignedReadOnlyGitCommand(okGit) {
			t.Errorf("expected claude-aligned read-only git: %q", okGit)
		}
	}
	for _, badGit := range []string{"git status && echo x", "git status | cat", "git commit -m a", "git show HEAD"} {
		if isClaudeAlignedReadOnlyGitCommand(badGit) {
			t.Errorf("expected rejected claude-aligned git: %q", badGit)
		}
	}
}

func TestAgyPermissionPoliciesAndCancelTurn(t *testing.T) {
	p := newPipeFakeProc()
	defer p.finish()
	a := NewAntigravityAdapter()
	var cancelled bool
	turnCtx, turnCancel := context.WithCancel(context.Background())
	defer turnCancel()
	active := &acpActiveTurn{
		sessionID:  "s1",
		turnCtx:    turnCtx,
		turnCancel: turnCancel,
		onInteraction: func(_ context.Context, req InteractionRequest) (InteractionDecision, error) {
			if strings.Contains(req.Command, "strict_trigger") {
				return InteractionDecision{Decision: DecisionCancelTurn, Actor: "policy", Message: "strict_deny policy"}, nil
			}
			return InteractionDecision{Decision: DecisionAllowOnce, Actor: "human"}, nil
		},
	}
	s := &acpSession{proc: p, adapter: &a.acpWorkerAdapter, active: active, sessionID: "s1"}
	dec := json.NewDecoder(p.inR)

	sendPerm := func(access, approval, name, kind string, rawInput map[string]any) (string, string) {
		s.openSpec.AccessMode = access
		s.openSpec.ApprovalMode = approval
		raw, _ := json.Marshal(map[string]any{
			"sessionId": "s1",
			"toolCall":  map[string]any{"name": name, "kind": kind, "rawInput": rawInput},
			"options":   []map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "deny", "kind": "reject_once"}},
		})
		go s.handleAgyServerRequest(p, json.RawMessage(`"perm-1"`), "session/request_permission", raw)
		var resp struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Result struct {
				Outcome struct {
					Outcome  string `json:"outcome"`
					OptionID string `json:"optionId"`
				} `json:"outcome"`
			} `json:"result"`
		}
		if err := dec.Decode(&resp); err != nil {
			t.Fatal(err)
		}
		return resp.Result.Outcome.Outcome, resp.Result.Outcome.OptionID
	}

	// 1. Recursive asterhand MCP is always denied even in workspace_write.
	if _, opt := sendPerm(harnesses.AccessWorkspaceWrite, ApprovalModeAskHuman, "mcp_asterhand_workers_create", "other", nil); opt != "deny" {
		t.Fatalf("expected asterhand MCP deny, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessWorkspaceWrite, ApprovalModeAskHuman, "call_mcp_tool", "other", map[string]any{"ServerName": "asterhand", "ToolName": "workers_send"}); opt != "deny" {
		t.Fatalf("expected call_mcp_tool asterhand deny, got %q", opt)
	}
	// 2. Read-only AGY delegates shell queries strictly to asterhand_ro/readonly_exec
	// and rejects native run_command, edits, unrelated MCP servers, and protected paths.
	s.openSpec.WorkspaceRoot = t.TempDir()
	s.openSpec.NodeHome = t.TempDir()
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "call_mcp_tool", "execute", map[string]any{
		"ServerName": ReadOnlyMCPServerName,
		"ToolName":   ReadOnlyMCPToolName,
		"Arguments":  map[string]any{"command": "git -C . log -2 --oneline; rg --files | Select-Object -First 1"},
	}); opt != "allow" {
		t.Fatalf("expected read_only asterhand_ro/readonly_exec allow, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "mcp_"+ReadOnlyMCPServerName+"_"+ReadOnlyMCPToolName, "execute", map[string]any{
		"command": "git status --short",
	}); opt != "allow" {
		t.Fatalf("expected direct mcp_asterhand_ro_readonly_exec allow, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "", "execute", map[string]any{
		"ServerName": ReadOnlyMCPServerName,
		"ToolName":   ReadOnlyMCPToolName,
		"Arguments":  map[string]any{"command": "git status --short"},
	}); opt != "allow" {
		t.Fatalf("expected unnamed ACP call_mcp_tool asterhand_ro/readonly_exec allow, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessWorkspaceWrite, ApprovalModeAskHuman, "", "other", map[string]any{
		"ServerName": "asterhand",
		"ToolName":   "workers_send",
	}); opt != "deny" {
		t.Fatalf("expected unnamed ACP recursive asterhand MCP deny, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "call_mcp_tool", "execute", map[string]any{
		"ServerName": ReadOnlyMCPServerName,
		"ToolName":   ReadOnlyMCPToolName,
		"Arguments":  map[string]any{"command": "Get-Content " + filepath.Join(s.openSpec.NodeHome, "node.json")},
	}); opt != "deny" {
		t.Fatalf("expected read_only readonly_exec targeting nodeHome denied, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "call_mcp_tool", "execute", map[string]any{
		"ServerName": "renderdocmcp",
		"ToolName":   "execute_python",
		"Arguments":  map[string]any{"script": "print(1)"},
	}); opt != "deny" {
		t.Fatalf("expected unrelated third-party MCP denied in read_only, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "run_command", "execute", map[string]any{"CommandLine": "git status --short"}); opt != "deny" {
		t.Fatalf("expected native run_command denied in read_only, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "read_file", "read", map[string]any{"AbsolutePath": filepath.Join(s.openSpec.WorkspaceRoot, "main.go")}); opt != "allow" {
		t.Fatalf("expected workspace read_file allow, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "read_file", "read", map[string]any{"AbsolutePath": filepath.Join(s.openSpec.NodeHome, "secret")}); opt != "deny" {
		t.Fatal("absolute file target not protected")
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "read_file", "read", map[string]any{"AbsolutePath": filepath.Join(s.openSpec.WorkspaceRoot, "a.go"), "BypassSandbox": true}); opt != "deny" {
		t.Fatal("sandbox override accepted")
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "edit_file", "edit", map[string]any{"Path": "hello.txt"}); opt != "deny" {
		t.Fatalf("expected read_only edit deny, got %q", opt)
	}
	// 3. workspace_write + ask_human (including auto downgraded to ask_human) auto-allows git diff without hitting interaction handler.
	s.agyStateLocked().effectiveApproval = ApprovalModeAskHuman
	if _, opt := sendPerm(harnesses.AccessWorkspaceWrite, ApprovalModeAuto, "run_command", "execute", map[string]any{"CommandLine": "git diff HEAD"}); opt != "allow" {
		t.Fatalf("expected downgraded auto->ask_human git diff allow, got %q", opt)
	}
	s.agyStateLocked().effectiveApproval = ""
	// 4. DecisionCancelTurn (strict_deny) sends outcome=cancelled AND session/cancel notification + sets TurnBlockedApproval.
	outcome, _ := sendPerm(harnesses.AccessWorkspaceWrite, ApprovalModeStrictDeny, "run_command", "execute", map[string]any{"CommandLine": "echo strict_trigger"})
	if outcome != "cancelled" {
		t.Fatalf("expected cancelled outcome on strict_deny, got %q", outcome)
	}
	var cancelNotif struct {
		Method string `json:"method"`
	}
	if err := dec.Decode(&cancelNotif); err != nil || cancelNotif.Method != "session/cancel" {
		t.Fatalf("expected session/cancel notification, got %+v err=%v", cancelNotif, err)
	}
	s.mu.Lock()
	cancelled = active.blockedCode == TurnBlockedApproval
	s.mu.Unlock()
	if !cancelled {
		t.Fatalf("expected blockedCode=%s, got %q", TurnBlockedApproval, active.blockedCode)
	}
}

func TestAgyElicitationMultiSelect(t *testing.T) {
	// AGY uses items.anyOf for multi-select and a sibling field for free text.
	const request = `{"requestedSchema":{"type":"object","properties":{
		"q1":{"type":"array","title":"Select two fruits","items":{"anyOf":[
			{"const":"1","title":"Apple"},
			{"const":"2","title":"Pear"},
			{"const":"3","title":"Plum"}
		]}},
		"q1_other":{"type":"string","title":"Other"}
	}}}`
	var ep agyElicitationSchema
	if err := json.Unmarshal([]byte(request), &ep); err != nil {
		t.Fatal(err)
	}
	fields, questions := parseAgyElicitationFields(ep)
	want := []InteractionQuestion{{
		ID: "q1", Question: "Select two fruits", Multi: true, IsOther: true,
		Options: []InteractionOption{{Label: "Apple"}, {Label: "Pear"}, {Label: "Plum"}},
	}}
	if !reflect.DeepEqual(questions, want) {
		t.Errorf("parsed questions = %+v, want %+v", questions, want)
	}
	for _, tc := range []struct {
		name    string
		answers []string
		text    string
		want    map[string]any
	}{
		{"choices", []string{"Apple", "Plum"}, "", map[string]any{"q1": []string{"1", "3"}}},
		{"mixed", []string{"Plum", "Apple", "Kiwi"}, "", map[string]any{"q1": []string{"3", "1"}, "q1_other": "Kiwi"}},
		{"separate text", []string{"Apple"}, "Kiwi", map[string]any{"q1": []string{"1"}, "q1_other": "Kiwi"}},
		{"other", []string{"Kiwi"}, "", map[string]any{"q1_other": "Kiwi"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := InteractionDecision{Decision: DecisionAnswer, Answers: map[string][]string{"q1": tc.answers}, Text: tc.text}
			if got := buildAgyElicitationContent(fields, reply); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("reply = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestAgyElicitationMultiSelectExactLabels(t *testing.T) {
	const request = `{"requestedSchema":{"properties":{
		"q1":{"type":"array","title":"Thread counts","items":{"anyOf":[
			{"const":"1","title":"2"},
			{"const":"2","title":"4"},
			{"const":"3","title":"8"}
		]}},
		"q1_other":{"type":"string"},
		"q2":{"type":"array","title":"Command flags","items":{"anyOf":[
			{"const":"1","title":"-i"},
			{"const":"2","title":"-I"},
			{"const":"3","title":"-n"}
		]}}
	}}}`
	var ep agyElicitationSchema
	if err := json.Unmarshal([]byte(request), &ep); err != nil {
		t.Fatal(err)
	}
	fields, _ := parseAgyElicitationFields(ep)
	// "2" is a visible label. "3" is free text even though it matches a hidden ID.
	reply := InteractionDecision{Decision: DecisionAnswer, Answers: map[string][]string{
		"q1": {"2", "8", "3"},
		"q2": {"-i", "-n"},
	}}
	want := map[string]any{"q1": []string{"1", "3"}, "q1_other": "3", "q2": []string{"1", "3"}}
	if got := buildAgyElicitationContent(fields, reply); !reflect.DeepEqual(got, want) {
		t.Fatalf("reply = %#v, want %#v", got, want)
	}
}

func TestAgyElicitationMultiQuestionAndCancel(t *testing.T) {
	p := newPipeFakeProc()
	defer p.finish()
	a := NewAntigravityAdapter()
	var gotReq InteractionRequest
	decision := InteractionDecision{
		Decision: DecisionAnswer,
		Answers: map[string][]string{
			"q1": {"Blue"},
			"q2": {"Custom answer"},
		},
	}
	active := &acpActiveTurn{
		sessionID: "s1",
		turnCtx:   context.Background(),
		onInteraction: func(_ context.Context, req InteractionRequest) (InteractionDecision, error) {
			gotReq = req
			return decision, nil
		},
	}
	s := &acpSession{proc: p, adapter: &a.acpWorkerAdapter, active: active, sessionID: "s1"}
	dec := json.NewDecoder(p.inR)

	params := json.RawMessage(`{
		"sessionId":"s1",
		"toolCallId":"call_q",
		"mode":"form",
		"message":"The agent has 2 questions.",
		"requestedSchema":{
			"type":"object",
			"properties":{
				"q1":{"type":"string","title":"Preferred color","oneOf":[{"const":"1","title":"Red"},{"const":"2","title":"Blue"}]},
				"q1_other":{"type":"string","title":"Other"},
				"q2":{"type":"string","title":"Mode","oneOf":[{"const":"1","title":"Fast"},{"const":"2","title":"Thorough"}]},
				"q2_other":{"type":"string","title":"Other"}
			}
		}
	}`)
	go s.handleAgyServerRequest(p, json.RawMessage(`"elicit-1"`), "elicitation/create", params)
	var resp struct {
		ID     string `json:"id"`
		Result struct {
			Action  string            `json:"action"`
			Content map[string]string `json:"content"`
		} `json:"result"`
	}
	if err := dec.Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if len(gotReq.Questions) != 2 || gotReq.Questions[0].ID != "q1" || gotReq.Questions[1].ID != "q2" {
		t.Fatalf("unexpected parsed questions: %+v", gotReq.Questions)
	}
	if resp.Result.Action != "accept" || resp.Result.Content["q1"] != "2" || resp.Result.Content["q2_other"] != "Custom answer" {
		t.Fatalf("unexpected elicitation reply: %+v", resp)
	}

	// Verify single-textbox fallback dec.Text populates the first unanswered question (q2) rather than dropping it.
	decision = InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"q1": {"Red"}},
		Text:     "Fallback custom for q2",
	}
	go s.handleAgyServerRequest(p, json.RawMessage(`"elicit-fb"`), "elicitation/create", params)
	var fbResp struct {
		Result struct {
			Action  string            `json:"action"`
			Content map[string]string `json:"content"`
		} `json:"result"`
	}
	if err := dec.Decode(&fbResp); err != nil {
		t.Fatal(err)
	}
	if fbResp.Result.Action != "accept" || fbResp.Result.Content["q1"] != "1" || fbResp.Result.Content["q2_other"] != "Fallback custom for q2" {
		t.Fatalf("unexpected fallback elicitation reply: %+v", fbResp)
	}

	// Verify human DecisionCancelTurn cancels turn and sends session/cancel once.
	decision = InteractionDecision{Decision: DecisionCancelTurn, Actor: "human"}
	go s.handleAgyServerRequest(p, json.RawMessage(`"elicit-2"`), "elicitation/create", params)
	var cancelResp struct {
		Result struct {
			Action string `json:"action"`
		} `json:"result"`
	}
	if err := dec.Decode(&cancelResp); err != nil || cancelResp.Result.Action != "cancel" {
		t.Fatalf("expected cancel elicitation response, got %+v err=%v", cancelResp, err)
	}
	var cancelNotif struct {
		Method string `json:"method"`
	}
	if err := dec.Decode(&cancelNotif); err != nil || cancelNotif.Method != "session/cancel" {
		t.Fatalf("expected session/cancel after elicitation cancel, got %+v err=%v", cancelNotif, err)
	}
	s.mu.Lock()
	wasInterrupted := active.interrupted
	// Simulate next turn active on same session: a late cancel for Turn 1 must NOT send session/cancel again.
	turn2 := &acpActiveTurn{turnID: "t2", sessionID: "s1"}
	s.active = turn2
	s.mu.Unlock()
	if !wasInterrupted {
		t.Fatal("expected active.interrupted=true after human elicitation cancel")
	}
	if err := s.sendTurnCancelOnce(p, active, "s1"); err != nil {
		t.Fatal(err)
	}
	if turn2.cancelSent {
		t.Fatal("stale turn cancel must not mark turn2 cancelled")
	}
}

func TestAgyReadOnlyCommandFiltersRound2(t *testing.T) {
	// P2-5: Quoted paths containing spaces under nodeHome must be caught.
	ws := t.TempDir()
	spacedNodeHome := filepath.Join(t.TempDir(), "Asterhand Data With Spaces")
	cmd := `Get-Content "` + filepath.Join(spacedNodeHome, "node.json") + `"`
	if !commandTouchesHardRedline(cmd, ws, spacedNodeHome) {
		t.Fatalf("expected quoted nodeHome path with spaces to trigger hard redline: %s", cmd)
	}

	scope := agyReadScope{root: ws, nodeHome: spacedNodeHome}
	if err := scope.checkReadOnlyExecArgs("Get-Date; "+cmd, ""); err == nil {
		t.Fatal("compound command lost protected path guard")
	}
	if isClaudeAlignedReadOnlyGitCommand("git diff --output=patch.txt") || isClaudeAlignedReadOnlyGitCommand(`git diff "--output=patch.txt"`) {
		t.Error("expected ask_human git diff --output to require approval")
	}

	for _, ok := range []string{
		"git branch --merged",
		"git branch --no-merged",
		"git branch --contains",
		"git branch --merged main",
		"git tag --contains",
		"git tag --merged HEAD",
		"git grep -l -e --output -- internal",
		"git diff -- --output=literal.txt",
		"go env GOOS GOARCH",
	} {
		if err := scope.checkReadOnlyExecArgs(ok, ""); err != nil {
			t.Errorf("expected read-only query allowed: %q (%v)", ok, err)
		}
	}
}

func TestAgyMultiQuestionValidationAndClaudeIsOther(t *testing.T) {
	// P2-8: Claude AskUserQuestion sets IsOther=true so multi-question UI retains free-text inputs.
	claudeReq := parseClaudeInteractionRequest("AskUserQuestion", json.RawMessage(`{
		"questions":[
			{"id":"q1","question":"Pick color","options":[{"label":"Red"},{"label":"Blue"}]},
			{"id":"q2","question":"Pick mode","options":[{"label":"Fast"},{"label":"Deep"}]}
		]
	}`))
	if len(claudeReq.Questions) != 2 || !claudeReq.Questions[0].IsOther || !claudeReq.Questions[1].IsOther {
		t.Fatalf("expected Claude AskUserQuestion questions to set IsOther=true, got %+v", claudeReq.Questions)
	}

	// P2-7: Single-select elicitation content prefers the last non-empty value if both option and custom were sent.
	var ep agyElicitationSchema
	if err := json.Unmarshal([]byte(`{
		"requestedSchema":{
			"properties":{
				"q1":{"type":"string","title":"Color","oneOf":[{"const":"1","title":"Red"}]},
				"q1_other":{"type":"string","title":"Other"},
				"q2":{"type":"string","title":"Mode","oneOf":[{"const":"1","title":"Fast"}]}
			},
			"required":["q1","q2"]
		}
	}`), &ep); err != nil {
		t.Fatal(err)
	}
	fields, qs := parseAgyElicitationFields(ep)
	if len(qs) != 2 || !qs[0].Required || !qs[1].Required {
		t.Fatalf("expected Required=true preserved from schema, got %+v", qs)
	}
	content := buildAgyElicitationContent(fields, InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"q1": {"Red", "Purple"}, "q2": {"Fast"}},
	})
	if content["q1_other"] != "Purple" || content["q2"] != "1" {
		t.Fatalf("expected custom single-select override Purple and q2=1, got %+v", content)
	}
	// R3 P2-5: Question title alias key & blank slice with text fallback match validator semantics.
	contentAlias := buildAgyElicitationContent(fields, InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"Color": {"Red"}, "q2": {"  "}},
		Text:     "FallbackMode",
	})
	if contentAlias["q1"] != "1" || contentAlias["q2"] != "FallbackMode" {
		t.Fatalf("expected title alias + blank-slice fallback content, got %+v", contentAlias)
	}

	// P2-9: Service.ReplyTurnWithReceipt rejects partial/unknown multi-question answers WITHOUT closing the request.
	svc, ws := setupInteractiveTestService(t, harnesses.HarnessAntigravity, NewAntigravityAdapter())
	turnID := "turn_multi_q"
	now := time.Now().UTC()
	if err := svc.store.SaveTurn(Turn{
		ID: turnID, WorkerID: "w_mq", WorkspaceID: "ws_mq", HarnessID: harnesses.HarnessAntigravity,
		State: TurnWaitingInput, StartedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	pi := &pendingInteraction{
		view: InteractionView{
			RequestID: "req_mq",
			Kind:      InteractionInput,
			TurnID:    turnID,
			WorkerID:  "w_mq",
			Questions: qs,
		},
		decisionCh: make(chan InteractionDecision, 1),
	}
	svc.mu.Lock()
	svc.interactions.pending["req_mq"] = pi
	svc.mu.Unlock()

	// Partial answer (only q1) must return invalid_parameters and keep req_mq pending!
	if _, err := svc.ReplyTurnWithReceipt(ReplyInput{
		TurnID:    turnID,
		RequestID: "req_mq",
		Answers:   map[string][]string{"q1": {"Red"}},
	}); err == nil {
		t.Fatal("expected partial multi-question reply to fail with invalid_parameters")
	}
	if svc.pendingForTurn(turnID) == nil {
		t.Fatal("rejected partial reply must NOT consume/close the pending interaction")
	}

	// Unknown question key must also be rejected while keeping req_mq pending!
	if _, err := svc.ReplyTurnWithReceipt(ReplyInput{
		TurnID:    turnID,
		RequestID: "req_mq",
		Answers:   map[string][]string{"bad_key": {"Red"}},
	}); err == nil {
		t.Fatal("expected unknown question key to fail with invalid_parameters")
	}
	if svc.pendingForTurn(turnID) == nil {
		t.Fatal("rejected unknown-key reply must NOT consume/close the pending interaction")
	}

	// R3 P2-7: DecideInteractionHuman must also reject partial multi-question answers without closing req_mq.
	if _, err := svc.DecideInteractionHuman("req_mq", InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"q1": {"Red"}},
	}); err == nil {
		t.Fatal("expected partial DecideInteractionHuman to fail with invalid_parameters")
	}
	if svc.pendingForTurn(turnID) == nil {
		t.Fatal("rejected partial DecideInteractionHuman must NOT consume the pending interaction")
	}

	// Complete retry must succeed and deliver both answers!
	if _, err := svc.ReplyTurnWithReceipt(ReplyInput{
		TurnID:    turnID,
		RequestID: "req_mq",
		Answers:   map[string][]string{"q1": {"Red"}, "q2": {"Fast"}},
	}); err != nil {
		t.Fatalf("expected complete multi-question retry to succeed, got %v", err)
	}
	dec := <-pi.decisionCh
	if dec.Decision != DecisionAnswer || len(dec.Answers) != 2 {
		t.Fatalf("unexpected delivered decision: %+v", dec)
	}
	_ = ws
}

func TestAgyExplicitOptionalMultiQuestionAllowsPartialAnswer(t *testing.T) {
	var ep agyElicitationSchema
	if err := json.Unmarshal([]byte(`{
		"requestedSchema":{
			"properties":{
				"q1":{"type":"string","title":"Update README?"},
				"q2":{"type":"string","title":"Extra notes?"}
			},
			"required":[]
		}
	}`), &ep); err != nil {
		t.Fatal(err)
	}
	_, qs := parseAgyElicitationFields(ep)
	if len(qs) != 2 || qs[0].Required || qs[1].Required {
		t.Fatalf("expected two optional questions, got %+v", qs)
	}
	// ExplicitRequired=true allows answering only q1 while still rejecting completely empty answers.
	if err := validateInputReplyAnswers(qs, true, "", map[string][]string{"q1": {"yes"}}); err != nil {
		t.Fatalf("expected partial answer allowed for explicit required:[], got %v", err)
	}
	if err := validateInputReplyAnswers(qs, true, "", map[string][]string{}); err == nil {
		t.Fatal("expected completely empty submission to still fail")
	}
	// Legacy multi-question without ExplicitRequired still requires all questions.
	if err := validateInputReplyAnswers(qs, false, "", map[string][]string{"q1": {"yes"}}); err == nil {
		t.Fatal("expected legacy multi-question without ExplicitRequired to still require q2")
	}

	// Verify Service.DecideInteractionHuman honors ExplicitRequired=true end-to-end.
	svc, _ := setupInteractiveTestService(t, harnesses.HarnessAntigravity, NewAntigravityAdapter())
	turnID := "turn_opt_q"
	now := time.Now().UTC()
	if err := svc.store.SaveTurn(Turn{
		ID: turnID, WorkerID: "w_opt", WorkspaceID: "ws_opt", HarnessID: harnesses.HarnessAntigravity,
		State: TurnWaitingInput, StartedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	pi := &pendingInteraction{
		view: InteractionView{
			RequestID:        "req_opt",
			Kind:             InteractionInput,
			TurnID:           turnID,
			WorkerID:         "w_opt",
			ExplicitRequired: true,
			Questions:        qs,
		},
		decisionCh: make(chan InteractionDecision, 1),
	}
	svc.mu.Lock()
	svc.interactions.pending["req_opt"] = pi
	svc.mu.Unlock()
	if _, err := svc.DecideInteractionHuman("req_opt", InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"q1": {"yes"}},
	}); err != nil {
		t.Fatalf("expected human partial answer for explicit optional multi-question to succeed, got %v", err)
	}
	dec := <-pi.decisionCh
	if dec.Answers["q1"][0] != "yes" {
		t.Fatalf("unexpected delivered answer: %+v", dec)
	}
}
