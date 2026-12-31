package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHarnessesCapabilitiesAndModelsErrorPriority(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	a.Harnesses.AntigravityConfigPath = filepath.Join(a.Config.Home, "ag_mcp.json")
	a.Harnesses.ClaudeConfigPath = filepath.Join(a.Config.Home, "claude.json")
	a.Harnesses.DisableVersionProbe = true
	a.Harnesses.CmdRunner = func(ctx context.Context, exe string, args ...string) (string, string, error) {
		return "", "No MCP server named 'asterhand' found.", os.ErrNotExist
	}
	tr := true
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		GeneralToolsEnabled: &tr,
		CollabCallerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	tok, err := a.Harnesses.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}

	listResp := testAutomationCall(a, tok, "harnesses_list", "", harnessesListInput{})
	if listResp.Error != nil {
		t.Fatalf("harnesses_list failed: %+v", listResp.Error)
	}
	lv := listResp.Data.(harnessesListView)
	want := map[string]bool{
		harnesses.HarnessAntigravity: true,
		harnesses.HarnessCodex:       true,
		harnesses.HarnessClaudeCode:  true,
		harnesses.HarnessDeepSeek:    false,
	}
	for _, h := range lv.Items {
		if exp, ok := want[h.ID]; ok && h.Capabilities.SupportsModelCatalog != exp {
			t.Fatalf("harness %s supports_model_catalog=%v, want %v", h.ID, h.Capabilities.SupportsModelCatalog, exp)
		}
	}

	// 1. empty -> invalid_parameters
	rEmpty := testAutomationCall(a, tok, "harnesses_models", "", harnessesModelsInput{})
	if rEmpty.Error == nil || rEmpty.Error.Code != "invalid_parameters" {
		t.Fatalf("expected invalid_parameters for empty harness_id, got %+v", rEmpty.Error)
	}
	// 2. unknown -> not_found
	rUnknown := testAutomationCall(a, tok, "harnesses_models", "", harnessesModelsInput{HarnessID: "does-not-exist"})
	if rUnknown.Error == nil || rUnknown.Error.Code != "not_found" {
		t.Fatalf("expected not_found for unknown harness_id, got %+v", rUnknown.Error)
	}
	// 3. Antigravity supports worker execution and requires explicit opt-in.
	rAg := testAutomationCall(a, tok, "harnesses_models", "", harnessesModelsInput{HarnessID: harnesses.HarnessAntigravity})
	if rAg.Error == nil || rAg.Error.Code != "forbidden" {
		t.Fatalf("expected forbidden for antigravity, got %+v", rAg.Error)
	}
	// 4. deepseek-harness -> unsupported_model_catalog (even if worker enabled/disabled, static check comes first!)
	rDsh := testAutomationCall(a, tok, "harnesses_models", "", harnessesModelsInput{HarnessID: harnesses.HarnessDeepSeek})
	if rDsh.Error == nil || rDsh.Error.Code != "unsupported_model_catalog" {
		t.Fatalf("expected unsupported_model_catalog for deepseek-harness, got %+v", rDsh.Error)
	}
	// 5. codex disabled -> forbidden (setupM1WorkerNode leaves codex enabled, so disable first)
	fl := false
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &fl}); err != nil {
		t.Fatal(err)
	}
	rForbidden := testAutomationCall(a, tok, "harnesses_models", "", harnessesModelsInput{HarnessID: harnesses.HarnessCodex})
	if rForbidden.Error == nil || rForbidden.Error.Code != "forbidden" {
		t.Fatalf("expected forbidden when codex disabled, got %+v", rForbidden.Error)
	}
}

func TestHarnessesModelsCLIMCPParityOverBudgetAndHotSync(t *testing.T) {
	home := t.TempDir()
	hs, err := harnesses.Open(home, `C:\Asterhand\asterhand.exe`)
	if err != nil {
		t.Fatal(err)
	}
	hs.AntigravityConfigPath = filepath.Join(home, "ag_mcp.json")
	hs.ClaudeConfigPath = filepath.Join(home, "claude.json")
	hs.DisableVersionProbe = true
	hs.CmdRunner = func(ctx context.Context, exe string, args ...string) (string, string, error) {
		return "", "not found", os.ErrNotExist
	}

	// Build a lightweight real-process mock? Even simpler: use CodexAdapter via Service with stubbed ModelCatalogAdapter or real small helper.
	// Here verify CLI/MCP parity & hot-sync using automation Registry + App Workers via a fake ModelCatalogAdapter!
	fakeCodexExe := filepath.Join(home, "codex.exe")
	_ = os.WriteFile(fakeCodexExe, []byte("codex"), 0600)
	tr := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		CollabWorkerEnabled: &tr,
		ManualPath:          &fakeCodexExe,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Direct CLI-equivalent Dispatch vs MCP structuredContent & text projection on a large (>48 KiB) catalog!
	manyModels := make([]workers.HarnessModelInfo, 0, 80)
	longDesc := strings.Repeat("d", 700)
	for i := 0; i < 80; i++ {
		m := workers.HarnessModelInfo{
			ID:                        fmt.Sprintf("gpt-model-%02d", i),
			DisplayName:               longDesc,
			ReasoningEffortsKnown:     true,
			SupportedReasoningEfforts: []string{"low", "high"},
		}
		if i == 0 {
			m.IsDefault = true
			m.DefaultReasoningEffort = "high"
		}
		if i == 1 {
			m.Hidden = true
		}
		manyModels = append(manyModels, m)
	}
	stubCatalog := &stubCatalogAdapter{
		harnessID: harnesses.HarnessCodex,
		cat: workers.HarnessModelCatalog{
			HarnessID:              harnesses.HarnessCodex,
			Version:                "0.171.0",
			Status:                 "ready",
			Source:                 "live_probe",
			DefaultModel:           "gpt-model-00",
			DefaultModelSource:     "catalog_default",
			DefaultReasoningEffort: "high",
			TotalModels:            80,
			Models:                 manyModels,
			NextStep:               "Use listed model ids.",
		},
	}
	wsSvc, err := workers.NewService(home, hs, stubCatalog)
	if err != nil {
		t.Fatal(err)
	}
	defer wsSvc.Close(context.Background())

	principal := automation.Principal{
		ID:       "harness:antigravity",
		CallerID: "antigravity",
		Roles:    []string{"read", "edit", "execute"},
		Scopes:   map[string][]string{"workers": {"*"}},
		Toolsets: map[string]bool{automation.ToolsetCollab: true},
	}

	reg := automation.NewRegistry("node-1", "v2", nil)
	reg.Authorize = func(string) (automation.Principal, error) { return principal, nil }
	app := &App{Harnesses: hs, Workers: wsSvc}
	app.registerAutomationHarnesses(reg)

	// 1. Direct CLI-equivalent Dispatch vs MCP structuredContent & text projection
	cliResp := reg.Dispatch(context.Background(), "tok", automation.Request{
		Version:   automation.APIVersion,
		Node:      "node-1",
		Operation: "harnesses_models",
		Arguments: json.RawMessage(`{"harness_id":"codex","include_hidden":true}`),
	})
	if cliResp.Error != nil {
		t.Fatalf("CLI dispatch failed: %+v", cliResp.Error)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Hot-sync test: start MCPHost with old definition list (without harnesses_models), then upgrade daemon definitions.
	oldDefs := []automation.Definition{{Name: "harnesses_list", Description: "List", Role: "read", Toolset: automation.ToolsetCollab, Schema: map[string]any{"type": "object", "properties": map[string]any{}}}}
	caller := &testUpgradableCatalogCaller{instanceID: "v1", defs: oldDefs, reg: reg}
	host := automation.NewMCPHost(caller, principal, oldDefs)
	t1, t2 := mcp.NewInMemoryTransports()
	ss, err := host.Server.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0"}, nil)
	cs, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	caller.instanceID = "v2"
	caller.defs = reg.Definitions(principal)
	host.SyncFromDaemon(ctx, principal.CallerID)

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, tl := range tools.Tools {
		if tl.Name == "harnesses_models" {
			found = true
			// Input schema for harness_id must NOT enforce enum so unknown IDs return not_found.
			b, _ := json.Marshal(tl.InputSchema)
			if strings.Contains(string(b), `"enum"`) {
				t.Fatalf("harnesses_models harness_id schema must not restrict enum, got %s", string(b))
			}
		}
	}
	if !found {
		t.Fatal("expected harnesses_models hot-synced into existing MCP session")
	}

	mcpRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "harnesses_models",
		Arguments: map[string]any{"harness_id": "codex", "include_hidden": true},
	})
	if err != nil {
		t.Fatalf("MCP CallTool failed: %v", err)
	}
	cliJSON, _ := json.Marshal(cliResp.Data)
	mcpJSON, _ := json.Marshal(mcpRes.StructuredContent)
	// Compare full normalized catalogs across CLI and MCP StructuredContent (normalized transient cache/timestamp fields).
	var c1 workers.HarnessModelCatalog
	var mcpEnv struct {
		Data workers.HarnessModelCatalog `json:"data"`
	}
	_ = json.Unmarshal(cliJSON, &c1)
	_ = json.Unmarshal(mcpJSON, &mcpEnv)
	c2 := mcpEnv.Data
	if !c2.Cached || c2.Source != "cache" {
		t.Fatalf("expected 2nd MCP call to hit cache, got cached=%v source=%q", c2.Cached, c2.Source)
	}
	c1Norm, c2Norm := c1, c2
	c1Norm.Cached, c1Norm.Source, c1Norm.AgeSeconds = false, "", 0
	c2Norm.Cached, c2Norm.Source, c2Norm.AgeSeconds = false, "", 0
	if !reflect.DeepEqual(c1Norm, c2Norm) {
		t.Fatalf("full CLI/MCP catalog parity mismatch:\ncli=%+v\nmcp=%+v", c1Norm, c2Norm)
	}
	if !c1.Truncated {
		t.Fatalf("expected >44 KiB fixture to be trimmed by fitModelCatalogBudget")
	}
	textOut := mcpRes.Content[0].(*mcp.TextContent).Text
	if len(textOut) > 48<<10 || !json.Valid([]byte(textOut)) {
		t.Fatalf("expected valid MCP text output <= 48 KiB, got len=%d valid=%v", len(textOut), json.Valid([]byte(textOut)))
	}
	if !strings.Contains(textOut, `"truncated":true`) || !strings.Contains(textOut, "gpt-model-00") {
		t.Fatalf("expected MCP text output to preserve truncation flag and default model, got %s", textOut)
	}

	// Second fixture with fewer models so hidden item survives 44 KiB budget -> verify hidden preservation across CLI & MCP text.
	stubCatalog.cat.Models = stubCatalog.cat.Models[:4]
	stubCatalog.cat.TotalModels = 4
	smallCLI := reg.Dispatch(context.Background(), "tok", automation.Request{
		Version:   automation.APIVersion,
		Node:      "node-1",
		Operation: "harnesses_models",
		Arguments: json.RawMessage(`{"harness_id":"codex","include_hidden":true,"refresh":true}`),
	})
	if smallCLI.Error != nil {
		t.Fatalf("small refresh failed: %+v", smallCLI.Error)
	}
	smallMCP, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "harnesses_models",
		Arguments: map[string]any{"harness_id": "codex", "include_hidden": true},
	})
	if err != nil {
		t.Fatalf("small MCP CallTool failed: %v", err)
	}
	smallText := smallMCP.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(smallText, `"hidden":true`) || !strings.Contains(smallText, "gpt-model-01") {
		t.Fatalf("expected MCP text output to preserve hidden model visibility, got %s", smallText)
	}

	// Verify CLI exit code 1 on probe_failed.
	stubCatalog.err = fmt.Errorf("boom")
	failResp := reg.Dispatch(context.Background(), "tok", automation.Request{
		Version:   automation.APIVersion,
		Node:      "node-1",
		Operation: "harnesses_models",
		Arguments: json.RawMessage(`{"harness_id":"codex","refresh":true}`),
	})
	if failResp.Error == nil || failResp.Error.Code != "probe_failed" {
		t.Fatalf("expected probe_failed, got %+v", failResp.Error)
	}
	if code := automation.ErrorExit(failResp.Error.Code); code != 1 {
		t.Fatalf("expected CLI exit code 1 for probe_failed, got %d", code)
	}
}

func TestHarnessesModelsRealCLIAndMCPEndToEnd(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	a.Harnesses.AntigravityConfigPath = filepath.Join(a.Config.Home, "ag_mcp.json")
	a.Harnesses.ClaudeConfigPath = filepath.Join(a.Config.Home, "claude.json")
	a.Harnesses.DisableVersionProbe = true
	a.Harnesses.CmdRunner = func(ctx context.Context, exe string, args ...string) (string, string, error) {
		return "", "not found", os.ErrNotExist
	}

	fakeCodex := filepath.Join(a.Config.Home, "codex.exe")
	_ = os.WriteFile(fakeCodex, []byte("codex"), 0600)
	tr := true
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		CollabWorkerEnabled: &tr,
		ManualPath:          &fakeCodex,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		CollabCallerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}

	stubCatalog := &stubCatalogAdapter{
		harnessID: harnesses.HarnessCodex,
		cat: workers.HarnessModelCatalog{
			HarnessID:          harnesses.HarnessCodex,
			Version:            "0.171.0",
			Status:             "ready",
			Source:             "live_probe",
			DefaultModel:       "gpt-real-cli-00",
			DefaultModelSource: "catalog_default",
			TotalModels:        2,
			Models: []workers.HarnessModelInfo{
				{ID: "gpt-real-cli-00", IsDefault: true, ReasoningEffortsKnown: true, DefaultReasoningEffort: "high", SupportedReasoningEfforts: []string{"low", "high"},
					SupportedServiceTiers: []string{"standard", "fast"}, DefaultServiceTier: "fast"},
				{ID: "gpt-real-cli-hid", Hidden: true, ReasoningEffortsKnown: true, SupportedReasoningEfforts: []string{"low"}},
			},
			NextStep: "Use listed model ids.",
		},
	}
	_ = a.Workers.Close(context.Background())
	svc, err := workers.NewService(a.Config.Home, a.Harnesses, stubCatalog)
	if err != nil {
		t.Fatal(err)
	}
	a.Workers = svc

	// Real automation.RunCLI invocation via live node transport (--home + --caller + --args).
	var stdout, stderr bytes.Buffer
	err = automation.RunCLI(context.Background(), []string{
		"harnesses_models",
		"--home", a.Config.Home,
		"--caller", harnesses.HarnessAntigravity,
		"--args", `{"harness_id":"codex","include_hidden":true}`,
	}, nil, &stdout, &stderr, AutomationDefinitions())
	if err != nil {
		t.Fatalf("real RunCLI harnesses_models failed: %v out=%s err=%s", err, stdout.String(), stderr.String())
	}
	var cliEnv struct {
		Data workers.HarnessModelCatalog `json:"data"`
	}
	if uErr := json.Unmarshal(stdout.Bytes(), &cliEnv); uErr != nil {
		t.Fatalf("decode CLI stdout JSON: %v raw=%s", uErr, stdout.String())
	}
	if cliEnv.Data.DefaultModel != "gpt-real-cli-00" || len(cliEnv.Data.Models) != 2 {
		t.Fatalf("unexpected CLI catalog: %+v", cliEnv.Data)
	}
	if !reflect.DeepEqual(cliEnv.Data.Models[0].SupportedServiceTiers, []string{"standard", "fast"}) ||
		cliEnv.Data.Models[0].DefaultServiceTier != "fast" {
		t.Fatalf("missing CLI service tiers: %+v", cliEnv.Data.Models[0])
	}

	// Real RunCLI vs MCPHost full-catalog deep equality on an over-budget (>44 KiB) fixture!
	bigModels := make([]workers.HarnessModelInfo, 0, 80)
	longD := strings.Repeat("d", 700)
	for i := 0; i < 80; i++ {
		item := workers.HarnessModelInfo{
			ID:                        fmt.Sprintf("e2e-model-%02d", i),
			DisplayName:               longD,
			ReasoningEffortsKnown:     true,
			SupportedReasoningEfforts: []string{"low", "high"},
			SupportedServiceTiers:     []string{"standard", "fast"},
		}
		if i == 0 {
			item.IsDefault = true
			item.DefaultReasoningEffort = "high"
		}
		bigModels = append(bigModels, item)
	}
	stubCatalog.cat = workers.HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Version:                "0.171.0",
		Status:                 "ready",
		Source:                 "live_probe",
		DefaultModel:           "e2e-model-00",
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		TotalModels:            80,
		Models:                 bigModels,
		NextStep:               "Use listed model ids.",
	}
	stdout.Reset()
	stderr.Reset()
	err = automation.RunCLI(context.Background(), []string{
		"harnesses_models",
		"--home", a.Config.Home,
		"--caller", harnesses.HarnessAntigravity,
		"--args", `{"harness_id":"codex","refresh":true}`,
	}, nil, &stdout, &stderr, AutomationDefinitions())
	if err != nil {
		t.Fatalf("real RunCLI over-budget failed: %v out=%s", err, stdout.String())
	}
	var cliBigEnv struct {
		Data workers.HarnessModelCatalog `json:"data"`
	}
	if uErr := json.Unmarshal(stdout.Bytes(), &cliBigEnv); uErr != nil {
		t.Fatalf("decode over-budget CLI JSON: %v", uErr)
	}
	if !cliBigEnv.Data.Truncated {
		t.Fatalf("expected >44 KiB fixture truncated on real CLI")
	}

	ctxMCP, cancelMCP := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelMCP()
	principal := automation.Principal{
		ID:       "harness:antigravity",
		CallerID: harnesses.HarnessAntigravity,
		Roles:    []string{"read", "edit", "execute"},
		Scopes:   map[string][]string{"workers": {"*"}},
		Toolsets: map[string]bool{automation.ToolsetCollab: true},
	}
	host := automation.NewMCPHost(&registryDirectCaller{app: a, token: func() string {
		tok, _ := a.Harnesses.CallerTokenForTest(harnesses.HarnessAntigravity)
		return tok
	}()}, principal, AutomationDefinitions())
	t1, t2 := mcp.NewInMemoryTransports()
	ss, err := host.Server.Connect(ctxMCP, t1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-parity", Version: "1.0"}, nil)
	cs, err := client.Connect(ctxMCP, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	mcpBigRes, err := cs.CallTool(ctxMCP, &mcp.CallToolParams{
		Name:      "harnesses_models",
		Arguments: map[string]any{"harness_id": "codex"},
	})
	if err != nil {
		t.Fatalf("MCP over-budget CallTool failed: %v", err)
	}
	mcpBigBytes, _ := json.Marshal(mcpBigRes.StructuredContent)
	var mcpBigEnv struct {
		Data workers.HarnessModelCatalog `json:"data"`
	}
	if uErr := json.Unmarshal(mcpBigBytes, &mcpBigEnv); uErr != nil {
		t.Fatalf("decode over-budget MCP StructuredContent: %v", uErr)
	}
	cNorm, mNorm := cliBigEnv.Data, mcpBigEnv.Data
	cNorm.Cached, cNorm.Source, cNorm.AgeSeconds = false, "", 0
	mNorm.Cached, mNorm.Source, mNorm.AgeSeconds = false, "", 0
	if !reflect.DeepEqual(cNorm, mNorm) {
		t.Fatalf("real RunCLI vs MCP over-budget parity mismatch:\ncli=%+v\nmcp=%+v", cNorm, mNorm)
	}

	// Real RunCLI probe_failed must exit with ExitError code 1!
	stubCatalog.err = errors.New("simulated probe failure")
	stdout.Reset()
	stderr.Reset()
	failErr := automation.RunCLI(context.Background(), []string{
		"harnesses_models",
		"--home", a.Config.Home,
		"--caller", harnesses.HarnessAntigravity,
		"--args", `{"harness_id":"codex","refresh":true}`,
	}, nil, &stdout, &stderr, AutomationDefinitions())
	var exitErr *automation.ExitError
	if failErr == nil || !errors.As(failErr, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("expected real RunCLI ExitError code 1 on probe_failed, got err=%v out=%s", failErr, stdout.String())
	}
	if !strings.Contains(stdout.String(), `"code":"probe_failed"`) {
		t.Fatalf("expected probe_failed JSON on stdout, got %s", stdout.String())
	}
}

func TestWorkersCreateAndSendPassThroughUnlistedModel(t *testing.T) {
	st := &stubWorkerAdapter{}
	n, ws, tok := setupM1WorkerNode(t, st)
	a := n.app
	// workers_create and workers_send must NOT block unlisted model strings.
	op1 := operations.NewID(time.Now().UTC())
	cr := testAutomationCall(a, tok, "workers_create", op1, workerCreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		Alias:         "custom-model-wkr",
		Model:         "custom-unlisted-model-v99",
	})
	if cr.Error != nil {
		t.Fatalf("expected workers_create to pass through unlisted model, got %+v", cr.Error)
	}
	w := cr.Data.(workers.Worker)
	op2 := operations.NewID(time.Now().UTC())
	sr := testAutomationCall(a, tok, "workers_send", op2, workerSendInput{
		WorkerID: w.ID,
		Prompt:   "test",
		Model:    "another-custom-model-v100",
	})
	if sr.Error != nil {
		t.Fatalf("expected workers_send to pass through unlisted model, got %+v", sr.Error)
	}
}

type stubCatalogAdapter struct {
	harnessID string
	cat       workers.HarnessModelCatalog
	err       error
}

func (s *stubCatalogAdapter) HarnessID() string { return s.harnessID }
func (s *stubCatalogAdapter) OpenThread(ctx context.Context, spec workers.ThreadOpenSpec) (workers.ThreadHandle, error) {
	return workers.ThreadHandle{Key: spec.WorkerID, NativeSessionID: "t1"}, nil
}
func (s *stubCatalogAdapter) StartTurn(ctx context.Context, handle workers.ThreadHandle, spec workers.TurnStartSpec, onEvent func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
	ch := make(chan workers.TurnOutcome, 1)
	ch <- workers.TurnOutcome{State: workers.TurnCompleted}
	return "turn1", ch, nil
}
func (s *stubCatalogAdapter) InterruptTurn(ctx context.Context, handle workers.ThreadHandle, nativeTurnID string) error {
	return nil
}
func (s *stubCatalogAdapter) ForceKill(handle workers.ThreadHandle) error { return nil }
func (s *stubCatalogAdapter) InspectThreadTurns(ctx context.Context, handle workers.ThreadHandle) ([]workers.NativeTurnRecord, error) {
	return nil, nil
}
func (s *stubCatalogAdapter) CloseThread(handle workers.ThreadHandle) error { return nil }
func (s *stubCatalogAdapter) ProbeModels(ctx context.Context, spec workers.ModelProbeSpec) (workers.HarnessModelCatalog, error) {
	if s.err != nil {
		return workers.HarnessModelCatalog{}, s.err
	}
	return s.cat, nil
}

type testUpgradableCatalogCaller struct {
	instanceID string
	defs       []automation.Definition
	reg        *automation.Registry
}

func (c *testUpgradableCatalogCaller) Call(ctx context.Context, op, id string, args json.RawMessage) (automation.Response, error) {
	if op == "capabilities" {
		return automation.Response{
			Version:  automation.APIVersion,
			Instance: c.instanceID,
			Data: map[string]any{
				"instance_id":     c.instanceID,
				"policy_revision": "rev1",
				"roles":           []string{"read", "edit", "execute"},
				"toolsets":        map[string]bool{automation.ToolsetCollab: true},
			},
		}, nil
	}
	return c.reg.Dispatch(ctx, "tok", automation.Request{
		Version:   automation.APIVersion,
		Node:      "node-1",
		ID:        id,
		Operation: op,
		Arguments: args,
	}), nil
}

func (c *testUpgradableCatalogCaller) FetchDefinitions(ctx context.Context) (string, []automation.Definition, error) {
	return c.instanceID, c.defs, nil
}

var _ = bufio.ErrTooLong
