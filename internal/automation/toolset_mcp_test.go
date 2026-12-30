package automation_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestWorkerDeniedReadOnlyFallbackHint(t *testing.T) {
	response := automation.Response{Data: map[string]any{
		"turn_id": "turn_denied", "state": "blocked_unsupported_approval",
		"error_code": "read_only_permission_denied", "error_message": "Denied [call_45]",
	}}
	text := automation.FormatMCPText("workers_wait", response)
	for _, token := range []string{"workers_logs(", "turn_denied", "read-only policy", "call_45", "No approval is pending"} {
		if !strings.Contains(text, token) {
			t.Fatalf("missing %q in MCP denial: %s", token, text)
		}
	}
}

func TestToolsetFilteringAndDynamicSync(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := automation.NewRegistry("node", "inst", s)

	collabEnabled := true
	generalEnabled := true
	r.Authorize = func(token string) (automation.Principal, error) {
		if token != "caller-tok" {
			return automation.Principal{}, automation.Fail("forbidden", "bad token")
		}
		ts := map[string]bool{}
		if generalEnabled {
			ts[automation.ToolsetGeneral] = true
		}
		if collabEnabled {
			ts[automation.ToolsetCollab] = true
		}
		return automation.Principal{
			ID:       "harness:antigravity",
			CallerID: "antigravity",
			Roles:    []string{"read", "edit", "execute"},
			Scopes:   map[string][]string{"commands": {"*"}, "workers": {"*"}, "node": {"*"}},
			Toolsets: ts,
		}, nil
	}

	automation.Register(r, automation.Definition{Name: "operations_new_id", Role: "read", Toolset: automation.ToolsetCore}, nil, nil,
		func(ctx context.Context, c automation.Call, _ automation.Empty) (automation.Outcome, error) {
			return automation.Outcome{Data: map[string]string{"operation_id": operations.NewID(time.Now())}}, nil
		})
	automation.Register(r, automation.Definition{Name: "commands_list", Role: "read"}, nil, nil,
		func(ctx context.Context, c automation.Call, _ automation.Empty) (automation.Outcome, error) {
			return automation.Outcome{Data: map[string]any{"items": []any{}}}, nil
		})
	automation.Register(r, automation.Definition{Name: "workers_send", Role: "execute", Toolset: automation.ToolsetCollab, Write: true}, nil, nil,
		func(ctx context.Context, c automation.Call, _ automation.Empty) (automation.Outcome, error) {
			return automation.Outcome{Accepted: true, Data: map[string]any{"turn_id": "turn_1", "state": "running"}, Summary: map[string]any{"turn_id": "turn_1"}}, nil
		})

	// Both enabled -> core + general + collab visible.
	pBoth, _ := r.Authorize("caller-tok")
	if got := len(r.Definitions(pBoth)); got != 3 {
		t.Fatalf("expected 3 definitions, got %d", got)
	}

	// Turn off collab -> general still works, workers_send rejected with toolset_disabled.
	collabEnabled = false
	pGen, _ := r.Authorize("caller-tok")
	if got := len(r.Definitions(pGen)); got != 2 {
		t.Fatalf("expected 2 definitions (core+general), got %d", got)
	}
	resGen := r.Dispatch(context.Background(), "caller-tok", automation.Request{Version: "1", Node: "node", Operation: "commands_list", Arguments: json.RawMessage(`{}`)})
	if resGen.Error != nil {
		t.Fatalf("general op should still work: %+v", resGen.Error)
	}
	resCollab := r.Dispatch(context.Background(), "caller-tok", automation.Request{Version: "1", Node: "node", Operation: "workers_send", ID: operations.NewID(time.Now()), Arguments: json.RawMessage(`{}`)})
	if resCollab.Error == nil || resCollab.Error.Code != "toolset_disabled" {
		t.Fatalf("expected toolset_disabled, got %+v", resCollab.Error)
	}

	// Turn off both -> even core is disabled.
	generalEnabled = false
	pNone, _ := r.Authorize("caller-tok")
	if got := len(r.Definitions(pNone)); got != 0 {
		t.Fatalf("expected 0 definitions when both disabled, got %d", got)
	}
}

func TestMCPWriteAutoGeneratesOptionalOperationIDAndTextFormatting(t *testing.T) {
	r := automation.NewRegistry("node", "inst", nil)
	type sendArgs struct {
		Prompt string `json:"prompt"`
	}
	automation.Register[sendArgs](r, automation.Definition{Name: "workers_send", Role: "execute", Toolset: automation.ToolsetCollab, Write: true}, nil, nil, nil)
	automation.Register[automation.Empty](r, automation.Definition{Name: "node_start", Role: "execute", Toolset: automation.ToolsetGeneral, Write: true}, nil, nil, nil)
	automation.Register[automation.Empty](r, automation.Definition{Name: "workers_wait", Role: "read", Toolset: automation.ToolsetCollab}, nil, nil, nil)
	defs := r.Definitions(automation.Principal{Roles: []string{"read", "edit", "execute"}})

	var seenIDs []string
	failTransport := false
	bigAnswer := strings.Repeat("A", 50<<10)
	caller := fakeMCPCaller{fn: func(ctx context.Context, op, id string, args json.RawMessage) (automation.Response, error) {
		seenIDs = append(seenIDs, id)
		if failTransport {
			return automation.Response{}, automation.Fail("result_unknown", "Lost pipe after write")
		}
		if op == "workers_wait" {
			return automation.Response{
				Version: automation.APIVersion,
				Data: map[string]any{
					"worker_id":    "wkr_1",
					"turn_id":      "turn_big",
					"state":        "completed",
					"truncated":    true,
					"result_bytes": 60000,
					"next_cursor":  "24576",
					"answer":       bigAnswer,
					"next_step":    "Turn completed with truncated preview. Call workers_result(turn_id=\"turn_big\", cursor=\"24576\") to read the rest.",
					"after_vcs":    map[string]any{"changed_files": []string{"a.go"}},
				},
			}, nil
		}
		return automation.Response{
			Version: automation.APIVersion,
			ID:      id,
			Data:    map[string]any{"turn_id": "turn_1", "state": "running"},
			Receipt: &operations.Receipt{State: "completed", Accepted: true},
		}, nil
	}}

	pAll := automation.Principal{
		ID:       "harness:claude-code",
		CallerID: "claude-code",
		Roles:    []string{"read", "edit", "execute"},
		Toolsets: map[string]bool{automation.ToolsetGeneral: true, automation.ToolsetCollab: true},
	}
	host := automation.NewMCPHost(caller, pAll, defs)
	ctx, clientSession, _ := connectTestMCPHost(t, host, "opid-client", 5*time.Second, 0)

	// 1. Write tool schema exposes operation_id without marking it required.
	listed, err := clientSession.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if tool.Name == "workers_send" {
			b, _ := json.Marshal(tool.InputSchema)
			var s map[string]any
			_ = json.Unmarshal(b, &s)
			for _, reqField := range s["required"].([]any) {
				if reqField == "operation_id" {
					t.Fatalf("operation_id must be optional on MCP write tools, schema=%s", string(b))
				}
			}
		}
	}

	// 2. Omitting operation_id auto-generates valid timestamped ID and echoes it back.
	resSend, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "workers_send", Arguments: map[string]any{"prompt": "hello"}})
	if err != nil || resSend.IsError || len(seenIDs) != 1 || operations.CheckName(seenIDs[0], "workers_send") != nil {
		t.Fatalf("expected auto-generated valid operation_id, seen=%v err=%v res=%+v", seenIDs, err, resSend)
	}
	sendText := resSend.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(sendText, seenIDs[0]) {
		t.Fatalf("expected auto-generated operation_id %q in text %q", seenIDs[0], sendText)
	}

	// 3. node_start without operation_id generates start:-prefixed ID.
	resStart, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "node_start", Arguments: map[string]any{}})
	if err != nil || resStart.IsError || len(seenIDs) != 2 || !strings.HasPrefix(seenIDs[1], "start:") {
		t.Fatalf("expected start:-prefixed operation_id for node_start, seen=%v err=%v res=%+v", seenIDs, err, resStart)
	}

	// 4. Transport error still echoes auto-generated operation_id for reconciliation.
	failTransport = true
	resErr, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "workers_send", Arguments: map[string]any{"prompt": "lost"}})
	if err != nil || !resErr.IsError || len(seenIDs) != 3 {
		t.Fatalf("expected IsError with generated ID recorded, seen=%v err=%v res=%+v", seenIDs, err, resErr)
	}
	errText := resErr.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(errText, seenIDs[2]) {
		t.Fatalf("expected generated operation_id %q in disconnect error text %q", seenIDs[2], errText)
	}
	failTransport = false

	// 5. Explicit malformed / empty / null operation_id is rejected cleanly.
	for _, bad := range []any{"", nil, "not_a_timestamp_id"} {
		badRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "workers_send", Arguments: map[string]any{"prompt": "x", "operation_id": bad}})
		if err != nil || !badRes.IsError || !strings.Contains(badRes.Content[0].(*mcp.TextContent).Text, "invalid_operation_id") {
			t.Fatalf("expected invalid_operation_id for %#v, got err=%v res=%+v", bad, err, badRes)
		}
	}

	// 6. Over-budget workers_wait text projection preserves turn_id, next_cursor, and actionable cursor next_step.
	resWait, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "workers_wait", Arguments: map[string]any{}})
	if err != nil || resWait.IsError {
		t.Fatalf("workers_wait over-budget failed: %v %+v", err, resWait)
	}
	waitText := resWait.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(waitText, `"text_truncated":true`) || !strings.Contains(waitText, `"turn_id":"turn_big"`) || !strings.Contains(waitText, `"next_cursor":"24576"`) || !strings.Contains(waitText, `cursor=\"24576\"`) {
		t.Fatalf("over-budget text projection lost essential cursor metadata: %s", waitText)
	}
}

func TestWorkersGetOverBudgetMCPTextPreservesCompactTurnsAndGuidesWait(t *testing.T) {
	r := automation.NewRegistry("node", "inst", nil)
	automation.Register[automation.Empty](r, automation.Definition{Name: "workers_get", Role: "read", Toolset: automation.ToolsetCollab}, nil, nil, nil)
	defs := r.Definitions(automation.Principal{Roles: []string{"read"}, Toolsets: map[string]bool{automation.ToolsetCollab: true}})

	bigSummary := strings.Repeat("<td>expired-partial-html</td>", 350) // expands well past 48 KiB across 6 turns
	rawTurns := make([]map[string]any, 0, 6)
	for i := 6; i >= 1; i-- {
		rawTurns = append(rawTurns, map[string]any{
			"turn_id":          "turn_hist_" + string(rune('0'+i)),
			"state":            "interrupted",
			"error_code":       "max_tokens",
			"answer_available": false,
			"result_bytes":     10264,
			"partial_output":   bigSummary,
		})
	}
	caller := fakeMCPCaller{fn: func(ctx context.Context, op, id string, args json.RawMessage) (automation.Response, error) {
		return automation.Response{
			Version: automation.APIVersion,
			Data: map[string]any{
				"worker": map[string]any{"worker_id": "wrk_hist", "workspace_id": "ws_1", "alias": "hist", "harness_id": "deepseek", "state": "idle"},
				"turns":  rawTurns,
			},
		}, nil
	}}
	pCollab := automation.Principal{ID: "harness:antigravity", CallerID: "antigravity", Roles: []string{"read"}, Toolsets: map[string]bool{automation.ToolsetCollab: true}}
	host := automation.NewMCPHost(caller, pCollab, defs)
	ctx, clientSession, _ := connectTestMCPHost(t, host, "text-client", 5*time.Second, 0)

	res, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "workers_get", Arguments: map[string]any{}})
	if err != nil || res.IsError || len(res.Content) == 0 {
		t.Fatalf("MCP workers_get failed: res=%+v err=%v", res, err)
	}
	txt := res.Content[0].(*mcp.TextContent).Text
	var env struct {
		TextTruncated bool   `json:"text_truncated"`
		NextStep      string `json:"next_step"`
		Data          struct {
			Worker map[string]any   `json:"worker"`
			Turns  []map[string]any `json:"turns"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(txt), &env); err != nil {
		t.Fatalf("unmarshal workers_get MCP text failed: %v\n%s", err, txt)
	}
	if !env.TextTruncated || env.Data.Worker["worker_id"] != "wrk_hist" || len(env.Data.Turns) != 6 {
		t.Fatalf("expected truncated compact worker + 6 turns, got %+v", env)
	}
	if env.Data.Turns[0]["turn_id"] != "turn_hist_6" || env.Data.Turns[0]["state"] != "interrupted" {
		t.Fatalf("expected newest compact turn metadata preserved, got %+v", env.Data.Turns[0])
	}
	if !strings.Contains(env.NextStep, `workers_wait(turn_id="turn_hist_6"`) || strings.Contains(env.NextStep, "workers_result") {
		t.Fatalf("expected next_step to direct to workers_wait without workers_result, got %q", env.NextStep)
	}
}
