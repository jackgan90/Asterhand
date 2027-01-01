package app

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/workers"
)

// Keep a running turn open until a test completes it or a real cancel reaches the adapter.
type harnessTurnAdapter struct {
	stubWorkerAdapter
	events chan func(workers.AdapterEvent)
	done   chan workers.TurnOutcome
}

func (a *harnessTurnAdapter) StartTurn(_ context.Context, _ workers.ThreadHandle, _ workers.TurnStartSpec, emit func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
	a.events <- emit
	return "native", a.done, nil
}

func (a *harnessTurnAdapter) InterruptTurn(context.Context, workers.ThreadHandle, string) error {
	a.done <- workers.TurnOutcome{State: workers.TurnCancelled}
	return nil
}

func startHarnessTurn(t *testing.T, adapter workers.Adapter) (*App, string, func(...string)) {
	t.Helper()
	n, ws, _ := setupM1WorkerNode(t, adapter)
	a := n.app
	worker, err := a.Workers.Create(t.Context(), workers.CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	expect := observeManagementChanges(t, a)
	turn, err := a.Workers.Send(t.Context(), workers.SendInput{WorkerID: worker.ID, Prompt: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return a, turn.ID, expect
}

func postTurnAction(t *testing.T, a *App, path, action, id string) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(compactResult(map[string]string{"action": action, "turn_id": id})))
	if path == "/api/workers/action" {
		a.workersAPI(rec, req)
	} else {
		a.harnessesAPI(rec, req)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", path, action, rec.Code, rec.Body)
	}
}

func checkHarnessTurns(t *testing.T, a *App, id, state string) {
	t.Helper()
	status := domainResult(t, a, "harnesses.status", struct{}{}).(map[string]any)
	turns := status["active_turns"].([]workers.Turn)
	if state == "" {
		if len(turns) != 0 {
			t.Fatalf("finished turn remains in harnesses.status: %s", turns[0].State)
		}
		return
	}
	if len(turns) != 1 || turns[0].ID != id || turns[0].State != state {
		t.Fatalf("expected one %s turn", state)
	}
}

func TestManagementHarnessTurnLifecycle(t *testing.T) {
	for _, action := range []string{"complete", "/api/harnesses/turn-action", "/api/workers/action"} {
		t.Run(action, func(t *testing.T) {
			adapter := &harnessTurnAdapter{events: make(chan func(workers.AdapterEvent), 1), done: make(chan workers.TurnOutcome, 1)}
			a, id, expect := startHarnessTurn(t, adapter)
			emit := approvalEvent(t, adapter.events, "waiting for turn adapter")
			expect("harnesses")
			checkHarnessTurns(t, a, id, workers.TurnRunning)
			_, before := a.refreshSnapshot()
			emit(workers.AdapterEvent{Kind: "progress", Summary: "one"})
			emit(workers.AdapterEvent{Kind: "progress", Summary: "two"})
			_, after := a.refreshSnapshot()
			if after["harnesses"] != before["harnesses"] {
				t.Fatal("progress triggered a harness probe")
			}
			if action == "complete" {
				adapter.done <- workers.TurnOutcome{State: workers.TurnCompleted}
			} else {
				postTurnAction(t, a, action, "cancel", id)
			}
			expect("harnesses")
			checkHarnessTurns(t, a, id, "")
		})
	}
}

func TestManagementHarnessTurnReconcileAndResolve(t *testing.T) {
	adapter := &stubWorkerAdapter{startFn: func(context.Context, workers.ThreadHandle, workers.TurnStartSpec, func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
		return "", nil, errors.New("lost acknowledgement")
	}}
	a, id, expect := startHarnessTurn(t, adapter)
	expect("harnesses")
	checkHarnessTurns(t, a, id, workers.TurnReconcile)
	postTurnAction(t, a, "/api/harnesses/turn-action", "reconcile", id)
	expect("harnesses")
	checkHarnessTurns(t, a, id, workers.TurnReconcile)
	postTurnAction(t, a, "/api/workers/action", "resolve", id)
	expect("harnesses")
	checkHarnessTurns(t, a, id, "")
}
