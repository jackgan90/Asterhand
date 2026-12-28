package automation

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type stubPanelCaller struct {
	mu    sync.Mutex
	calls []string
	fn    func(ctx context.Context, op, id string, raw json.RawMessage) (Response, error)
}

func (s *stubPanelCaller) Call(ctx context.Context, op, id string, raw json.RawMessage) (Response, error) {
	s.mu.Lock()
	s.calls = append(s.calls, op)
	s.mu.Unlock()
	if s.fn != nil {
		return s.fn(ctx, op, id, raw)
	}
	return Response{Version: APIVersion, Node: "node1", Instance: "inst1", Data: map[string]any{"workers": []any{}, "next_cursor": ""}}, nil
}

func testPanelPrincipal(callerID string, enabled bool) Principal {
	return Principal{
		ID:                  "harness:" + callerID,
		CallerID:            callerID,
		PolicyRevision:      "rev1",
		Roles:               []string{"read", "edit", "execute"},
		Scopes:              map[string][]string{"workers": {"*"}},
		Toolsets:            map[string]bool{ToolsetCollab: true},
		CollabCallerEpoch:   1,
		DesktopPanelEnabled: enabled,
	}
}

func connectInMemoryPanel(t *testing.T, host *MCPHost, ui, forms bool) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	srvDone := make(chan struct {
		ss  *mcp.ServerSession
		err error
	}, 1)
	go func() {
		ss, err := host.Server.Connect(ctx, serverTransport, nil)
		srvDone <- struct {
			ss  *mcp.ServerSession
			err error
		}{ss, err}
	}()

	opts := &mcp.ClientOptions{}
	if ui {
		opts.Capabilities = &mcp.ClientCapabilities{
			Extensions: map[string]any{
				"io.modelcontextprotocol/ui": map[string]any{"mimeTypes": []string{panelContentType}},
			},
		}
	}
	if forms {
		opts.ElicitationHandler = func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return &mcp.ElicitResult{Action: "cancel"}, nil
		}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "codex-test", Version: "1.0"}, opts)
	cs, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	res := <-srvDone
	if res.err != nil {
		_ = cs.Close()
		t.Fatalf("server connect: %v", res.err)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		_ = res.ss.Close()
	})
	return cs
}

func TestPanelFirstConnectWithoutPolling(t *testing.T) {
	stub := &stubPanelCaller{
		fn: func(_ context.Context, op, _ string, raw json.RawMessage) (Response, error) {
			if op != panelOperation {
				return Response{Version: APIVersion, Data: map[string]any{"ok": true}}, nil
			}
			var req PanelRequest
			_ = json.Unmarshal(raw, &req)
			switch req.Action {
			case "open", "workers":
				return Response{Version: APIVersion, Data: map[string]any{"workers": []any{}, "next_cursor": ""}}, nil
			case "detail":
				return Response{Version: APIVersion, Data: map[string]any{"turn": map[string]any{"turn_id": req.TurnID}}}, nil
			default:
				return Response{Version: APIVersion, Data: map[string]any{"status": "completed"}}, nil
			}
		},
	}
	html := func(callerID string) string {
		if callerID == "codex" {
			return "<!doctype html><p>panel</p>"
		}
		return ""
	}

	// 1. UI + forms client sees full toolset immediately on first connect (no daemon poll).
	uiHost := NewMCPHostWithCLIPath(stub, testPanelPrincipal("codex", true), nil, "")
	uiHost.enablePanelNegotiation(html)
	uiClient := connectInMemoryPanel(t, uiHost, true, true)

	listed, err := uiClient.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]*mcp.Tool{}
	for _, tool := range listed.Tools {
		tools[tool.Name] = tool
	}
	for _, name := range []string{"panel_open", "panel_read", "panel_action", "panel_review"} {
		if tools[name] == nil {
			t.Fatalf("missing %s on initial UI+forms connection", name)
		}
	}
	res, err := uiClient.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: codexPanelResourceURI})
	if err != nil || len(res.Contents) != 1 || res.Contents[0].Text != "<!doctype html><p>panel</p>" {
		t.Fatalf("unexpected resource read: %+v err=%v", res, err)
	}

	// Host capabilities are attached cleanly to open/workers, never injected into detail.
	openRes, err := uiClient.CallTool(t.Context(), &mcp.CallToolParams{
		Meta: mcp.Meta{"threadId": "th-1"}, Name: "panel_open", Arguments: map[string]any{},
	})
	if err != nil || openRes.IsError {
		t.Fatalf("panel_open failed: %+v err=%v", openRes, err)
	}
	var openEnv Response
	b, _ := json.Marshal(openRes.StructuredContent)
	_ = json.Unmarshal(b, &openEnv)
	openData := openEnv.Data.(map[string]any)
	hostObj, _ := openData["host"].(map[string]any)
	if hostObj["id"] != "codex" || hostObj["name"] != "Codex" || hostObj["review_available"] != true {
		t.Fatalf("unexpected host info on panel_open: %+v", hostObj)
	}

	detailRes, err := uiClient.CallTool(t.Context(), &mcp.CallToolParams{
		Meta: mcp.Meta{"threadId": "th-1"}, Name: "panel_read", Arguments: map[string]any{"action": "detail", "turn_id": "t1"},
	})
	if err != nil || detailRes.IsError {
		t.Fatalf("panel_read(detail) failed: %+v err=%v", detailRes, err)
	}
	var detailEnv Response
	b, _ = json.Marshal(detailRes.StructuredContent)
	_ = json.Unmarshal(b, &detailEnv)
	if _, leaked := detailEnv.Data.(map[string]any)["review_available"]; leaked {
		t.Fatalf("detail payload must not be mutated with review_available: %+v", detailEnv.Data)
	}

	// 2. Non-UI catalog connection sees ONLY panel_open and cannot read the resource.
	catalogHost := NewMCPHostWithCLIPath(stub, testPanelPrincipal("codex", true), nil, "")
	catalogHost.enablePanelNegotiation(html)
	catalogClient := connectInMemoryPanel(t, catalogHost, false, false)

	catList, err := catalogClient.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	catTools := map[string]bool{}
	for _, tool := range catList.Tools {
		catTools[tool.Name] = true
	}
	if !catTools["panel_open"] || catTools["panel_read"] || catTools["panel_action"] || catTools["panel_review"] {
		t.Fatalf("unexpected non-UI catalog tools: %+v", catTools)
	}
	if _, err := catalogClient.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: codexPanelResourceURI}); err == nil {
		t.Fatal("non-UI catalog client should not read panel resource")
	}

	// 3. Disabling panel dynamically removes all panel tools and resource.
	uiHost.SyncPrincipal(testPanelPrincipal("codex", false))
	afterOff, err := uiClient.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range afterOff.Tools {
		if tool.Name == "panel_open" || tool.Name == "panel_read" || tool.Name == "panel_action" || tool.Name == "panel_review" {
			t.Fatalf("tool %s remained after disabling desktop panel", tool.Name)
		}
	}
	if _, err := uiClient.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: codexPanelResourceURI}); err == nil {
		t.Fatal("panel resource remained readable after disable")
	}
}

func TestPanelDiscoverRejectsStatefulForms(t *testing.T) {
	host := NewMCPHostWithCLIPath(&stubPanelCaller{}, testPanelPrincipal("codex", true), nil, "")
	host.enablePanelNegotiation(func(string) string { return "<!doctype html>" })

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ss, err := host.Server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	conn, err := clientTransport.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	id, err := jsonrpc.MakeID("discover-1")
	if err != nil {
		t.Fatal(err)
	}
	params, _ := json.Marshal(map[string]any{
		"_meta": map[string]any{
			mcp.MetaKeyProtocolVersion: "2026-07-28",
			mcp.MetaKeyClientInfo:      map[string]any{"name": "codex-test", "version": "1.0"},
			mcp.MetaKeyClientCapabilities: map[string]any{
				"extensions":  map[string]any{"io.modelcontextprotocol/ui": map[string]any{}},
				"elicitation": map[string]any{"form": map[string]any{}},
			},
		},
	})
	if err := conn.Write(t.Context(), &jsonrpc.Request{ID: id, Method: "server/discover", Params: params}); err != nil {
		t.Fatal(err)
	}
	msg, err := conn.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	resp, ok := msg.(*jsonrpc.Response)
	if !ok || resp.Error == nil {
		t.Fatalf("expected JSON-RPC error for discover with forms, got %#v", msg)
	}
	var rpcErr *jsonrpc.Error
	if !errors.As(resp.Error, &rpcErr) || rpcErr.Code != jsonrpc.CodeMethodNotFound {
		t.Fatalf("expected CodeMethodNotFound, got %v", resp.Error)
	}
}

func TestPanelSchemasIsolateReadAndActionFields(t *testing.T) {
	readSchema := panelInputSchema("panel_read")
	readProps := readSchema["properties"].(map[string]any)
	for _, forbidden := range []string{"text", "answers", "request_id"} {
		if readProps[forbidden] != nil {
			t.Fatalf("panel_read schema exposed write-only field %s", forbidden)
		}
	}
	actionSchema := panelInputSchema("panel_action")
	actionProps := actionSchema["properties"].(map[string]any)
	for _, forbidden := range []string{"before_turn_id", "after_seq", "visible_requests"} {
		if actionProps[forbidden] != nil {
			t.Fatalf("panel_action schema exposed read-only field %s", forbidden)
		}
	}
	if _, err := decodePanelToolInput("panel_read", json.RawMessage(`{"action":"detail","turn_id":"t1","text":"bad"}`)); err == nil {
		t.Fatal("panel_read accepted write-only text field")
	}
	if _, err := decodePanelToolInput("panel_read", json.RawMessage(`{"action":"send","turn_id":"t1"}`)); err == nil {
		t.Fatal("panel_read accepted write action")
	}
	if _, err := decodePanelToolInput("panel_action", json.RawMessage(`{"action":"cancel","turn_id":"t1"}`)); err == nil {
		t.Fatal("panel_action accepted missing operation_id")
	}
	if _, err := decodePanelToolInput("panel_action", json.RawMessage(`{"action":"detail","turn_id":"t1","operation_id":"op1"}`)); err == nil {
		t.Fatal("panel_action accepted read action")
	}
}

func TestPanelApprovalFormAndChoiceParsing(t *testing.T) {
	for _, locale := range []string{"zh-CN", "en-US"} {
		form := approvalForm(locale, "Run command")
		schema := form.RequestedSchema.(map[string]any)
		props := schema["properties"].(map[string]any)
		field := props["decision"].(map[string]any)
		choices := field["enum"].([]string)
		if len(choices) != 3 {
			t.Fatalf("%s: expected 3 enum choices, got %v", locale, choices)
		}
		dec, dismissed := approvalChoice(locale, &mcp.ElicitResult{
			Action: "accept", Content: map[string]any{"decision": i18n.T(locale, "common.worker_action.allow_once")},
		})
		if dec != "allow_once" || dismissed {
			t.Fatalf("%s allow_once: dec=%q dismissed=%v", locale, dec, dismissed)
		}
		dec, dismissed = approvalChoice(locale, &mcp.ElicitResult{
			Action: "accept", Content: map[string]any{"decision": i18n.T(locale, "common.worker_action.deny")},
		})
		if dec != "deny" || dismissed {
			t.Fatalf("%s deny: dec=%q dismissed=%v", locale, dec, dismissed)
		}
		dec, dismissed = approvalChoice(locale, &mcp.ElicitResult{
			Action: "accept", Content: map[string]any{"decision": i18n.T(locale, "web.desktop_panel.review_later")},
		})
		if dec != "" || !dismissed {
			t.Fatalf("%s review_later: dec=%q dismissed=%v", locale, dec, dismissed)
		}
		dec, dismissed = approvalChoice(locale, &mcp.ElicitResult{Action: "cancel"})
		if dec != "" || !dismissed {
			t.Fatalf("%s cancel: dec=%q dismissed=%v", locale, dec, dismissed)
		}
		dec, dismissed = approvalChoice(locale, &mcp.ElicitResult{Action: "decline"})
		if dec != "" || dismissed {
			t.Fatalf("%s decline: dec=%q dismissed=%v", locale, dec, dismissed)
		}
	}
}

func TestPanelRegistrySlotIsolationAndNoDoubleAccounting(t *testing.T) {
	journal, err := store.Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })

	reg := NewRegistry("node1", "inst1", journal)
	reg.Authorize = func(tok string) (Principal, error) {
		switch tok {
		case "tok-antigravity":
			return testPanelPrincipal("antigravity", true), nil
		case "tok-disabled":
			return testPanelPrincipal("codex", false), nil
		case "tok-local":
			p := testPanelPrincipal("", true)
			p.ID = "local:user"
			return p, nil
		default:
			return testPanelPrincipal("codex", true), nil
		}
	}

	holdRead := make(chan struct{})
	readEntered := make(chan struct{}, 16)
	holdControl := make(chan struct{})
	controlEntered := make(chan struct{}, 8)

	type emptyArg struct {
		Hold bool `json:"hold,omitempty"`
	}
	registerPublic := func(name, role string, write, control bool) {
		Register(reg, Definition{Name: name, Role: role, Toolset: ToolsetCollab, Write: write, Control: control},
			nil, nil, func(_ context.Context, _ Call, in emptyArg) (Outcome, error) {
				if in.Hold && control {
					controlEntered <- struct{}{}
					<-holdControl
				}
				return Outcome{Accepted: true, Data: map[string]any{"op": name}}, nil
			})
	}
	registerPublic("workers_logs", "read", false, false)
	registerPublic("workers_result", "read", false, false)
	registerPublic("workers_send", "execute", true, false)
	registerPublic("operations_get", "read", false, true)
	registerPublic("workers_steer", "execute", true, true)
	registerPublic("workers_reply", "execute", true, true)
	registerPublic("workers_cancel", "execute", true, true)

	RegisterPanel(reg, func(ctx context.Context, call Call, in PanelRequest) (Outcome, error) {
		switch in.Action {
		case "detail":
			if in.TurnID == "block" {
				readEntered <- struct{}{}
				<-holdRead
			}
			return Outcome{Data: map[string]any{"action": "detail"}}, nil
		case "review":
			if in.TurnID == "block" {
				controlEntered <- struct{}{}
				<-holdControl
			}
			return Outcome{Data: map[string]any{"action": "review"}}, nil
		case "logs", "result", "receipt", "send", "steer", "reply", "cancel":
			op := "workers_" + in.Action
			if in.Action == "receipt" {
				op = "operations_get"
			}
			args, _ := json.Marshal(emptyArg{Hold: in.TurnID == "block"})
			res := call.Run(ctx, Request{Version: APIVersion, Node: "node1", Operation: op, ID: in.OperationID, Arguments: args}, nil)
			if res.Error != nil {
				return Outcome{}, res.Error
			}
			return Outcome{Data: res.Data}, nil
		default:
			return Outcome{Data: map[string]any{"action": in.Action}}, nil
		}
	})

	dispatchPanel := func(tok string, req PanelRequest) Response {
		b, _ := json.Marshal(req)
		return reg.Dispatch(t.Context(), tok, Request{Version: APIVersion, Node: "node1", Operation: panelOperation, Arguments: b})
	}

	// Non-codex managed caller with DesktopPanelEnabled=true is permitted by RegisterPanel;
	// disabled or non-managed callers are rejected.
	if resp := dispatchPanel("tok-antigravity", PanelRequest{Action: "detail"}); resp.Error != nil {
		t.Fatalf("expected managed panel-enabled caller to pass RegisterPanel: %+v", resp.Error)
	}
	if resp := dispatchPanel("tok-disabled", PanelRequest{Action: "detail"}); resp.Error == nil || resp.Error.Code != "forbidden" {
		t.Fatalf("expected disabled panel caller to be forbidden: %+v", resp.Error)
	}
	if resp := dispatchPanel("tok-local", PanelRequest{Action: "detail"}); resp.Error == nil || resp.Error.Code != "forbidden" {
		t.Fatalf("expected non-managed caller to be forbidden: %+v", resp.Error)
	}

	// Saturate 7 read slots, then verify delegated logs uses only 1 read slot (slot #8) and succeeds.
	var wg sync.WaitGroup
	startBlocked := func(req PanelRequest, entered <-chan struct{}) {
		t.Helper()
		earlyFail := make(chan Response, 1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp := dispatchPanel("tok-codex", req)
			if resp.Error != nil {
				earlyFail <- resp
			}
		}()
		select {
		case <-entered:
		case resp := <-earlyFail:
			t.Fatalf("blocked %s failed before entering handler: %+v", req.Action, resp.Error)
		}
	}
	for range 7 {
		startBlocked(PanelRequest{Action: "detail", TurnID: "block"}, readEntered)
	}
	if resp := dispatchPanel("tok-codex", PanelRequest{Action: "logs", TurnID: "t1"}); resp.Error != nil {
		t.Fatalf("delegated logs failed at 7/8 read slots (double-accounting bug): %+v", resp.Error)
	}

	// Saturate the 8th read slot: direct reads reject with capacity, while control actions & review succeed.
	startBlocked(PanelRequest{Action: "detail", TurnID: "block"}, readEntered)
	if resp := dispatchPanel("tok-codex", PanelRequest{Action: "detail", TurnID: "t1"}); resp.Error == nil || resp.Error.Code != "capacity" {
		t.Fatalf("expected 9th read to hit capacity, got %+v", resp.Error)
	}
	for _, action := range []string{"receipt", "steer", "reply", "cancel", "review"} {
		req := PanelRequest{Action: action, TurnID: "t1"}
		if action == "steer" || action == "reply" || action == "cancel" {
			req.OperationID = operations.NewID(time.Now())
		}
		if resp := dispatchPanel("tok-codex", req); resp.Error != nil {
			t.Fatalf("control/review action %s was starved by saturated read bucket: %+v", action, resp.Error)
		}
	}
	if resp := dispatchPanel("tok-codex", PanelRequest{Action: "send", TurnID: "t1", OperationID: operations.NewID(time.Now())}); resp.Error != nil {
		t.Fatalf("write action send was starved by saturated read bucket: %+v", resp.Error)
	}

	// Saturate all 4 control slots: 5th cancel and review must reject with capacity.
	for range 4 {
		startBlocked(PanelRequest{Action: "cancel", TurnID: "block", OperationID: operations.NewID(time.Now())}, controlEntered)
	}
	for _, action := range []string{"cancel", "review"} {
		req := PanelRequest{Action: action, TurnID: "t1"}
		if action == "cancel" {
			req.OperationID = operations.NewID(time.Now())
		}
		if resp := dispatchPanel("tok-codex", req); resp.Error == nil || resp.Error.Code != "capacity" {
			t.Fatalf("expected %s to hit control capacity at 4/4, got %+v", action, resp.Error)
		}
	}

	close(holdControl)
	close(holdRead)
	wg.Wait()
}
