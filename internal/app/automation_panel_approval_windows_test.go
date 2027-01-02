//go:build windows

package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/harnesses"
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
