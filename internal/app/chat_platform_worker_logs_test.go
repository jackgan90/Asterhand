package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestChatPlatformWorkerLogsContinueAtDeliveredSequences(t *testing.T) {
	n, ws, _ := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	worker := platformAppCall(t, a, "coding_worker_create", "", workspace.PlatformArgs{"harness_id": "codex", "workspace_root": ws.RootPath, "access_mode": "read_only"})
	turn := platformAppCall(t, a, "coding_worker_send", "send", workspace.PlatformArgs{"worker_id": worker["worker_id"], "prompt": "Seed fixture logs"})
	id := turn["turn_id"].(string)
	if _, err := a.Workers.WaitSnapshot(context.Background(), id, "", workers.WaitOptions{WaitDuration: 5 * time.Second}); err != nil {
		t.Fatal(err)
	}
	st, err := workers.OpenStore(a.Config.Home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for range 45 {
		if _, err := st.AppendLog(id, workers.LogEntry{Timestamp: time.Now(), Kind: "fixture", Summary: strings.Repeat("<&\x01", 700)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, backward := range []bool{false, true} {
		seen := map[int64]bool{}
		args := workspace.PlatformArgs{"turn_id": id, "log_limit": float64(100)}
		if !backward {
			args["after_seq"] = float64(0)
		}
		for i := 0; i < 100; i++ {
			out, err := a.chatWorkerLogs(args)
			if err != nil || !workspace.PlatformJSONFits(out) {
				t.Fatalf("%v", err)
			}
			page := out.(workerLogsView)
			for _, entry := range page.Entries {
				if seen[entry.Seq] {
					t.Fatalf("duplicate seq: %d", entry.Seq)
				}
				seen[entry.Seq] = true
			}
			if strings.Contains(page.NextStep, "workers_") {
				t.Fatal(page.NextStep)
			}
			if !page.HasMore {
				break
			}
			if backward {
				if page.EarlierBeforeSeq != page.Entries[0].Seq {
					t.Fatal(page)
				}
				args["before_seq"] = float64(page.EarlierBeforeSeq)
			} else {
				if page.NextAfterSeq != page.Entries[len(page.Entries)-1].Seq {
					t.Fatal(page)
				}
				args["after_seq"] = float64(page.NextAfterSeq)
			}
		}
		if len(seen) < 45 {
			t.Fatalf("retained logs delivered: %d", len(seen))
		}
	}
}
