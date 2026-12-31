package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestCodexServiceTierCatalog(t *testing.T) {
	page, err := parseCodexModelListPage(json.RawMessage(`{"data":[
        {"model":"current","defaultServiceTier":" PRIORITY ","serviceTiers":[
            {"id":"priority","name":"Fast","description":"More usage","extra":"ignored"},
            {"id":"future","name":"Future"}],"additionalSpeedTiers":["fast"]},
        {"model":"old","defaultServiceTier":"default","additionalSpeedTiers":["fast","fast"]},
        {"model":"legacy-spaced","additionalSpeedTiers":[" Fast "]},
        {"model":"future-default","defaultServiceTier":"future","serviceTiers":[]},
        {"model":"default-only","defaultServiceTier":"priority"},
        {"model":"unknown"}
    ]}`))
	if err != nil {
		t.Fatal(err)
	}
	var cat HarnessModelCatalog
	for _, raw := range page.Data {
		item, err := mapCodexModelInfo(raw)
		if err != nil {
			t.Fatal(err)
		}
		cat.Models = append(cat.Models, item)
	}
	wantTiers := [][]string{{"standard", "fast"}, {"standard", "fast"}, {"standard", "fast"}, {"standard"}, nil, nil}
	wantDefaults := []string{"fast", "standard", "", "", "fast", ""}
	if len(cat.Models) != len(wantTiers) {
		t.Fatalf("models: %+v", cat.Models)
	}
	for i, m := range cat.Models {
		if !slices.Equal(m.SupportedServiceTiers, wantTiers[i]) {
			t.Fatalf("%s tiers: %v, want %v", m.ID, m.SupportedServiceTiers, wantTiers[i])
		}
		if m.DefaultServiceTier != wantDefaults[i] {
			t.Fatalf("%s default tier: %q, want %q", m.ID, m.DefaultServiceTier, wantDefaults[i])
		}
	}
	out := fitModelCatalogBudget(cat)
	out.Models[0].SupportedServiceTiers[1] = "changed"
	if cat.Models[0].SupportedServiceTiers[1] != ServiceTierFast {
		t.Fatal("shared catalog tier slices")
	}
}

func TestCodexServiceTierCatalogBudget(t *testing.T) {
	cat := HarnessModelCatalog{DefaultModel: "m-255"}
	for i := range 256 {
		cat.Models = append(cat.Models, HarnessModelInfo{
			ID: fmt.Sprintf("m-%d", i), IsDefault: i == 255,
			DisplayName:               fmt.Sprintf("Code generation model %d", i),
			Description:               "Use more credits for lower latency",
			SupportedReasoningEfforts: []string{"low", "high", "xhigh"},
			SupportedServiceTiers:     []string{ServiceTierStandard, ServiceTierFast},
			DefaultServiceTier:        ServiceTierFast,
		})
	}
	out := fitModelCatalogBudget(cat)
	if !out.Truncated || len(out.Models) == 0 || len(out.Models) >= 256 || marshalLen(out) > maxModelCatalogJSONBytes {
		t.Fatalf("truncated=%v kept=%d size=%d", out.Truncated, len(out.Models), marshalLen(out))
	}
	foundDefault := false
	for _, m := range out.Models {
		foundDefault = foundDefault || m.ID == cat.DefaultModel
		if m.DefaultServiceTier != ServiceTierFast || !slices.Equal(m.SupportedServiceTiers, []string{ServiceTierStandard, ServiceTierFast}) {
			t.Fatalf("tier information lost: %+v", m)
		}
	}
	if !foundDefault || cat.Models[0].Description == "" {
		t.Fatal("budgeting dropped default model or mutated original metadata")
	}
}

func TestCodexServiceTierValidation(t *testing.T) {
	codexCaps, ok := harnesses.StaticCapabilities(harnesses.HarnessCodex)
	if !ok || !slices.Equal(codexCaps.ServiceTiers, []string{ServiceTierStandard, ServiceTierFast}) {
		t.Fatalf("codex capabilities.service_tiers = %v (ok=%v)", codexCaps.ServiceTiers, ok)
	}
	for _, harness := range []string{harnesses.HarnessClaudeCode, harnesses.HarnessAntigravity, harnesses.HarnessDeepSeek} {
		caps, ok := harnesses.StaticCapabilities(harness)
		if !ok || len(caps.ServiceTiers) != 0 {
			t.Fatalf("%s capabilities.service_tiers = %v (ok=%v), want empty", harness, caps.ServiceTiers, ok)
		}
		for _, tier := range []string{ServiceTierFast, ServiceTierStandard} {
			if _, err := normalizeServiceTier(harness, tier, true); !isAutomationCode(err, "invalid_parameters") {
				t.Fatalf("accepted %s for %s: %v", tier, harness, err)
			}
		}
		if v, err := normalizeServiceTier(harness, ServiceTierInherit, true); err != nil || v != "" {
			t.Fatalf("inherit: %q %v", v, err)
		}
	}
}

func TestCodexServiceTierRequestFields(t *testing.T) {
	for _, tc := range []struct{ tier, wire string }{{"", ""}, {"standard", "default"}, {"fast", "priority"}} {
		for _, session := range []string{"", "resume-id"} {
			method, p, _ := buildCodexThreadOpenRequest(ThreadOpenSpec{ServiceTier: tc.tier, NativeSessionID: session}, "read-only", "never", "user")
			got, ok := p["serviceTier"]
			if ok != (tc.wire != "") || ok && got != tc.wire {
				t.Fatalf("%s tier=%q: %v", method, tc.tier, p)
			}
		}
		p := buildCodexTurnStartParams("id", TurnStartSpec{ServiceTier: tc.tier}, codexTurnConfigPlan{useCollabReset: true})
		got, ok := p["serviceTierForTurn"]
		if ok != (tc.wire != "") || ok && got != tc.wire || p["collaborationMode"] == nil {
			t.Fatalf("tier=%q: %v", tc.tier, p)
		}
		if _, ok := p["serviceTier"]; ok {
			t.Fatal("per-turn selection mutated the thread")
		}
	}
	in := TurnWireEstimateInput{HarnessID: harnesses.HarnessCodex, Prompt: "hello"}
	before, err := measureEncodedTurnPayloadBytes(in)
	if err != nil {
		t.Fatal(err)
	}
	in.ServiceTier = "fast"
	after, err := measureEncodedTurnPayloadBytes(in)
	if err != nil || after-before != len(`,"serviceTierForTurn":"priority"`) {
		t.Fatalf("wrong wire size: delta=%d err=%v", after-before, err)
	}
}

func formatObservedTierField(p map[string]any, key string) string {
	val, ok := p[key]
	if !ok {
		return "<absent>"
	}
	if val == nil {
		return "<null>"
	}
	return fmt.Sprint(val)
}

func waitWorkerTurnReleased(t *testing.T, svc *Service, turnID string) {
	t.Helper()
	svc.mu.Lock()
	rt := svc.activeTurns[turnID]
	svc.mu.Unlock()
	if rt == nil {
		return
	}
	select {
	case <-rt.doneCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for turn %s release", turnID)
	}
}

func TestCodexServiceTierOverrideAndResume(t *testing.T) {
	home, hs, root := setupHarnessForDefaultsTest(t, harnesses.HarnessCodex)
	peer := newCodexDefaultsPeer("tier-thread", "high", "tier-turn", false)
	var mu sync.Mutex
	var frames []string
	peer.observeRequest = func(method string, p map[string]any) {
		switch method {
		case "thread/start", "thread/resume", "turn/start":
			mu.Lock()
			defer mu.Unlock()
			frames = append(frames, method+":"+formatObservedTierField(p, "serviceTier")+"/"+formatObservedTierField(p, "serviceTierForTurn"))
		}
	}
	ctx := context.Background()
	open := func() *Service {
		svc, err := NewService(home, hs, peer.makeAdapter())
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := open()
	defer func() {
		if svc != nil {
			_ = svc.Close(ctx)
		}
	}()
	w, err := svc.Create(ctx, CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: root, OperationID: "tier-create", ServiceTier: ServiceTierFast})
	if err != nil || w.ServiceTier != ServiceTierFast {
		t.Fatalf("create: %q %v", w.ServiceTier, err)
	}
	for i, tier := range []string{ServiceTierStandard, "", ServiceTierStandard, ServiceTierInherit, ServiceTierFast} {
		if i == 3 {
			if err := svc.Close(ctx); err != nil {
				t.Fatal(err)
			}
			svc = open()
		}
		turn, err := svc.Send(ctx, SendInput{OperationID: fmt.Sprintf("tier-%d", i), WorkerID: w.ID, Prompt: "test", ServiceTier: tier, ServiceTierSet: tier != ""})
		if err != nil {
			t.Fatal(err)
		}
		done, _, _, err := svc.Wait(ctx, turn.ID, w.WorkspaceID, 5*time.Second)
		waitWorkerTurnReleased(t, svc, turn.ID)
		if tier == ServiceTierInherit {
			tier = ""
		}
		if err != nil || done.State != TurnCompleted || done.ServiceTier != tier {
			t.Fatalf("turn %d: state=%q tier=%q err=%v", i, done.State, done.ServiceTier, err)
		}
	}
	saved, turns, err := svc.Get(w.ID, w.WorkspaceID)
	if err != nil || saved.ServiceTier != ServiceTierFast || len(turns) != 5 {
		t.Fatalf("restored tier=%q turns=%d err=%v", saved.ServiceTier, len(turns), err)
	}
	want := []string{
		"thread/start:priority/<absent>", "turn/start:<absent>/default", "turn/start:<absent>/<absent>",
		"turn/start:<absent>/default", "thread/resume:priority/<absent>", "turn/start:<absent>/<absent>", "turn/start:<absent>/priority",
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(frames, want) {
		t.Fatalf("RPC tier fields: %v, want %v", frames, want)
	}
}
