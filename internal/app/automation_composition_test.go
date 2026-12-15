package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func TestBatchKeepsFixedIdentitiesAndNeverReplays(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	p, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"commands": {"*"}})
	v := automation.BatchSubmit{OnError: "continue"}
	for i := range 8 {
		v.Items = append(v.Items, automation.BatchItem{Operation: "commands_create", Arguments: compactResult(automation.CommandInput{Name: "batch_" + strconv.Itoa(i), Graph: apiTestGraph(filepath.Join(t.TempDir(), "missing.ps1"))})})
	}
	id := operations.NewID(time.Now())
	reply := testAutomationCall(a, token, "batches_submit", id, v)
	if reply.Error != nil || reply.Receipt == nil || !reply.Receipt.Accepted {
		t.Fatal(reply)
	}
	await(t, "batch finished", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.runningBatches == 0 })
	catalog, _ := a.Commands.Snapshot()
	if len(catalog.Commands) != 8 {
		t.Fatal("lost batch item", len(catalog.Commands))
	}
	for range 2 {
		reply = testAutomationCall(a, token, "batches_submit", id, v)
		if reply.Error != nil {
			t.Fatal(reply)
		}
	}
	catalog, _ = a.Commands.Snapshot()
	if len(catalog.Commands) != 8 {
		t.Fatal("batch replayed")
	}
	var refs []string
	cursor := ""
	for {
		reply = testAutomationCall(a, token, "batches_get", "", automation.BatchGet{ID: id, Cursor: cursor})
		if reply.Error != nil {
			t.Fatal(reply)
		}
		b := compactResult(reply.Data)
		var page struct {
			Items []struct {
				Receipt operations.Receipt `json:"receipt"`
			} `json:"items"`
			Next string `json:"next"`
		}
		if err := json.Unmarshal(b, &page); err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			if item.Receipt.State != "completed" {
				t.Fatal(item)
			}
			refs = append(refs, item.Receipt.ID)
		}
		cursor = page.Next
		if cursor == "" {
			break
		}
	}
	if len(refs) != 8 {
		t.Fatal(refs)
	}
	// A restarted batch with a planned item but no admission proof never dispatches.
	original, _ := a.Store.Lookup(p.ID, a.Config.Get().NodeID, id)
	state, _ := a.Store.AutomationState(original.Identity)
	var persisted batchState
	_ = json.Unmarshal(state.Data, &persisted)
	persisted.Items[0].ID = operations.NewID(time.Now())
	persisted.Items[0].State = "dispatching"
	state.Data = compactResult(persisted)
	state.Complete = false
	if err := a.Store.SaveAutomationState(state); err != nil {
		t.Fatal(err)
	}
	a.Automation.Registry.Instance = "replacement"
	reply = testAutomationCall(a, token, "batches_get", "", automation.BatchGet{ID: id})
	var page struct {
		Items []struct {
			State string `json:"state"`
		} `json:"items"`
	}
	_ = json.Unmarshal(compactResult(reply.Data), &page)
	if reply.Error != nil || page.Items[0].State != "not_dispatched" {
		t.Fatal(reply)
	}
}

func TestBatchPreflightRejectsForbiddenItemBeforeAnyWrite(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	_, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"commands": {"*"}})
	v := automation.BatchSubmit{Items: []automation.BatchItem{
		{Operation: "commands_create", Arguments: compactResult(automation.CommandInput{Name: "safe", Graph: apiTestGraph(filepath.Join(t.TempDir(), "missing.ps1"))})},
		{Operation: "node_stop", Arguments: compactResult(automation.NodeStop{Instance: a.Automation.Registry.Instance})},
	}}
	reply := testAutomationCall(a, token, "batches_submit", operations.NewID(time.Now()), v)
	catalog, _ := a.Commands.Snapshot()
	if reply.Error == nil || len(catalog.Commands) != 0 {
		t.Fatal(reply, catalog)
	}
}

func TestMultiReadIsBoundedAndNeverAcceptsWrites(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	_, token := grantTestAutomation(t, a, []string{"read", "execute"}, map[string][]string{"node": {"*"}})
	v := automation.MultiRead{}
	for range 99 {
		v.Items = append(v.Items, automation.BatchItem{Operation: "node_version", Arguments: json.RawMessage(`{}`)})
	}
	v.Items = append(v.Items, automation.BatchItem{Operation: "node_stop", Arguments: compactResult(automation.NodeStop{Instance: a.Automation.Registry.Instance, StopActive: true})})
	reply := testAutomationCall(a, token, "read_many", "", v)
	if reply.Error != nil || a.Stopping() {
		t.Fatal(reply)
	}
	b, _ := json.Marshal(reply)
	if len(b) > automation.MaxResponse {
		t.Fatal(len(b))
	}
}

func TestMultiReadStopsCleanlyWithNextCursorWhenBudgetExpires(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	p, _ := grantTestAutomation(t, a, []string{"read"}, map[string][]string{"node": {"*"}})
	prev := multiReadBudget
	multiReadBudget = 80 * time.Millisecond
	t.Cleanup(func() { multiReadBudget = prev })

	v := automation.MultiRead{Items: []automation.BatchItem{
		{Operation: "node_version", Arguments: json.RawMessage(`{}`)},
		{Operation: "node_version", Arguments: json.RawMessage(`{}`)},
		{Operation: "node_version", Arguments: json.RawMessage(`{}`)},
	}}
	type pageResult struct {
		Items []struct {
			Index    int                `json:"index"`
			Response automation.Response `json:"response"`
		} `json:"items"`
		Next string `json:"next"`
	}

	// Case 1: item 0 succeeds, item 1 exhausts the page budget -> stop cleanly
	// without emitting a spurious timeout for item 1 or running item 2, and
	// resume from item 1 via the returned next cursor.
	calls := 0
	call := automation.Call{
		Principal: p,
		Identity:  operations.Identity{Node: a.Config.Get().NodeID},
		Run: func(runCtx context.Context, req automation.Request, _ func() error) automation.Response {
			calls++
			if calls == 2 {
				<-runCtx.Done()
				return automation.Response{Error: automation.Fail("wait_timeout", "page budget expired")}
			}
			return automation.Response{Data: map[string]int{"call": calls}}
		},
	}
	out, err := a.automationMultiRead(t.Context(), call, v)
	if err != nil {
		t.Fatal(err)
	}
	var page1 pageResult
	if err := json.Unmarshal(compactResult(out.Data), &page1); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(page1.Items) != 1 || page1.Items[0].Index != 0 || page1.Items[0].Response.Error != nil || page1.Next == "" {
		t.Fatalf("expected clean budget cut after item 0 with next cursor, calls=%d page=%+v", calls, page1)
	}

	v2 := v
	v2.Cursor = page1.Next
	call.Run = func(_ context.Context, _ automation.Request, _ func() error) automation.Response {
		return automation.Response{Data: map[string]bool{"ok": true}}
	}
	out2, err := a.automationMultiRead(t.Context(), call, v2)
	if err != nil {
		t.Fatal(err)
	}
	var page2 pageResult
	if err := json.Unmarshal(compactResult(out2.Data), &page2); err != nil {
		t.Fatal(err)
	}
	if len(page2.Items) != 2 || page2.Items[0].Index != 1 || page2.Items[1].Index != 2 || page2.Next != "" {
		t.Fatalf("expected resume from index 1..2 with empty next, got %+v", page2)
	}

	// Case 2: item 0 itself exhausts the page budget -> still make forward
	// progress by returning item 0, do not run item 1 on the expired context.
	firstCalls := 0
	call.Run = func(runCtx context.Context, _ automation.Request, _ func() error) automation.Response {
		firstCalls++
		if firstCalls == 1 {
			<-runCtx.Done()
			return automation.Response{Error: automation.Fail("wait_timeout", "first item timed out")}
		}
		return automation.Response{Data: map[string]bool{"ok": true}}
	}
	out3, err := a.automationMultiRead(t.Context(), call, automation.MultiRead{Items: v.Items[:2]})
	if err != nil {
		t.Fatal(err)
	}
	var page3 pageResult
	if err := json.Unmarshal(compactResult(out3.Data), &page3); err != nil {
		t.Fatal(err)
	}
	if firstCalls != 1 || len(page3.Items) != 1 || page3.Items[0].Index != 0 || page3.Items[0].Response.Error == nil || page3.Next == "" {
		t.Fatalf("expected forward progress on item 0 without poisoning item 1, calls=%d page=%+v", firstCalls, page3)
	}
}

func TestDiagnosticAdmissionSurvivesLostJournalFinish(t *testing.T) {
	f := &fakeExecutor{}
	n := newNode(t, f)
	a := n.app
	p, token := grantTestAutomation(t, a, []string{"read", "execute"}, map[string][]string{"node": {"*"}})
	id := operations.NewID(time.Now())
	args := automation.Empty{}
	identity := operations.Identity{Actor: p.ID, Node: a.Config.Get().NodeID, ID: id, Name: "diagnostics_run", Digest: operations.Hash(args), Target: a.Config.Get().NodeID}
	if _, _, err := a.Store.Begin(identity, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.startProbe(&identity, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	await(t, "diagnostic finished", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return !a.probeRunning })
	reply := testAutomationCall(a, token, "diagnostics_run", id, args)
	if reply.Error != nil || !reply.Receipt.Accepted || f.probes.Load() != 1 {
		t.Fatal(reply, f.probes.Load())
	}
	reply = testAutomationCall(a, token, "diagnostics_inspect", "", map[string]string{"operation_id": id})
	if reply.Error != nil {
		t.Fatal(reply)
	}
	// Inspection and repeated discovery are never model calls.
	for range 3 {
		testAutomationCall(a, token, "capabilities", "", automation.Empty{})
	}
	if f.probes.Load() != 1 {
		t.Fatal("query ran model")
	}
	_ = context.Background()
}
