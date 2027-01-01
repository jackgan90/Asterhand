package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/notifications"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func TestManagementWorkersDirectoryAndIndependentApprovalBudget(t *testing.T) {
	n, ws, _ := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	const count = 50
	role := strings.Repeat("X", 67<<10)
	ids := map[string]bool{}
	for i := range count {
		item, err := a.Workers.Create(t.Context(), workers.CreateInput{
			OperationID: operations.NewID(time.Now()), HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
			Alias: fmt.Sprintf("worker-%02d", i), RoleHint: role, AccessMode: harnesses.AccessReadOnly,
		})
		if err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
		ids[item.ID] = true
	}
	full, err := a.Workers.List("", "", false, count)
	if err != nil || len(full) != count || serializedJSONBytes(full) <= ipc.MaxMessageBytes {
		t.Fatalf("fixture count=%d: %v", len(full), err)
	}
	var cursor string
	pages := 0
	for {
		page := domainResult(t, a, "workers.list", workerPageQuery{Cursor: cursor, Limit: 200}).(workerPage[workers.Worker])
		if serializedJSONBytes(page) > workerDirectoryBytes || len(page.Items) == 0 {
			t.Fatal("invalid page size", len(page.Items))
		}
		for _, item := range page.Items {
			if item.RoleHint != "" || !ids[item.ID] {
				t.Fatal("unexpected role or duplicate worker", item.ID)
			}
			delete(ids, item.ID)
		}
		pages++
		if !page.HasMore {
			break
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			t.Fatal("missing or repeated cursor")
		}
		cursor = page.NextCursor
	}
	if len(ids) != 0 || pages < 2 {
		t.Fatalf("missing %d workers, pages=%d", len(ids), pages)
	}
	detail := domainResult(t, a, "workers.get", workerDetailQuery{WorkerID: full[0].ID}).(map[string]any)
	if detail["worker"].(workers.Worker).RoleHint != role {
		t.Fatal("worker detail lost role hint")
	}
	pending := domainResult(t, a, "workers.interactions_list", workerPageQuery{}).(workerPage[webInteractionView])
	if len(pending.Items) != 0 || pending.HasMore {
		t.Fatal("unexpected pending interactions")
	}
	for _, query := range []string{"?page=1&limit=1", "?interactions=1"} {
		rec := httptest.NewRecorder()
		a.workersAPI(rec, httptest.NewRequest("GET", "/api/workers/list"+query, nil))
		var body map[string]any
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body["items"] == nil || body["interactions"] != nil || rec.Body.Len() > workerDirectoryBytes {
			t.Fatalf("browser %s: status=%d size=%d", query, rec.Code, rec.Body.Len())
		}
	}
	batch := humanItemBatch[workerCloseItem]{Items: []workerCloseItem{{WorkerID: full[0].ID, Operation: operations.NewID(time.Now())}}}
	for range 2 {
		out := domainResult(t, a, "workers.close_batch", batch).(map[string]any)
		r := out["results"].([]automation.Response)[0]
		if r.Error != nil || r.Receipt == nil || r.Receipt.State != "completed" || r.Receipt.Actor != automation.ManagementActor {
			t.Fatal(r.Error, r.Receipt)
		}
	}
	if _, err := managementDomainCall(t, a, "workers.list", workerPageQuery{Cursor: cursor}); err == nil {
		t.Fatal("closed worker did not invalidate the cursor")
	}
}

func TestManagementInteractionsPagePreservesFullApprovalScope(t *testing.T) {
	items := make([]webInteractionView, 90)
	command := strings.Repeat("x", 31<<10)
	for i := range items {
		items[i] = webInteractionView{
			InteractionView:  workers.InteractionView{RequestID: fmt.Sprint(i), Kind: workers.InteractionApproval, Command: command},
			NetworkRequested: true, WritePaths: []string{"project"},
		}
	}
	if serializedJSONBytes(items) <= ipc.MaxMessageBytes {
		t.Fatal("fixture too small")
	}
	query := workerPageQuery{Limit: 200}
	received := 0
	for {
		page, err := interactionPage(items, "stable", query)
		if err != nil || len(page.Items) == 0 || serializedJSONBytes(page) >= ipc.MaxMessageBytes {
			t.Fatal("oversized queue", err)
		}
		for _, item := range page.Items {
			if item.RequestID != fmt.Sprint(received) || item.Command != command || !item.NetworkRequested || len(item.WritePaths) != 1 {
				t.Fatal("truncated approval", received)
			}
			received++
		}
		if !page.HasMore {
			break
		}
		query.Cursor = page.NextCursor
	}
	if received != len(items) || query.Cursor == "" {
		t.Fatal("missed approvals", received)
	}
	if _, err := interactionPage(items, "changed", query); err == nil {
		t.Fatal("stale approval cursor accepted")
	}
}

type managementApprovalPresenter struct {
	snapshots chan notifications.Snapshot
	events    chan notifications.Event
}

func (p *managementApprovalPresenter) Apply(ctx context.Context, s notifications.Snapshot) error {
	select {
	case p.snapshots <- s:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *managementApprovalPresenter) Events() <-chan notifications.Event { return p.events }
func (p *managementApprovalPresenter) Close() error                       { return nil }

func approvalEvent[T any](t *testing.T, ch <-chan T, stage string) T {
	t.Helper()
	select {
	case event := <-ch:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal(stage)
	}
	var zero T
	return zero
}

func TestManagementAndPopupShareOneApproval(t *testing.T) {
	for _, first := range []string{"management", "popup"} {
		t.Run(first, func(t *testing.T) { checkManagementAndPopupApproval(t, first) })
	}
}

func approvalAdapter(t *testing.T, resolved chan<- workers.InteractionDecision) *stubWorkerAdapter {
	t.Helper()
	return &stubWorkerAdapter{
		startFn: func(_ context.Context, _ workers.ThreadHandle, spec workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
			done := make(chan workers.TurnOutcome, 1)
			go func() {
				decision, _ := spec.OnInteraction(t.Context(), workers.InteractionRequest{
					Kind: workers.InteractionApproval, ToolName: "permissions", Summary: "Run tests", Command: "go test ./...",
					WritePaths: []string{"out"}, NetworkRequested: true,
				})
				resolved <- decision
				done <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "nt-approval"}
			}()
			return "nt-approval", done, nil
		},
	}
}

func checkManagementAndPopupApproval(t *testing.T, first string) {
	t.Helper()
	resolved := make(chan workers.InteractionDecision, 1)
	n, ws, _ := setupM1WorkerNode(t, approvalAdapter(t, resolved))
	a := n.app
	presenter := &managementApprovalPresenter{snapshots: make(chan notifications.Snapshot, 8), events: make(chan notifications.Event, 1)}
	bridge := &App{Workers: a.Workers, Notifications: notifications.New(presenter, nil)}
	defer bridge.Notifications.Close()
	bridge.wireWorkerNotifications()
	defer a.Workers.SetInteractionDetailsObserver(nil)
	popupHandled := make(chan struct{})
	bridge.Notifications.SetWorkerActionHandler(func(act notifications.WorkerActionEvent) {
		bridge.handleWorkerNotification(act)
		close(popupHandled)
	})
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, AllowWorkspaceWrite: new(true)}); err != nil {
		t.Fatal(err)
	}
	w, err := a.Workers.Create(t.Context(), workers.CreateInput{
		OperationID: operations.NewID(time.Now()), HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
		Alias: "approval", AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: workers.ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := a.Workers.Send(t.Context(), workers.SendInput{OperationID: operations.NewID(time.Now()), WorkerID: w.ID, Prompt: "run tests"})
	if err != nil {
		t.Fatal(err)
	}
	snap := approvalEvent(t, presenter.snapshots, "waiting for popup")
	queue := domainResult(t, a, "workers.interactions_list", workerPageQuery{}).(workerPage[webInteractionView])
	if len(snap.Interactions) != 1 || len(queue.Items) != 1 || snap.Interactions[0].RequestID != queue.Items[0].RequestID || len(queue.Items[0].WritePaths) != 1 {
		t.Fatalf("popup=%d queue=%d", len(snap.Interactions), len(queue.Items))
	}
	id := queue.Items[0].RequestID
	popup := func() {
		presenter.events <- notifications.Event{Kind: "worker_action", WorkerAction: &notifications.WorkerActionEvent{RequestID: id, Decision: workers.DecisionDeny}}
		approvalEvent(t, popupHandled, "waiting for popup decision")
	}
	desktop := func() error {
		_, err := managementDomainCall(t, a, "workers.interaction_decide", workerDecisionRequest{RequestID: id, Decision: workers.DecisionAllowOnce})
		return err
	}
	want := workers.DecisionAllowOnce
	if first == "popup" {
		popup()
		want = workers.DecisionDeny
		if desktop() == nil {
			t.Fatal("desktop granted after popup denial")
		}
	} else {
		if err := desktop(); err != nil {
			t.Fatal(err)
		}
		popup()
	}
	if got := approvalEvent(t, resolved, "waiting for adapter decision"); got.Decision != want {
		t.Fatalf("adapter got %s, want %s", got.Decision, want)
	}
	if len(a.Workers.ListAllPendingInteractions()) != 0 || desktop() == nil {
		t.Fatal("approval was still actionable")
	}
	if next := approvalEvent(t, presenter.snapshots, "waiting for popup dismissal"); len(next.Interactions) != 0 {
		t.Fatal("popup kept the resolved interaction")
	}
	domainResult(t, a, "workers.turns", map[string]string{"worker_id": w.ID})
	domainResult(t, a, "workers.logs", workerLogQuery{TurnID: turn.ID})
	page := domainResult(t, a, "workers.result", workerTextQuery{TurnID: turn.ID, Part: "prompt", MaxBytes: 3}).(workers.ResultPage)
	if page.Text != "run" || page.NextCursor != "3" {
		t.Fatal("unexpected prompt page", page)
	}
}
