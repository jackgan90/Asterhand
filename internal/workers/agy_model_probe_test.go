package workers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestParseAntigravityModelList(t *testing.T) {
	raw := "\r\ngemini-4-neon-high\tGemini 4 Neon (High)\r\ngemini-4-neon-low\tGemini 4 Neon (Low)\r\n"
	catalog, err := parseAntigravityModelList(raw)
	if err != nil || catalog.TotalModels != 2 || catalog.DefaultModel != "" || catalog.Status != "ready" {
		t.Fatalf("catalog = %+v, %v", catalog, err)
	}
	first := catalog.Models[0]
	if first.ID != "gemini-4-neon-high" || first.DisplayName != "Gemini 4 Neon (High)" || first.ReasoningEffortsKnown || first.IsDefault {
		t.Fatalf("incorrect variant data: %+v", first)
	}
	for _, malformed := range []string{"", "Authentication required", raw + "warning", "id\t", "id\tname\textra", "model id\tname"} {
		if _, err := parseAntigravityModelList(malformed); err == nil {
			t.Fatalf("accepted malformed response %q", malformed)
		}
	}
	var large strings.Builder
	for i := 0; i <= maxModelProbeItems; i++ {
		fmt.Fprintf(&large, "model-%d\tModel %d\n", i, i)
	}
	bounded, err := parseAntigravityModelList(large.String())
	if err != nil || !bounded.UpstreamTruncated || len(bounded.Models) != maxModelProbeItems || bounded.TotalModels != maxModelProbeItems+1 {
		t.Fatalf("incorrect catalog limit: models=%d total=%d truncated=%v err=%v", len(bounded.Models), bounded.TotalModels, bounded.UpstreamTruncated, err)
	}
}

func TestAntigravityModelProbeFailure(t *testing.T) {
	for _, test := range []struct {
		diagnostic string
		needsLogin bool
	}{
		{"Error: not logged in. Please sign in.", true},
		{"dial tcp: synthetic-private-address; not logged in", false},
		{"unrecognized failure on synthetic-private-address", false},
	} {
		catalog, err := antigravityModelProbeFailure(test.diagnostic)
		if test.needsLogin != (err == nil && catalog.Status == "login_required") {
			t.Fatalf("incorrect status %q, err=%v", catalog.Status, err)
		}
		if err != nil && strings.Contains(err.Error(), "synthetic-private-address") {
			t.Fatal("returned raw diagnostics to the caller")
		}
	}
}

func TestAntigravityProbeModelsOffline(t *testing.T) {
	a := NewAntigravityAdapter()
	a.spawn = func(_ string, args []string, _ string, _ []string) (workerProcess, error) {
		if len(args) != 1 || args[0] != "models" {
			t.Fatalf("unexpected probe args: %v", args)
		}
		p := newPipeFakeProc()
		go func() {
			_, _ = p.outW.Write([]byte("gemini-4-neon-high\tGemini 4 Neon (High)\nclaude-opus-5-5-high\tClaude Opus 5.5 (High)\n"))
			p.finish()
		}()
		return p, nil
	}
	cat, err := a.ProbeModels(context.Background(), ModelProbeSpec{Executable: "agy"})
	if err != nil || cat.Status != "ready" || len(cat.Models) != 2 || cat.Models[1].ID != "claude-opus-5-5-high" {
		t.Fatalf("unexpected offline probe result: %+v err=%v", cat, err)
	}
	if _, err := a.ProbeModels(context.Background(), ModelProbeSpec{Executable: filepath.Join("Apps", "Antigravity.exe")}); err == nil {
		t.Fatal("expected desktop Antigravity.exe to be rejected for model probe")
	}
}

func TestAntigravityModelCatalogLive(t *testing.T) {
	if os.Getenv("ASTERHAND_LIVE_AGY_MODEL_CATALOG") != "1" {
		t.Skip("set ASTERHAND_LIVE_AGY_MODEL_CATALOG=1 to probe the official installed agy CLI")
	}
	home := t.TempDir()
	hs, err := harnesses.Open(home, filepath.Join(home, "asterhand.exe"))
	if err != nil {
		t.Fatal(err)
	}
	hs.AntigravityConfigPath = filepath.Join(home, "mcp.json")
	enabled := true
	setPolicy := func() {
		t.Helper()
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessAntigravity, CollabWorkerEnabled: &enabled}); err != nil {
			t.Fatal(err)
		}
	}
	setPolicy()
	svc, err := NewService(home, hs, NewAntigravityAdapter())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close(context.Background())
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	q := HarnessModelsQuery{HarnessID: harnesses.HarnessAntigravity}
	for i, source := range []string{"live_probe", "cache", "live_probe"} {
		q.Refresh = i == 2
		catalog, err := svc.ListHarnessModels(ctx, q)
		if err != nil || catalog.Source != source || catalog.Status != "ready" || len(catalog.Models) == 0 {
			t.Fatalf("catalog source=%q status=%q count=%d err=%v", catalog.Source, catalog.Status, len(catalog.Models), err)
		}
	}
	enabled = false
	setPolicy()
	q.Refresh = false
	if _, err := svc.ListHarnessModels(ctx, q); err == nil || automation.PublicError(err).Code != "forbidden" {
		t.Fatalf("disabled worker policy allowed catalog read: %v", err)
	}
}
