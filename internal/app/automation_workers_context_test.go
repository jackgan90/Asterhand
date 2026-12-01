package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func seedAppCompletedWorker(t *testing.T, a *App, wsRoot, promptText, answerText string) workers.Worker {
	t.Helper()
	w, err := a.Workers.Create(context.Background(), workers.CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: wsRoot,
		AccessMode:    harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatalf("create source worker: %v", err)
	}
	turn, err := a.Workers.Send(context.Background(), workers.SendInput{
		WorkerID: w.ID,
		Prompt:   promptText,
	})
	if err != nil {
		t.Fatalf("send source turn: %v", err)
	}
	res, _, _, err := a.Workers.Wait(context.Background(), turn.ID, w.WorkspaceID, 5*time.Second)
	if err != nil || res.State != workers.TurnCompleted {
		t.Fatalf("wait source turn: state=%s err=%v", res.State, err)
	}
	_ = answerText
	return w
}

func TestWorkersCreateContextSourceStrictDecodeAndBatchGuard(t *testing.T) {
	n, ws, callerTok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	tr := true
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		GeneralToolsEnabled: &tr,
		CollabCallerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	callerTok, err := a.Harnesses.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}

	// Omitted context_source keeps backward compatibility.
	resp := testAutomationCall(a, callerTok, "workers_create", operations.NewIDFor("workers_create", time.Now()), map[string]any{
		"harness_id":     harnesses.HarnessCodex,
		"workspace_root": ws.RootPath,
	})
	if resp.Error != nil {
		t.Fatalf("omitted context_source should succeed: %+v", resp.Error)
	}

	badInputs := []struct {
		name string
		raw  string
	}{
		{"null", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":null}`},
		{"empty_obj", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{}}`},
		{"empty_mode", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":""}}`},
		{"padded_mode", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":" caller_session "}}`},
		{"bad_enum", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":"magic"}}`},
		{"none_with_max_bytes", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":"none","max_bytes":8192}}`},
		{"caller_with_worker_id", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":"caller_session","source_worker_id":"wkr_1"}}`},
		{"worker_with_harness", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":"worker","source_worker_id":"wkr_1","source_harness":"codex"}}`},
		{"worker_missing_id", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":"worker"}}`},
		{"max_bytes_low", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":"worker","source_worker_id":"wkr_1","max_bytes":1024}}`},
		{"max_bytes_high", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":"worker","source_worker_id":"wkr_1","max_bytes":200000}}`},
		{"max_bytes_null", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":"worker","source_worker_id":"wkr_1","max_bytes":null}}`},
		{"unknown_field", `{"harness_id":"codex","workspace_root":` + jsonQuote(ws.RootPath) + `,"context_source":{"mode":"worker","source_worker_id":"wkr_1","extra":true}}`},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			r := a.Automation.Registry.Dispatch(context.Background(), callerTok, automation.Request{
				Version:   automation.APIVersion,
				Node:      a.Config.Get().NodeID,
				ID:        operations.NewIDFor("workers_create", time.Now()),
				Operation: "workers_create",
				Arguments: json.RawMessage(tc.raw),
			})
			if r.Error == nil || r.Error.Code != "invalid_parameters" {
				t.Fatalf("%s: expected invalid_parameters, got %+v", tc.name, r.Error)
			}
		})
	}

	// batches_submit containing workers_create must be rejected in pre-validation with zero workers created.
	before, _ := a.Workers.List("", ws.ID, true, 100)
	batchResp := testAutomationCall(a, callerTok, "batches_submit", operations.NewIDFor("batches_submit", time.Now()), automation.BatchSubmit{
		Items: []automation.BatchItem{{
			Operation: "workers_create",
			Arguments: compactResult(map[string]any{
				"harness_id":     harnesses.HarnessCodex,
				"workspace_root": ws.RootPath,
				"context_source": map[string]any{"mode": "caller_session"},
			}),
		}},
	})
	if batchResp.Error == nil {
		t.Fatalf("expected batches_submit to reject workers_create, got %+v", batchResp)
	}
	after, _ := a.Workers.List("", ws.ID, true, 100)
	if len(after) != len(before) {
		t.Fatalf("expected zero worker created when batches_submit rejected workers_create")
	}
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestWorkersCreateContextSourceAuthAndIsolation(t *testing.T) {
	n, ws, callerTok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	src1 := seedAppCompletedWorker(t, a, ws.RootPath, "Prompt W1", "Answer W1")
	src2 := seedAppCompletedWorker(t, a, ws.RootPath, "Prompt W2", "Answer W2")

	// 1. mode="worker" enforces BOTH Role("read") AND Require("workers", source_worker_id).
	_, tokScoped := grantTestAutomation(t, a, []string{"execute", "read"}, map[string][]string{"workers": {harnesses.HarnessCodex, src1.ID}})
	okResp := testAutomationCall(a, tokScoped, "workers_create", operations.NewIDFor("workers_create", time.Now()), map[string]any{
		"harness_id":     harnesses.HarnessCodex,
		"workspace_root": ws.RootPath,
		"context_source": map[string]any{"mode": "worker", "source_worker_id": src1.ID},
	})
	if okResp.Error != nil {
		t.Fatalf("scoped principal allowed src1 should succeed, got %+v", okResp.Error)
	}
	denyW2 := testAutomationCall(a, tokScoped, "workers_create", operations.NewIDFor("workers_create", time.Now()), map[string]any{
		"harness_id":     harnesses.HarnessCodex,
		"workspace_root": ws.RootPath,
		"context_source": map[string]any{"mode": "worker", "source_worker_id": src2.ID},
	})
	if denyW2.Error == nil || denyW2.Error.Code != "forbidden" {
		t.Fatalf("scoped principal must be forbidden from src2, got %+v", denyW2.Error)
	}

	_, tokNoRead := grantTestAutomation(t, a, []string{"execute"}, map[string][]string{"workers": {"*"}})
	denyNoRead := testAutomationCall(a, tokNoRead, "workers_create", operations.NewIDFor("workers_create", time.Now()), map[string]any{
		"harness_id":     harnesses.HarnessCodex,
		"workspace_root": ws.RootPath,
		"context_source": map[string]any{"mode": "worker", "source_worker_id": src1.ID},
	})
	if denyNoRead.Error == nil || denyNoRead.Error.Code != "forbidden" {
		t.Fatalf("principal without read role must be forbidden from mode=worker, got %+v", denyNoRead.Error)
	}

	// 2. Managed caller (Antigravity) without verified SourceHint -> source_session_unverified,
	// even if process env ANTIGRAVITY_CONVERSATION_ID is non-empty!
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "env-conv-should-be-ignored")
	noHint := a.Automation.Registry.Dispatch(context.Background(), callerTok, automation.Request{
		Version:   automation.APIVersion,
		Node:      a.Config.Get().NodeID,
		ID:        operations.NewIDFor("workers_create", time.Now()),
		Operation: "workers_create",
		Arguments: compactResult(map[string]any{
			"harness_id":     harnesses.HarnessCodex,
			"workspace_root": ws.RootPath,
			"context_source": map[string]any{"mode": "caller_session"},
		}),
	})
	if noHint.Error == nil || noHint.Error.Code != "source_session_unverified" {
		t.Fatalf("Antigravity managed call without SourceHint must return source_session_unverified, got %+v", noHint.Error)
	}

	// 3. Managed caller passing mismatched source_session_id or source_harness -> source_session_mismatch.
	mismatchSID := a.Automation.Registry.Dispatch(context.Background(), callerTok, automation.Request{
		Version:   automation.APIVersion,
		Node:      a.Config.Get().NodeID,
		ID:        operations.NewIDFor("workers_create", time.Now()),
		Operation: "workers_create",
		Arguments: compactResult(map[string]any{
			"harness_id":     harnesses.HarnessCodex,
			"workspace_root": ws.RootPath,
			"context_source": map[string]any{"mode": "caller_session", "source_session_id": "conv-B"},
		}),
		SourceHint: &automation.SourceHint{SessionID: "conv-A", Origin: automation.SourceHintOriginMCPMeta},
	})
	if mismatchSID.Error == nil || mismatchSID.Error.Code != "source_session_mismatch" {
		t.Fatalf("mismatched source_session_id expected source_session_mismatch, got %+v", mismatchSID.Error)
	}

	mismatchHarness := a.Automation.Registry.Dispatch(context.Background(), callerTok, automation.Request{
		Version:   automation.APIVersion,
		Node:      a.Config.Get().NodeID,
		ID:        operations.NewIDFor("workers_create", time.Now()),
		Operation: "workers_create",
		Arguments: compactResult(map[string]any{
			"harness_id":     harnesses.HarnessCodex,
			"workspace_root": ws.RootPath,
			"context_source": map[string]any{"mode": "caller_session", "source_harness": "codex"},
		}),
		SourceHint: &automation.SourceHint{SessionID: "conv-A", Origin: automation.SourceHintOriginMCPMeta},
	})
	if mismatchHarness.Error == nil || mismatchHarness.Error.Code != "forbidden" {
		t.Fatalf("mismatched source_harness expected forbidden, got %+v", mismatchHarness.Error)
	}

	// 4. Local full-access without SourceHint must specify BOTH source_harness and source_session_id.
	_, localTok := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, map[string][]string{"workers": {"*"}})
	localMissing := testAutomationCall(a, localTok, "workers_create", operations.NewIDFor("workers_create", time.Now()), map[string]any{
		"harness_id":     harnesses.HarnessCodex,
		"workspace_root": ws.RootPath,
		"context_source": map[string]any{"mode": "caller_session", "source_harness": "codex"},
	})
	if localMissing.Error == nil || localMissing.Error.Code != "source_session_unverified" {
		t.Fatalf("local full-access missing source_session_id expected source_session_unverified, got %+v", localMissing.Error)
	}
}

func TestWorkersContextCollabEpochAndGeneralNonInterference(t *testing.T) {
	n, ws, _ := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	tr, fl := true, false
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		GeneralToolsEnabled: &tr,
		CollabCallerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	tok1, err := a.Harnesses.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	p1, ok, err := a.Harnesses.AuthenticateCaller(tok1)
	if err != nil || !ok || p1.CollabCallerEpoch == 0 {
		t.Fatalf("expected valid caller with epoch, got p=%+v ok=%v err=%v", p1, ok, err)
	}
	src := seedAppCompletedWorker(t, a, ws.RootPath, "Epoch test prompt", "Epoch test answer")

	// Rotate credential AFTER AuthenticateCaller (simulating registry check() -> Service.Create race):
	// stale p1.CollabCallerEpoch MUST be rejected by Service.Create without creating any worker!
	if _, err := a.Harnesses.IssueCallerCredential(harnesses.HarnessAntigravity); err != nil {
		t.Fatal(err)
	}
	_, createErr := a.Workers.Create(context.Background(), workers.CreateInput{
		ActorID:           p1.ID,
		CallerID:          p1.CallerID,
		CollabCallerEpoch: p1.CollabCallerEpoch,
		HarnessID:         harnesses.HarnessCodex,
		WorkspaceRoot:     ws.RootPath,
		ContextSource:     &workers.ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if createErr == nil || automation.PublicError(createErr).Code != "authorization_revoked" {
		t.Fatalf("stale CollabCallerEpoch after rotation must be rejected, got %v", createErr)
	}

	// Keeping general_tools_enabled=true while turning collab_caller_enabled=false bumps CollabCallerEpoch,
	// yet general operations MUST continue succeeding with the valid token!
	tok2, err := a.Harnesses.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		CollabCallerEnabled: &fl,
	}); err != nil {
		t.Fatal(err)
	}
	genResp := testAutomationCall(a, tok2, "capabilities", "", map[string]any{})
	if genResp.Error != nil {
		t.Fatalf("general operation must succeed when general=true & collab=false, got %+v", genResp.Error)
	}
	collabResp := testAutomationCall(a, tok2, "workers_list", "", map[string]any{})
	if collabResp.Error == nil || collabResp.Error.Code != "toolset_disabled" {
		t.Fatalf("collab operation must be disabled when collab=false, got %+v", collabResp.Error)
	}
}

func TestWorkersContextReplayReceiptsBudgetsAndMCPText(t *testing.T) {
	n, ws, callerTok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	src := seedAppCompletedWorker(t, a, ws.RootPath, "Background plan", "Agreed on approach A")

	opID := operations.NewIDFor("workers_create", time.Now())
	args := map[string]any{
		"harness_id":     harnesses.HarnessCodex,
		"workspace_root": ws.RootPath,
		"role_hint":      strings.Repeat("R", 50<<10), // oversized role_hint tests 44 KiB view budget + compact context_snapshot
		"context_source": map[string]any{"mode": "worker", "source_worker_id": src.ID, "max_bytes": 8192},
	}
	resp := testAutomationCall(a, callerTok, "workers_create", opID, args)
	if resp.Error != nil || resp.Receipt == nil {
		t.Fatalf("workers_create with worker context failed: %+v", resp.Error)
	}
	// Verify 8 KiB receipt budget and immutable context_snapshot summary.
	if len(resp.Receipt.Result) > 8<<10 {
		t.Fatalf("receipt exceeded 8 KiB: %d", len(resp.Receipt.Result))
	}
	var receiptSum map[string]any
	if err := json.Unmarshal(resp.Receipt.Result, &receiptSum); err != nil {
		t.Fatal(err)
	}
	ctxMap, ok := receiptSum["context_snapshot"].(map[string]any)
	if !ok {
		t.Fatalf("expected immutable context_snapshot summary in receipt, got %+v", receiptSum)
	}
	if ctxMap["source_mode"] != contexts.ModeWorker || ctxMap["source_harness"] != harnesses.HarnessCodex {
		t.Fatalf("unexpected CreateContextSummary source fields: %+v", ctxMap)
	}
	if fb, _ := ctxMap["frozen_bytes"].(float64); fb <= 0 {
		t.Fatalf("expected CreateContextSummary.frozen_bytes > 0, got %+v", ctxMap)
	}
	for _, forbiddenField := range []string{"byte_len", "status", "source_ref", "warnings"} {
		if _, exists := ctxMap[forbiddenField]; exists {
			t.Fatalf("immutable CreateContextSummary must not contain %q: %+v", forbiddenField, ctxMap)
		}
	}
	// Verify compactContextSnapshotView preserves bounded Hint on delivery_uncertain.
	compacted := compactContextSnapshotView(&workers.ContextSnapshotView{
		SnapshotID: "snap_hint",
		Status:     workers.SnapshotDeliveryUncertain,
		BodyPurged: true,
		Hint:       "unconfirmed continue hint",
	})
	if compacted == nil || compacted.Hint != "unconfirmed continue hint" {
		t.Fatalf("compactContextSnapshotView must preserve Hint, got %+v", compacted)
	}
	// Verify 44 KiB worker view budget preserves context_snapshot even when role_hint is omitted.
	dataBytes, _ := json.Marshal(resp.Data)
	if len(dataBytes) > workerViewMaxPayloadJSONBytes {
		t.Fatalf("workers_create view exceeded 44 KiB: %d", len(dataBytes))
	}
	var createdW workers.Worker
	_ = json.Unmarshal(dataBytes, &createdW)
	if createdW.ContextSnapshot == nil || createdW.ContextSnapshot.Status != workers.SnapshotPending {
		t.Fatalf("expected pending context_snapshot preserved in bounded worker view, got %+v", createdW.ContextSnapshot)
	}

	// Idempotent replay after closing source worker returns original immutable receipt;
	// changing business parameters with same opID returns operation_conflict.
	_, _ = a.Workers.CloseWorker(context.Background(), src.ID, ws.ID)
	replay := testAutomationCall(a, callerTok, "workers_create", opID, args)
	if replay.Error != nil || replay.Receipt == nil || string(replay.Receipt.Result) != string(resp.Receipt.Result) {
		t.Fatalf("idempotent replay mismatch: err=%+v", replay.Error)
	}
	conflictArgs := map[string]any{
		"harness_id":     harnesses.HarnessCodex,
		"workspace_root": ws.RootPath,
		"context_source": map[string]any{"mode": "worker", "source_worker_id": src.ID, "max_bytes": 16384},
	}
	conflict := testAutomationCall(a, callerTok, "workers_create", opID, conflictArgs)
	if conflict.Error == nil || conflict.Error.Code != "operation_conflict" {
		t.Fatalf("same opID with different max_bytes must return operation_conflict, got %+v", conflict.Error)
	}

	// Verify MCP text projection stays within 48 KiB and includes context_snapshot + next_step.
	pMCP, ok, err := a.Harnesses.AuthenticateCaller(callerTok)
	if err != nil || !ok {
		t.Fatalf("auth MCP caller: ok=%v err=%v", ok, err)
	}
	host := automation.NewMCPHost(&registryDirectCaller{app: a, token: callerTok}, pMCP, a.Automation.Registry.Definitions(pMCP))
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	srvSession, err := host.Server.Connect(context.Background(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srvSession.Close()
	cli := mcp.NewClient(&mcp.Implementation{Name: "test-mcp", Version: "1.0.0"}, nil)
	cliSession, err := cli.Connect(context.Background(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cliSession.Close()

	mcpRes, err := cliSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "workers_get",
		Arguments: map[string]any{
			"worker_id": createdW.ID,
		},
	})
	if err != nil || mcpRes.IsError {
		t.Fatalf("MCP workers_get failed: err=%v res=%+v", err, mcpRes)
	}
	if len(mcpRes.Content) == 0 {
		t.Fatal("expected MCP text content")
	}
	tc, ok := mcpRes.Content[0].(*mcp.TextContent)
	if !ok || len(tc.Text) > 48<<10 || !strings.Contains(tc.Text, "context_snapshot") {
		t.Fatalf("expected bounded MCP text containing context_snapshot, got len=%d text=%q", len(tc.Text), tc.Text)
	}
}

func TestMinimalTurnSummaryPreservesContextNotice(t *testing.T) {
	notice := "Previous context snapshot delivery was unconfirmed and has been discarded; this turn continues in a fresh session without the shared context."
	minT := minimalTurnSummary(workers.Turn{
		ID:            "turn_min_notice",
		WorkerID:      "wkr_min_notice",
		WorkspaceID:   "ws_1",
		HarnessID:     harnesses.HarnessCodex,
		State:         workers.TurnPrepared,
		ContextNotice: notice,
	})
	if minT.ContextNotice != notice {
		t.Fatalf("minimalTurnSummary dropped ContextNotice: got %q want %q", minT.ContextNotice, notice)
	}
}
