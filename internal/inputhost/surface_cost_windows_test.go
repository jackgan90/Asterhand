//go:build windows

package inputhost

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
)

func TestNativeSurfaceCostAndRepeatedCleanup(t *testing.T) {
	if strings.TrimSpace(os.Getenv("ASTERHAND_INPUT_HOST_TEST_DIRECTORY")) != "" {
		t.Skip("isolated input host directory configured; remote host cost test owns ASTERHAND_SURFACE_REPORT")
	}
	n, _ := strconv.Atoi(os.Getenv("ASTERHAND_SURFACE_CYCLES"))
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" || n < 1 {
		t.Skip("explicit desktop and cycle budget required")
	}
	if n > 100 {
		t.Fatal("cycle budget exceeds 100")
	}
	requireNativeDesktop(t)
	var cold, warm, closeTimes []float64
	var peakAdded uint64
	var idlePercent float64
	base := webviewtest.ProcessTreeCost()
	for i := 0; i < n; i++ {
		start := time.Now()
		s, err := startNativeSurface(t.TempDir(), nil, func(err error) { t.Errorf("surface: %v", err) })
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		cold = append(cold, float64(time.Since(start).Microseconds())/1000)
		live := webviewtest.ProcessTreeCost()
		if live.Commit > base.Commit {
			peakAdded = max(peakAdded, live.Commit-base.Commit)
		}
		start = time.Now()
		if err = s.Snapshot(context.Background()); err != nil {
			t.Fatal(err)
		}
		warm = append(warm, float64(time.Since(start).Microseconds())/1000)
		if i == 0 {
			before := webviewtest.ProcessTreeCost()
			started := time.Now()
			time.Sleep(2 * time.Second)
			after := webviewtest.ProcessTreeCost()
			idlePercent = float64(after.CPU-before.CPU) / float64(time.Since(started).Nanoseconds()/100) * 100
			if os.Getenv("ASTERHAND_IDLE_DIAGNOSTIC") == "1" {
				t.Logf("initial CPU %.3f%%, processes %d -> %d", idlePercent, before.Count, after.Count)
				for id, value := range after.Samples {
					if old, ok := before.Samples[id]; ok {
						t.Logf("pid %d (self=%v) initial cpu_ms %.3f", id, id == uint32(os.Getpid()), float64(value-old)/10000)
					}
				}
				for sample := 0; sample < 4; sample++ {
					before = webviewtest.ProcessTreeCost()
					started = time.Now()
					time.Sleep(2 * time.Second)
					after = webviewtest.ProcessTreeCost()
					t.Logf("idle diagnostic %d: %.3f%%, processes %d -> %d", sample+1, float64(after.CPU-before.CPU)/float64(time.Since(started).Nanoseconds()/100)*100, before.Count, after.Count)
				}
			}
		}
		start = time.Now()
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		closeTimes = append(closeTimes, float64(time.Since(start).Microseconds())/1000)
		if cost := webviewtest.ProcessTreeCost(); cost.Count > base.Count {
			t.Fatalf("owned browser process survived cycle %d: baseline=%d current=%d", i+1, base.Count, cost.Count)
		}
		if (i+1)%10 == 0 {
			t.Logf("completed %d/%d surface lifecycles", i+1, n)
		}
	}
	p95 := func(values []float64) float64 { sort.Float64s(values); return values[(len(values)-1)*95/100] }
	report := map[string]any{"cycles": n, "cold_p95_ms": p95(cold), "bridge_roundtrip_p95_ms": p95(warm), "close_p95_ms": p95(closeTimes), "peak_added_commit_bytes": peakAdded, "hidden_cpu_percent_one_core": idlePercent, "orphaned_processes": 0, "budgets": map[string]any{"cold_p95_ms": 10000, "bridge_roundtrip_p95_ms": 200, "added_commit_bytes": 350 * 1024 * 1024, "hidden_cpu_percent_one_core": 1}}
	encoded, _ := json.MarshalIndent(report, "", "  ")
	t.Log(string(encoded))
	if path := os.Getenv("ASTERHAND_SURFACE_REPORT"); path != "" {
		if err := os.WriteFile(path, encoded, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if p95(cold) > 10000 || p95(warm) > 200 || peakAdded > 350*1024*1024 || idlePercent > 1 {
		t.Fatal("frozen engineering budget failed; inspect measured report")
	}
}
