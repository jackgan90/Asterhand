package app

import (
	"bytes"
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/executor/workspaceplugin"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func waitTurnInactive(t *testing.T, svc *workers.Service, turnID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		active := false
		for _, trn := range svc.ActiveTurnsSnapshot() {
			if trn.ID == turnID {
				active = true
				break
			}
		}
		if !active {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for turn %s to leave active turns", turnID)
		}
		time.Sleep(time.Millisecond)
	}
}

func callServiceTierAutomation(
	t *testing.T, ctx context.Context, a *App, cs *mcp.ClientSession,
	transport, name string, args map[string]any, invalid bool,
) map[string]any {
	t.Helper()
	var raw []byte
	var failed bool
	if transport == "MCP" {
		result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		failed = result.IsError
		if failed {
			raw = []byte(result.Content[0].(*mcp.TextContent).Text)
		} else {
			raw, err = json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
		}
	} else {
		var out, diag bytes.Buffer
		b, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		err = automation.RunCLI(ctx, []string{name, "--home", a.Config.Home, "--caller", harnesses.HarnessAntigravity, "--args", string(b)}, nil, &out, &diag, AutomationDefinitions())
		failed = err != nil
		raw = out.Bytes()
	}
	if invalid {
		if !failed || !strings.Contains(string(raw), "invalid_parameters") {
			t.Fatalf("%s %s accepted invalid tier or returned wrong error: %s", transport, name, raw)
		}
		return nil
	}
	var resp struct {
		Data map[string]any `json:"data"`
	}
	if failed || json.Unmarshal(raw, &resp) != nil || resp.Data == nil {
		t.Fatalf("%s %s: %s", transport, name, raw)
	}
	return resp.Data
}

func TestWorkerServiceTierCLIAndMCP(t *testing.T) {
	n, ws, tok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	cs, closeMCP := openTestWaitMCPSession(t, a, tok)
	defer closeMCP()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	call := func(transport, name string, args map[string]any, invalid bool) map[string]any {
		return callServiceTierAutomation(t, ctx, a, cs, transport, name, args, invalid)
	}
	for _, transport := range []string{"MCP", "CLI"} {
		if transport == "CLI" && runtime.GOOS != "windows" {
			continue
		}
		codexView := call(transport, "harnesses_get", map[string]any{"harness_id": harnesses.HarnessCodex}, false)
		caps := codexView["capabilities"].(map[string]any)
		tiers, _ := caps["service_tiers"].([]any)
		if len(tiers) != 2 || tiers[0] != "standard" || tiers[1] != "fast" {
			t.Fatalf("%s codex capabilities.service_tiers = %v", transport, caps["service_tiers"])
		}
		claudeView := call(transport, "harnesses_get", map[string]any{"harness_id": harnesses.HarnessClaudeCode}, false)
		if claudeCaps := claudeView["capabilities"].(map[string]any); func() bool { _, ok := claudeCaps["service_tiers"]; return ok }() {
			t.Fatalf("%s claude capabilities.service_tiers = %v, want omitted", transport, claudeCaps["service_tiers"])
		}
		create := map[string]any{"harness_id": "codex", "workspace_root": ws.RootPath, "alias": "tier-" + strings.ToLower(transport), "service_tier": "fast"}
		worker := call(transport, "workers_create", create, false)
		if worker["service_tier"] != "fast" {
			t.Fatalf("default: %v", worker)
		}
		id := worker["worker_id"].(string)
		send := map[string]any{"worker_id": id, "prompt": "fixture"}
		for _, bad := range []any{nil, "", "FAST", "fast ", "priority", "turbo"} {
			create["service_tier"], send["service_tier"] = bad, bad
			call(transport, "workers_create", create, true)
			call(transport, "workers_send", send, true)
		}
		for i, tier := range []string{"standard", "inherit", ""} {
			if tier == "" {
				delete(send, "service_tier")
			} else {
				send["service_tier"] = tier
			}
			turn := call(transport, "workers_send", send, false)
			turnID := turn["turn_id"].(string)
			done, _, _, err := a.Workers.Wait(ctx, turnID, ws.ID, 5*time.Second)
			waitTurnInactive(t, a.Workers, turnID)
			if tier == "inherit" {
				tier = ""
			}
			if err != nil || done.State != workers.TurnCompleted || done.ServiceTier != tier || done.TurnSeq != i+1 {
				t.Fatalf("%s turn %d state=%s tier=%q seq=%d err=%v", transport, i, done.State, done.ServiceTier, done.TurnSeq, err)
			}
		}
		history := call(transport, "workers_turns", map[string]any{"worker_id": id}, false)
		items := history["items"].([]any)
		if len(items) != 3 {
			t.Fatalf("history len=%d: %v", len(items), items)
		}
		if items[2].(map[string]any)["service_tier"] != "standard" {
			t.Fatalf("turn 1 history tier: %v", items[2])
		}
		for _, idx := range []int{0, 1} {
			if val, exists := items[idx].(map[string]any)["service_tier"]; exists {
				t.Fatalf("inherited turn history[%d] unexpectedly included service_tier=%v", idx, val)
			}
		}
		saved, err := a.Workers.GetWorker(id, ws.ID)
		if err != nil || saved.ServiceTier != "fast" {
			t.Fatalf("worker tier=%q err=%v", saved.ServiceTier, err)
		}
	}
}

func TestProjectPanelTurnMinimalPreservesServiceTier(t *testing.T) {
	trn := workers.Turn{
		ID:          "turn_min_tier",
		WorkerID:    "wkr_min_tier",
		HarnessID:   harnesses.HarnessCodex,
		TurnSeq:     2,
		State:       workers.TurnCompleted,
		Model:       strings.Repeat("m", 20<<10),
		ServiceTier: workers.ServiceTierStandard,
	}
	view := projectPanelTurn(trn, 18<<10)
	if view.Model != "" {
		t.Fatalf("expected over-budget turn to fall back to minimal panelTurnView, got model len=%d", len(view.Model))
	}
	if view.ServiceTier != workers.ServiceTierStandard {
		t.Fatalf("minimal panelTurnView dropped service_tier: got %q, want %q", view.ServiceTier, workers.ServiceTierStandard)
	}
}

func TestServiceTierSchemaConsistency(t *testing.T) {
	want := []string{harnesses.ServiceTierInherit}
	seen := map[string]bool{harnesses.ServiceTierInherit: true}
	for _, id := range harnesses.KnownHarnessIDs() {
		caps, ok := harnesses.StaticCapabilities(id)
		if !ok {
			t.Fatalf("missing StaticCapabilities for %s", id)
		}
		for _, tier := range caps.ServiceTiers {
			if !seen[tier] {
				seen[tier] = true
				want = append(want, tier)
			}
		}
	}
	slices.Sort(want)

	checkEnum := func(name string, got []string) {
		t.Helper()
		cp := append([]string(nil), got...)
		slices.Sort(cp)
		if !slices.Equal(cp, want) {
			t.Fatalf("%s enum = %v, want %v", name, got, want)
		}
	}

	for _, op := range []struct {
		name   string
		schema map[string]any
	}{
		{"workers_create", automation.Schema[workerCreateInput]()},
		{"workers_send", automation.Schema[workerSendInput]()},
	} {
		props := op.schema["properties"].(map[string]any)
		field := props["service_tier"].(map[string]any)
		checkEnum(op.name, field["enum"].([]string))
	}

	var platform struct {
		Fields map[string]struct {
			Enum []string `json:"enum"`
		} `json:"fields"`
	}
	if err := json.Unmarshal([]byte(workspaceplugin.PlatformSchema), &platform); err != nil {
		t.Fatal(err)
	}
	checkEnum("platform-schema.json", platform.Fields["service_tier"].Enum)
}
