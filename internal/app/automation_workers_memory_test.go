package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"runtime"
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

func TestHarnessesCapabilitiesReportMemoryControl(t *testing.T) {
	n, _, tok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app

	listResp := testAutomationCall(a, tok, "harnesses_list", "", harnessesListInput{})
	if listResp.Error != nil {
		t.Fatalf("harnesses_list failed: %+v", listResp.Error)
	}
	lv := listResp.Data.(harnessesListView)
	want := map[string]bool{
		harnesses.HarnessAntigravity: false,
		harnesses.HarnessCodex:       true,
		harnesses.HarnessClaudeCode:  true,
		harnesses.HarnessDeepSeek:    false,
	}
	seen := map[string]bool{}
	for _, h := range lv.Items {
		seen[h.ID] = true
		exp, ok := want[h.ID]
		if !ok {
			continue
		}
		if h.Capabilities.SupportsMemoryControl != exp {
			t.Fatalf("harness %s supports_memory_control=%v, want %v", h.ID, h.Capabilities.SupportsMemoryControl, exp)
		}
		getResp := testAutomationCall(a, tok, "harnesses_get", "", harnessesGetInput{HarnessID: h.ID})
		if getResp.Error != nil || getResp.Data.(harnesses.HarnessView).Capabilities.SupportsMemoryControl != exp {
			t.Fatalf("harnesses_get(%s) mismatch: resp=%+v want=%v", h.ID, getResp, exp)
		}
	}
	if len(seen) < len(want) {
		t.Fatalf("missing harnesses in list: got=%v", seen)
	}
}

func TestWorkersCreateMemoryModeMCPSchemaAndPersistence(t *testing.T) {
	n, ws, tok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	cs, closeMCP := openTestWaitMCPSession(t, a, tok)
	defer closeMCP()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	toolsRes, err := cs.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("MCP ListTools failed: %v", err)
	}
	var createTool *mcp.Tool
	for _, tl := range toolsRes.Tools {
		if tl.Name == "workers_create" {
			createTool = tl
			break
		}
	}
	if createTool == nil {
		t.Fatal("workers_create missing from MCP tools/list")
	}
	schemaBytes, _ := json.Marshal(createTool.InputSchema)
	var schemaMap struct {
		Properties map[string]struct {
			Type string   `json:"type"`
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schemaBytes, &schemaMap); err != nil {
		t.Fatalf("unmarshal workers_create schema: %v", err)
	}
	prop := schemaMap.Properties["memory_mode"]
	if prop.Type != "string" || !slices.Equal(prop.Enum, []string{"default", "disabled"}) {
		t.Fatalf("expected memory_mode string enum [default disabled], got %+v", prop)
	}

	defResp := testAutomationCall(a, tok, "workers_create", operations.NewID(time.Now()), workerCreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "rev-default",
	})
	if defResp.Error != nil || defResp.Data.(workers.Worker).MemoryMode != workers.MemoryModeDefault {
		t.Fatalf("expected omitted memory_mode -> default, got %+v", defResp)
	}

	disOpID := operations.NewID(time.Now())
	_, disMCP := callTestMCPJSON(t, cs, "workers_create", map[string]any{
		"operation_id": disOpID, "harness_id": harnesses.HarnessCodex,
		"workspace_root": ws.RootPath, "alias": "rev-disabled", "memory_mode": "disabled",
	})
	dataMap, _ := disMCP["data"].(map[string]any)
	sumMap, _ := disMCP["receipt_summary"].(map[string]any)
	workerID, _ := dataMap["worker_id"].(string)
	if dataMap["memory_mode"] != "disabled" || sumMap["memory_mode"] != "disabled" || workerID == "" {
		t.Fatalf("unexpected MCP create payload: %+v", disMCP)
	}

	getResp := testAutomationCall(a, tok, "workers_get", "", workerGetInput{WorkerID: workerID, WorkspaceID: ws.ID})
	if getResp.Error != nil || getResp.Data.(workerGetView).Worker.MemoryMode != workers.MemoryModeDisabled {
		t.Fatalf("workers_get lost memory_mode=disabled: %+v", getResp)
	}
	listResp := testAutomationCall(a, tok, "workers_list", "", workerListInput{WorkspaceID: ws.ID})
	if listResp.Error != nil || !slices.ContainsFunc(listResp.Data.(workerListView).Items, func(it workers.Worker) bool {
		return it.ID == workerID && it.MemoryMode == workers.MemoryModeDisabled
	}) {
		t.Fatalf("workers_list missing disabled memory_mode for %s: %+v", workerID, listResp)
	}

	p, _, _ := a.Harnesses.AuthenticateCaller(tok)
	ident := operations.Identity{Actor: p.ID, Node: a.Config.Get().NodeID, ID: disOpID, Name: "workers_create", Target: harnesses.HarnessCodex}
	looked, found, err := a.Workers.OperationLookup("workers_create", ident.NativeID())
	if err != nil || !found {
		t.Fatalf("OperationLookup failed: found=%v err=%v", found, err)
	}
	if lm, _ := looked.(map[string]any); lm["memory_mode"] != workers.MemoryModeDisabled {
		t.Fatalf("OperationLookup summary missing memory_mode=disabled: %+v", lm)
	}
}

func TestWorkersCreateMemoryModeStrictEnumAcrossCLIAndMCP(t *testing.T) {
	n, ws, tok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	cs, closeMCP := openTestWaitMCPSession(t, a, tok)
	defer closeMCP()

	invalidCases := []struct {
		name string
		raw  any
	}{
		{"empty", ""},
		{"spaces", " "},
		{"upper_default", "DEFAULT"},
		{"padded_mixed_disabled", " DiSaBlEd "},
		{"unknown", "off"},
		{"null", nil},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i, tc := range invalidCases {
		args := map[string]any{
			"harness_id":     harnesses.HarnessCodex,
			"workspace_root": ws.RootPath,
			"alias":          fmt.Sprintf("bad-mcp-%d", i),
			"memory_mode":    tc.raw,
		}
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "workers_create", Arguments: args})
		if err != nil {
			t.Fatalf("MCP %s returned transport err: %v", tc.name, err)
		}
		if !res.IsError || len(res.Content) == 0 || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "invalid_parameters") {
			t.Fatalf("MCP %s expected invalid_parameters, got %+v", tc.name, res)
		}
		resp := testAutomationCall(a, tok, "workers_create", operations.NewID(time.Now()), args)
		if resp.Error == nil || resp.Error.Code != "invalid_parameters" {
			t.Fatalf("Dispatch %s expected invalid_parameters, got %+v", tc.name, resp)
		}
	}

	if runtime.GOOS == "windows" {
		runCLI := func(argsJSON string) (string, error) {
			var out, diag bytes.Buffer
			err := automation.RunCLI(ctx, []string{
				"workers_create", "--home", a.Config.Home, "--caller", harnesses.HarnessAntigravity, "--args", argsJSON,
			}, nil, &out, &diag, AutomationDefinitions())
			return out.String(), err
		}
		// Valid explicit default & disabled over CLI pipe.
		for idx, mode := range []string{"default", "disabled"} {
			b, _ := json.Marshal(map[string]any{
				"harness_id": harnesses.HarnessCodex, "workspace_root": ws.RootPath,
				"alias": fmt.Sprintf("cli-ok-%d", idx), "memory_mode": mode,
			})
			outStr, err := runCLI(string(b))
			if err != nil || !strings.Contains(outStr, `"memory_mode":"`+mode+`"`) {
				t.Fatalf("CLI valid %s failed: err=%v out=%s", mode, err, outStr)
			}
		}
		// Same invalid set over CLI pipe must exit with code 2 (invalid_parameters).
		for i, tc := range invalidCases {
			b, _ := json.Marshal(map[string]any{
				"harness_id": harnesses.HarnessCodex, "workspace_root": ws.RootPath,
				"alias": fmt.Sprintf("bad-cli-%d", i), "memory_mode": tc.raw,
			})
			outStr, err := runCLI(string(b))
			if err == nil || !strings.Contains(outStr, "invalid_parameters") {
				t.Fatalf("CLI %s expected invalid_parameters, got err=%v out=%s", tc.name, err, outStr)
			}
		}
	}
}

func TestWorkersCreateAndGetMinimalSummaryPreservesMemoryMode(t *testing.T) {
	n, ws, tok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app

	// Model is not cleared by compactWorkerHeavyFields, so a 45 KiB Model forces
	// fitWorkerViewBudget and buildWorkerGetView into the minimalWorkerSummary branch.
	bigModel := strings.Repeat("M", 45<<10)
	cr := testAutomationCall(a, tok, "workers_create", operations.NewID(time.Now()), workerCreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		Alias:         "min-summary-worker",
		Model:         bigModel,
		MemoryMode:    automation.String(workers.MemoryModeDisabled),
	})
	if cr.Error != nil {
		t.Fatalf("workers_create(45K model) failed: %+v", cr.Error)
	}
	wCreate := cr.Data.(workers.Worker)
	if wCreate.MemoryMode != workers.MemoryModeDisabled || wCreate.Model != "" || !slices.Contains(wCreate.DetailsOmitted, "model") {
		t.Fatalf("expected minimalWorkerSummary on create preserving memory_mode=disabled and omitting model, got %+v", wCreate)
	}

	gResp := testAutomationCall(a, tok, "workers_get", "", workerGetInput{WorkerID: wCreate.ID, WorkspaceID: ws.ID})
	if gResp.Error != nil {
		t.Fatalf("workers_get failed: %+v", gResp.Error)
	}
	gv := gResp.Data.(workerGetView)
	if gv.Worker.MemoryMode != workers.MemoryModeDisabled || gv.Worker.Model != "" || !slices.Contains(gv.Worker.DetailsOmitted, "model") {
		t.Fatalf("expected minimalWorkerSummary on workers_get preserving memory_mode=disabled and omitting model, got %+v", gv.Worker)
	}
}

func TestWorkersCreateMemoryModeRejectsCaseAliasAndOverride(t *testing.T) {
	n, ws, tok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	cs, closeMCP := openTestWaitMCPSession(t, a, tok)
	defer closeMCP()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rootJSON, _ := json.Marshal(ws.RootPath)
	rawCases := []struct {
		name string
		raw  string
	}{
		{"upper_key", fmt.Sprintf(`{"harness_id":"codex","workspace_root":%s,"alias":"alias-upper","MEMORY_MODE":"default"}`, rootJSON)},
		{"mixed_key", fmt.Sprintf(`{"harness_id":"codex","workspace_root":%s,"alias":"alias-mixed","Memory_Mode":"disabled"}`, rootJSON)},
		{"override_case_alias", fmt.Sprintf(`{"harness_id":"codex","workspace_root":%s,"alias":"alias-override","memory_mode":"disabled","MEMORY_MODE":"default"}`, rootJSON)},
	}
	for _, tc := range rawCases {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "workers_create", Arguments: json.RawMessage(tc.raw)})
		if err != nil {
			t.Fatalf("MCP %s transport err: %v", tc.name, err)
		}
		if !res.IsError || len(res.Content) == 0 || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "invalid_parameters") {
			t.Fatalf("MCP %s expected invalid_parameters, got %+v", tc.name, res)
		}
		resp := testAutomationCall(a, tok, "workers_create", operations.NewID(time.Now()), json.RawMessage(tc.raw))
		if resp.Error == nil || resp.Error.Code != "invalid_parameters" {
			t.Fatalf("Dispatch %s expected invalid_parameters, got %+v", tc.name, resp)
		}
		if runtime.GOOS == "windows" {
			var out, diag bytes.Buffer
			err := automation.RunCLI(ctx, []string{
				"workers_create", "--home", a.Config.Home, "--caller", harnesses.HarnessAntigravity, "--args", tc.raw,
			}, nil, &out, &diag, AutomationDefinitions())
			if err == nil || !strings.Contains(out.String(), "invalid_parameters") {
				t.Fatalf("CLI %s expected invalid_parameters, got err=%v out=%s", tc.name, err, out.String())
			}
		}
	}

	listResp := testAutomationCall(a, tok, "workers_list", "", workerListInput{WorkspaceID: ws.ID})
	if listResp.Error != nil {
		t.Fatalf("workers_list failed: %+v", listResp.Error)
	}
	if len(listResp.Data.(workerListView).Items) != 0 {
		t.Fatalf("expected zero workers created for rejected case-alias inputs, got %+v", listResp.Data.(workerListView).Items)
	}
}
