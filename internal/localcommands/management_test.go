package localcommands

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
)

func TestManagementDirectoryAndRunBudget(t *testing.T) {
	r, m, b, _, command := managedFixture(t)
	// Populate the maximum legal directory without performing 10,000 complete
	// catalog rewrites. Every item starts idle and has a real script graph.
	for i := 1; i < 10000; i++ {
		item := command
		item.ID, item.Revision, item.Name = model.ID(), model.ID(), fmt.Sprintf("command%d", i)
		r.catalog.Commands = append(r.catalog.Commands, item)
	}
	raw, err := json.Marshal(r.catalog)
	if err != nil || len(raw) <= 2<<20 || len(raw) >= maxCatalogBytes {
		t.Fatalf("fixture size %d: %v", len(raw), err)
	}
	ids := make([]string, 0, len(r.catalog.Commands))
	revision := ""
	for {
		page, err := r.ListPage(revision, len(ids), 200)
		if err != nil || page.Total != 10000 || page.Revision == "" || len(page.Items) == 0 {
			t.Fatalf("directory offset=%d count=%d: %v", len(ids), len(page.Items), err)
		}
		if revision != "" && page.Revision != revision {
			t.Fatal("revision changed between pages")
		}
		revision = page.Revision
		checkManagementMessageSize(t, page)
		for _, item := range page.Items {
			if item.Graph != nil || item.ID != r.catalog.Commands[len(ids)].ID || item.Revision == "" {
				t.Fatal("unexpected directory entry", item.ID)
			}
			ids = append(ids, item.ID)
		}
		if page.NextOffset == 0 {
			break
		}
		if page.NextOffset != len(ids) {
			t.Fatal("non-contiguous directory")
		}
	}
	if len(ids) != 10000 {
		t.Fatal("incomplete directory", len(ids))
	}
	checkRunBatches(t, r, ids, "")
	first, execution := startInstance(t, m, b, command)
	checkRunBatches(t, r, ids, first.ID)
	execution.complete()
	finishedInstance(t, m, command.ID, first.ID)
}

func checkRunBatches(t *testing.T, r *Registry, ids []string, running string) {
	t.Helper()
	all := map[string]RunState{}
	for batch := range slices.Chunk(ids, 256) {
		states, err := r.RunStatesBatch(batch)
		if err != nil || len(states) != len(batch) {
			t.Fatal("batch", len(batch), len(states), err)
		}
		checkManagementMessageSize(t, states)
		for id, state := range states {
			all[id] = state
			if running != "" && id == ids[0] {
				if state.Active != 1 || !slices.Equal(state.ActiveRunIDs, []string{running}) || state.RunID != running {
					t.Fatal("lost active instance", state)
				}
			} else if state.Active != 0 || state.RunID != "" {
				t.Fatal("unexpected active instance", id, state)
			}
		}
	}
	// Even the aggregate of all idle states must fit, despite 10k legacy wire
	// entries exceeding the limit. Each real request carries just one batch.
	checkManagementMessageSize(t, map[string]any{"runs": all, "managed_available": true})
}

func checkManagementMessageSize(t *testing.T, value any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"type": "response", "payload": value})
	if err != nil || len(raw) >= 2<<20 {
		t.Fatalf("response size %d: %v", len(raw), err)
	}
}

func TestManagementPageRevisionAndBatchValidation(t *testing.T) {
	r, _, _, _, c := managedFixture(t)
	page, err := r.ListPage("", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	saveCommand(t, r, testCommand(t, "later"))
	for _, revision := range []string{"", page.Revision} {
		if _, err := r.ListPage(revision, 1, 1); err == nil {
			t.Fatal("accepted missing or stale revision")
		}
	}
	for _, ids := range [][]string{nil, {c.ID, c.ID}, {"bad"}, make([]string, 257)} {
		if _, err := r.RunStatesBatch(ids); err == nil {
			t.Fatal("accepted invalid batch", len(ids))
		}
	}
}
