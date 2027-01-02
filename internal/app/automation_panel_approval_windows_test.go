//go:build windows

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	approvalThread  = "approval-thread"
	approvalCommand = "gofmt -w *.go"
	approvalWorkdir = "packages/a"
	approvalPath    = "example.go"
)

func panelApprovalNode(t *testing.T) (*App, string, <-chan workers.InteractionDecision) {
	t.Helper()
	decided := make(chan workers.InteractionDecision, 1)
	adapter := &panelFakeAGY{}
	adapter.startFn = func(_ context.Context, _ workers.ThreadHandle, spec workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
		done := make(chan workers.TurnOutcome, 1)
		go func() {
			d, err := spec.OnInteraction(t.Context(), workers.InteractionRequest{
				Kind: workers.InteractionApproval, ToolName: "shell", Summary: "Format Go sources",
				Command: approvalCommand, Workdir: approvalWorkdir, Paths: []string{approvalPath}, Reason: "Apply formatting",
			})
			if err != nil {
				t.Errorf("AGY approval: %v", err)
			}
			decided <- d
			done <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "agy-approval"}
		}()
		return "agy-approval", done, nil
	}
	a, dir := panelTestNode(t, adapter)
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: harnesses.HarnessAntigravity, AllowWorkspaceWrite: new(true),
	}); err != nil {
		t.Fatal(err)
	}
	return a, dir, decided
}

func checkPanelReviewTool(s *testPanelSession, want bool) {
	s.t.Helper()
	list, err := s.cs.ListTools(s.ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Name != "panel_review" {
			continue
		}
		if !want || !strings.Contains(string(compactResult(tool.Meta)), `"visibility":["app"]`) {
			s.t.Fatal("unexpected panel_review visibility")
		}
		schema, _ := tool.InputSchema.(map[string]any)
		fields, _ := schema["properties"].(map[string]any)
		if len(fields) != 3 || fields["turn_id"] == nil || fields["request_id"] == nil || fields["locale"] == nil || schema["additionalProperties"] != false {
			s.t.Fatal("unexpected panel_review arguments", schema)
		}
		return
	}
	if want {
		s.t.Fatal("missing panel_review")
	}
}

func checkPanelApprovalForm(t *testing.T, p *mcp.ElicitParams) {
	t.Helper()
	if p.Mode != "form" || !strings.Contains(p.Message, approvalCommand) ||
		!strings.Contains(p.Message, approvalWorkdir) || !strings.Contains(p.Message, approvalPath) {
		t.Error("expected a form with the original command, working directory and path")
	}
	schema, _ := p.RequestedSchema.(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	field, _ := props["decision"].(map[string]any)
	choices, _ := field["enum"].([]any)
	if len(props) != 1 || string(compactResult(schema["required"])) != `["decision"]` || field["default"] != nil ||
		len(choices) != 3 || !slices.Contains(choices, any("暂不处理")) ||
		!slices.Contains(choices, any("允许本次")) || !slices.Contains(choices, any("拒绝本次")) {
		t.Error("expected one required choice without a default", schema)
	}
}

func webDenyPanelRequest(t *testing.T, a *App, id string) {
	t.Helper()
	rec := httptest.NewRecorder()
	body := compactResult(map[string]string{"request_id": id, "decision": workers.DecisionDeny})
	a.api(rec, httptest.NewRequest(http.MethodPost, "/api/workers/interactions/decide", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Errorf("Web decision failed: HTTP %d", rec.Code)
	}
}

func TestCodexPanelApproval(t *testing.T) {
	for _, tc := range []struct {
		name, choice, want string
		whileOpen          func(*testing.T, *App, string)
	}{
		{"allow", "允许本次", workers.DecisionAllowOnce, nil},
		{"deny", "拒绝本次", workers.DecisionDeny, nil},
		{"web_first", "允许本次", workers.DecisionDeny, webDenyPanelRequest},
		{"disabled", "允许本次", workers.DecisionDeny, func(t *testing.T, a *App, _ string) {
			if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: "codex", DesktopPanelEnabled: new(false)}); err != nil {
				t.Error(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, dir, decided := panelApprovalNode(t)
			// The callback runs after the form arrives and before the host replies.
			// Use this point to make Web and policy changes win deterministically.
			replies := make(chan func() *mcp.ElicitResult, 1)
			elicit := func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				select {
				case reply := <-replies:
					checkPanelApprovalForm(t, req.Params)
					return reply(), nil
				default:
					t.Error("unexpected approval form")
					return &mcp.ElicitResult{Action: "cancel"}, nil
				}
			}
			s := connectTestPanelWithForm(t, a, true, elicit)
			checkPanelReviewTool(s, true)
			w := s.data(approvalThread, "workers_create", map[string]any{
				"harness_id": "antigravity", "workspace_root": dir,
				"access_mode": "workspace_write", "approval_mode": "ask_human",
			})
			id := s.data(approvalThread, "workers_send", map[string]any{"worker_id": w["worker_id"], "prompt": "Format Go sources"})["turn_id"].(string)
			await(t, "AGY approval", func() bool { return len(a.Workers.ListHumanInteractions()) == 1 })
			requestID := a.Workers.ListHumanInteractions()[0].RequestID
			args := map[string]any{"turn_id": id, "request_id": requestID, "locale": "zh-CN"}
			if tc.name == "allow" {
				checkPanelReviewTool(connectTestPanelWithForm(t, a, false, elicit), false)
				checkPanelApprovalGuards(s, a, args, replies)
			}
			replies <- func() *mcp.ElicitResult {
				if tc.whileOpen != nil {
					tc.whileOpen(t, a, requestID)
				}
				return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": tc.choice}}
			}
			result := s.tool(approvalThread, "panel_review", args)
			if len(replies) != 0 {
				t.Fatal("no form received", result.Error)
			}
			if tc.whileOpen == nil {
				data, _ := result.Data.(map[string]any)
				if result.Error != nil || data["status"] != tc.want {
					t.Fatal("wrong approval result", result.Error, result.Data)
				}
				if s.tool(approvalThread, "panel_review", args).Error == nil {
					t.Fatal("replayed an already handled request")
				}
			} else if result.Error == nil {
				t.Fatal("accepted stale form", result.Data)
			}
			if tc.name == "disabled" {
				webDenyPanelRequest(t, a, requestID)
			}
			await(t, "AGY finished after approval", func() bool { v, _ := a.Workers.GetTurn(id, ""); return v.State == workers.TurnCompleted })
			// The adapter records the decision before it reports completion.
			d := <-decided
			if d.Decision != tc.want || d.Actor != "human" {
				t.Fatalf("AGY received %s from %s, want %s from human", d.Decision, d.Actor, tc.want)
			}
			worker, err := a.Workers.GetWorker(w["worker_id"].(string), "")
			if err != nil || worker.SessionAutoApprove || len(a.Workers.ListAllPendingInteractions()) != 0 {
				t.Fatal("unexpected session approval or remaining requests", err)
			}
		})
	}
}

func checkPanelApprovalGuards(s *testPanelSession, a *App, args map[string]any, replies chan func() *mcp.ElicitResult) {
	t := s.t
	t.Helper()
	plain := connectTestPanel(t, a, true)
	checkPanelReviewTool(plain, false)
	workersReq := map[string]any{"action": "workers"}
	plainHost, _ := plain.data(approvalThread, "panel_read", workersReq)["host"].(map[string]any)
	formHost, _ := s.data(approvalThread, "panel_read", workersReq)["host"].(map[string]any)
	if plainHost["review_available"] == true || formHost["review_available"] != true || formHost["name"] != "Codex" {
		t.Fatalf("review availability does not match host capabilities: plain=%+v form=%+v", plainHost, formHost)
	}
	detail := map[string]any{"action": "detail", "turn_id": args["turn_id"]}
	detailData := s.data(approvalThread, "panel_read", detail)
	if _, leaked := detailData["review_available"]; leaked {
		t.Fatal("detail payload must not carry mutated review_available field")
	}
	items, _ := detailData["interactions"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["can_review"] != true {
		t.Fatalf("expected AGY approval to project can_review=true: %+v", items)
	}
	if s.tool("other-thread", "panel_review", args).Error == nil {
		t.Fatal("another thread accessed the approval")
	}
	forged := map[string]any{"turn_id": args["turn_id"], "request_id": args["request_id"], "locale": "zh-CN", "decision": "allow_once"}
	if s.tool(approvalThread, "panel_review", forged).Error == nil {
		t.Fatal("panel accepted a decision in tool arguments")
	}
	reply := s.tool(approvalThread, "workers_reply", map[string]any{
		"turn_id": args["turn_id"], "request_id": args["request_id"], "text": "allow_once",
	})
	if reply.Error == nil || reply.Error.Code != "forbidden" {
		t.Fatal("expected caller to be forbidden from answering approvals", reply.Error)
	}
	for _, response := range []*mcp.ElicitResult{
		{Action: "decline"}, {Action: "cancel"}, {Action: "accept"},
		{Action: "accept", Content: map[string]any{"decision": "allow_session"}},
		{Action: "accept", Content: map[string]any{"decision": "暂不处理"}},
	} {
		replies <- func() *mcp.ElicitResult { return response }
		got := s.data(approvalThread, "panel_review", args)
		pending := a.Workers.ListHumanInteractions()
		if len(replies) != 0 || got["status"] != "pending" || len(pending) != 1 || pending[0].RequestID != args["request_id"] {
			t.Fatalf("host reply %+v did not preserve the original approval", response)
		}
		dismissed := response.Action == "cancel" || response.Content["decision"] == "暂不处理"
		if got["unavailable"] != !dismissed {
			t.Fatalf("unexpected popup fallback for %+v: %v", response, got)
		}
	}
}

func TestCodexPanelApprovesCodexWorker(t *testing.T) {
	decided := make(chan workers.InteractionDecision, 1)
	adapter := &stubWorkerAdapter{
		startFn: func(_ context.Context, _ workers.ThreadHandle, spec workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
			done := make(chan workers.TurnOutcome, 1)
			go func() {
				d, err := spec.OnInteraction(t.Context(), workers.InteractionRequest{
					Kind:             workers.InteractionApproval,
					ToolName:         "item/permissions/requestApproval",
					Summary:          "Grant permissions",
					Command:          "go test ./...",
					Workdir:          "packages/codex",
					WritePaths:       []string{"packages/codex/out.go"},
					ReadPaths:        []string{"docs/spec.md"},
					NetworkRequested: true,
					NetworkTarget:    "https://api.example.com",
					Reason:           "Run tests and update fixture",
				})
				if err != nil {
					t.Errorf("Codex approval: %v", err)
				}
				decided <- d
				done <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "codex-approval"}
			}()
			return "codex-approval", done, nil
		},
	}
	a, dir := panelTestNode(t, adapter)
	codexExe := filepath.Join(a.Config.Home, "codex.exe")
	if err := os.WriteFile(codexExe, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		ManualPath:          &codexExe,
		CollabWorkerEnabled: new(true),
		AllowWorkspaceWrite: new(true),
	}); err != nil {
		t.Fatal(err)
	}

	var formMsg string
	elicit := func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		formMsg = req.Params.Message
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "允许本次"}}, nil
	}
	s := connectTestPanelWithForm(t, a, true, elicit)
	w := s.data(approvalThread, "workers_create", map[string]any{
		"harness_id": "codex", "workspace_root": dir,
		"access_mode": "workspace_write", "approval_mode": "ask_human",
	})
	turnID := s.data(approvalThread, "workers_send", map[string]any{"worker_id": w["worker_id"], "prompt": "Run tests"})["turn_id"].(string)
	await(t, "Codex approval", func() bool { return len(a.Workers.ListHumanInteractions()) == 1 })
	requestID := a.Workers.ListHumanInteractions()[0].RequestID

	detail := s.data(approvalThread, "panel_read", map[string]any{"action": "detail", "turn_id": turnID})
	items, _ := detail["interactions"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["can_review"] != true {
		t.Fatalf("expected Codex approval under Codex host to project can_review=true: %+v", items)
	}

	res := s.data(approvalThread, "panel_review", map[string]any{"turn_id": turnID, "request_id": requestID, "locale": "zh-CN"})
	if res["status"] != workers.DecisionAllowOnce {
		t.Fatalf("unexpected review status: %+v", res)
	}
	for _, want := range []string{"Codex", "packages/codex", "packages/codex/out.go", "docs/spec.md", "https://api.example.com", "go test ./..."} {
		if !strings.Contains(formMsg, want) {
			t.Fatalf("Codex native approval form missing %q:\n%s", want, formMsg)
		}
	}
	await(t, "Codex finished after approval", func() bool { v, _ := a.Workers.GetTurn(turnID, ""); return v.State == workers.TurnCompleted })
	d := <-decided
	if d.Decision != workers.DecisionAllowOnce || d.Actor != "human" {
		t.Fatalf("Codex received %s from %s, want %s from human", d.Decision, d.Actor, workers.DecisionAllowOnce)
	}
}

func waitPanelTurnReleased(t *testing.T, a *App, label, tid string) {
	t.Helper()
	await(t, label, func() bool {
		trn, err := a.Workers.GetTurn(tid, "")
		return err == nil && trn.State == workers.TurnCompleted &&
			!slices.ContainsFunc(a.Workers.ActiveTurnsSnapshot(), func(at workers.Turn) bool { return at.ID == tid })
	})
}

func TestPanelApprovesClaudeCodeDualHostContrast(t *testing.T) {
	decided := make(chan workers.InteractionDecision, 2)
	adapter := &panelFakeClaude{}
	adapter.startFn = func(_ context.Context, _ workers.ThreadHandle, spec workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
		done := make(chan workers.TurnOutcome, 1)
		go func() {
			d, err := spec.OnInteraction(t.Context(), workers.InteractionRequest{
				Kind: workers.InteractionApproval, ToolName: "Bash", Summary: "Bash: touch outside.txt",
				Command: "touch outside.txt", Paths: []string{`C:\outside\marker.txt`},
				Reason: "Command requires approval — Create marker file",
			})
			if err != nil {
				t.Errorf("Claude approval: %v", err)
			}
			decided <- d
			done <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "cl-approval"}
		}()
		return "cl-approval", done, nil
	}
	a, dir := panelTestNode(t, adapter)
	claudeExe := filepath.Join(a.Config.Home, "claude.exe")
	if err := os.WriteFile(claudeExe, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []harnesses.UpdatePolicyInput{
		{HarnessID: harnesses.HarnessClaudeCode, ManualPath: &claudeExe, CollabWorkerEnabled: new(true), AllowWorkspaceWrite: new(true)},
		{HarnessID: harnesses.HarnessAntigravity, CollabCallerEnabled: new(true), DesktopPanelEnabled: new(true)},
	} {
		if _, err := a.Harnesses.UpdatePolicy(p); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Codex Desktop -> Claude Code: can_review=true, native form displays Claude Code details & approves once.
	var formMsg string
	elicit := func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		formMsg = req.Params.Message
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "允许本次"}}, nil
	}
	codexSess := connectTestPanelWithForm(t, a, true, elicit)
	workerID := codexSess.data(approvalThread, "workers_create", map[string]any{
		"harness_id": "claude-code", "workspace_root": dir, "access_mode": "workspace_write", "approval_mode": "ask_human",
	})["worker_id"].(string)
	turnID := codexSess.data(approvalThread, "workers_send", map[string]any{"worker_id": workerID, "prompt": "Touch file"})["turn_id"].(string)
	await(t, "Claude approval under Codex", func() bool { return len(a.Workers.ListHumanInteractions()) == 1 })
	reqID := a.Workers.ListHumanInteractions()[0].RequestID
	if items, _ := codexSess.data(approvalThread, "panel_read", map[string]any{"action": "detail", "turn_id": turnID})["interactions"].([]any); len(items) != 1 || items[0].(map[string]any)["can_review"] != true {
		t.Fatalf("expected Codex -> Claude approval can_review=true: %+v", items)
	}
	if res := codexSess.data(approvalThread, "panel_review", map[string]any{"turn_id": turnID, "request_id": reqID, "locale": "zh-CN"}); res["status"] != workers.DecisionAllowOnce {
		t.Fatalf("unexpected Codex -> Claude review result: %+v", res)
	}
	for _, want := range []string{"Claude Code", "touch outside.txt", `C:\outside\marker.txt`, "Command requires approval — Create marker file"} {
		if !strings.Contains(formMsg, want) {
			t.Fatalf("Claude native approval form missing %q:\n%s", want, formMsg)
		}
	}
	if strings.Contains(formMsg, "Bash: touch outside.txt") {
		t.Fatalf("Claude native approval form duplicated prefixed command summary:\n%s", formMsg)
	}
	waitPanelTurnReleased(t, a, "Claude completed under Codex", turnID)
	if d := <-decided; d.Decision != workers.DecisionAllowOnce || d.Actor != "human" {
		t.Fatalf("unexpected Claude decision: %+v", d)
	}

	// 2. Antigravity App -> Claude Code: can_review=false and popup observer fires immediately (zero 6s delay).
	popupFired := make(chan string, 2)
	a.Workers.SetInteractionsObserver(func(views []workers.InteractionView) {
		for _, v := range views {
			select {
			case popupFired <- v.RequestID:
			default:
			}
		}
	})
	agTurn, err := a.Workers.Send(t.Context(), workers.SendInput{
		OperationID: "op_ag_cl_app", WorkerID: workerID, CallerID: harnesses.HarnessAntigravity, PanelThread: "th-ag-cl-app", Prompt: "Touch again",
	})
	if err != nil {
		t.Fatal(err)
	}
	await(t, "Claude approval under Antigravity", func() bool { return len(a.Workers.ListHumanInteractions()) == 1 })
	agReq := a.Workers.ListHumanInteractions()[0]
	if a.Workers.CanReviewPanelApproval(agTurn, agReq) {
		t.Fatal("Antigravity -> Claude Code must NOT allow native panel approval")
	}
	select {
	case gotID := <-popupFired:
		if gotID != agReq.RequestID {
			t.Fatalf("popup fired for %s, want %s", gotID, agReq.RequestID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Antigravity -> Claude Code approval must trigger immediate popup (no 6s deferral)")
	}
	webDenyPanelRequest(t, a, agReq.RequestID)
	waitPanelTurnReleased(t, a, "Claude completed under Antigravity", agTurn.ID)
	if d := <-decided; d.Decision != workers.DecisionDeny || d.Actor != "human" {
		t.Fatalf("unexpected Antigravity->Claude Web decision: %+v", d)
	}
}

func TestPanelClaudeAskUserQuestionDualHostReply(t *testing.T) {
	decided := make(chan workers.InteractionDecision, 2)
	adapter := &panelFakeClaude{}
	adapter.startFn = func(_ context.Context, _ workers.ThreadHandle, spec workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
		done := make(chan workers.TurnOutcome, 1)
		go func() {
			d, err := spec.OnInteraction(t.Context(), workers.InteractionRequest{
				Kind: workers.InteractionInput, ToolName: "AskUserQuestion", Summary: "Pick target and note",
				Questions: []workers.InteractionQuestion{
					{ID: "q1", Question: "Pick color", IsOther: true, Options: []workers.InteractionOption{{Label: "Blue"}, {Label: "Green"}}},
					{ID: "q2", Question: "Extra note", IsOther: true},
				},
			})
			if err != nil {
				t.Errorf("Claude AskUserQuestion: %v", err)
			}
			decided <- d
			done <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "cl-ask"}
		}()
		return "cl-ask", done, nil
	}
	a, dir := panelTestNode(t, adapter)
	claudeExe := filepath.Join(a.Config.Home, "claude.exe")
	if err := os.WriteFile(claudeExe, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []harnesses.UpdatePolicyInput{
		{HarnessID: harnesses.HarnessClaudeCode, ManualPath: &claudeExe, CollabWorkerEnabled: new(true)},
		{HarnessID: harnesses.HarnessAntigravity, CollabCallerEnabled: new(true), DesktopPanelEnabled: new(true)},
	} {
		if _, err := a.Harnesses.UpdatePolicy(p); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Codex Desktop -> Claude Code AskUserQuestion via panel_action(reply).
	codexSess := connectTestPanel(t, a, true)
	workerID := codexSess.data("th-ask-cx", "workers_create", map[string]any{"harness_id": "claude-code", "workspace_root": dir, "alias": "cl-ask"})["worker_id"].(string)
	cxTurn := codexSess.data("th-ask-cx", "workers_send", map[string]any{"worker_id": workerID, "prompt": "ask"})["turn_id"].(string)
	await(t, "Codex AskUserQuestion pending", func() bool { return len(a.Workers.ListAllPendingInteractions()) == 1 })
	cxReqID := a.Workers.ListAllPendingInteractions()[0].RequestID
	cxReply := codexSess.data("th-ask-cx", "panel_action", map[string]any{
		"action": "reply", "turn_id": cxTurn, "request_id": cxReqID, "operation_id": operations.NewID(time.Now()),
		"answers": map[string][]string{"q1": {"Blue"}, "q2": {"codex free text"}},
	})
	if cxReply["status"] != "completed" {
		t.Fatalf("Codex AskUserQuestion reply failed: %+v", cxReply)
	}
	waitPanelTurnReleased(t, a, "Codex AskUserQuestion done", cxTurn)
	if d := <-decided; !slices.Equal(d.Answers["q1"], []string{"Blue"}) || !slices.Equal(d.Answers["q2"], []string{"codex free text"}) {
		t.Fatalf("Codex AskUserQuestion answers mismatch: %+v", d)
	}

	// 2. Antigravity App -> Claude Code AskUserQuestion via panel_action(reply).
	agCtx, agCS := connectCallerPanelStdio(t, a.Config.Home, "antigravity")
	agSend, err := agCS.CallTool(agCtx, &mcp.CallToolParams{
		Meta: mcp.Meta{"antigravity.google/conversation_id": "conv-ask-ag"},
		Name: "workers_send", Arguments: map[string]any{"worker_id": workerID, "prompt": "ask ag"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var agSendEnv automation.Response
	if err := json.Unmarshal(compactResult(agSend.StructuredContent), &agSendEnv); err != nil || agSendEnv.Error != nil {
		t.Fatalf("decode ag workers_send: err=%v env=%+v", err, agSendEnv)
	}
	agTurn := agSendEnv.Data.(map[string]any)["turn_id"].(string)
	await(t, "Antigravity AskUserQuestion pending", func() bool { return len(a.Workers.ListAllPendingInteractions()) == 1 })
	agReqID := a.Workers.ListAllPendingInteractions()[0].RequestID
	agReplyRes, err := agCS.CallTool(agCtx, &mcp.CallToolParams{
		Meta: mcp.Meta{"antigravity.google/conversation_id": "conv-ask-ag"},
		Name: "panel_action", Arguments: map[string]any{
			"action": "reply", "turn_id": agTurn, "request_id": agReqID, "operation_id": operations.NewID(time.Now()),
			"answers": map[string][]string{"q1": {"Green"}, "q2": {"ag free text"}},
		},
	})
	if err != nil || agReplyRes.IsError {
		t.Fatalf("Antigravity AskUserQuestion reply failed: err=%v res=%+v", err, agReplyRes)
	}
	waitPanelTurnReleased(t, a, "Antigravity AskUserQuestion done", agTurn)
	if d := <-decided; !slices.Equal(d.Answers["q1"], []string{"Green"}) || !slices.Equal(d.Answers["q2"], []string{"ag free text"}) {
		t.Fatalf("Antigravity AskUserQuestion answers mismatch: %+v", d)
	}
}

func TestDistinctPanelApprovalSummary(t *testing.T) {
	cmd := `node -e "console.log('CC-PANEL-B2')"`
	for _, tc := range []struct{ tool, summary, command, want string }{
		{"Bash", "Bash: " + cmd, cmd, ""},
		{"Bash", "Bash: " + cmd[:18] + "...", cmd, ""},
		{"execute", "pwsh: git status", "git status", ""},
		{"run_command", "run_command: npm test", "npm test", ""},
		{"Bash", "Build release: npm run build", "npm run build", "Build release: npm run build"},
		{"shell", "Format Go sources", "gofmt -w *.go", "Format Go sources"},
		{"Bash", "Bash: ...", "git status", "Bash: ..."},
		{"Write", "Write a.go", "", "Write a.go"},
	} {
		if got := distinctPanelApprovalSummary(tc.tool, tc.summary, tc.command); got != tc.want {
			t.Fatalf("distinctPanelApprovalSummary(%q, %q, %q) = %q, want %q", tc.tool, tc.summary, tc.command, got, tc.want)
		}
	}
}
