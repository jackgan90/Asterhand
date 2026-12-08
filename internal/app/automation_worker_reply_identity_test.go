package app

import (
	"context"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func TestAutomationWorkerReplyOperationIDIsScopedToCaller(t *testing.T) {
	adapter := &stubWorkerAdapter{
		startFn: func(_ context.Context, _ workers.ThreadHandle, spec workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
			done := make(chan workers.TurnOutcome, 1)
			go func() {
				_, _ = spec.OnInteraction(context.Background(), workers.InteractionRequest{
					Kind: workers.InteractionInput, Questions: []workers.InteractionQuestion{{ID: "fixture", Question: "Continue?"}},
				})
				done <- workers.TurnOutcome{State: workers.TurnCancelled}
			}()
			return "fixture-turn", done, nil
		},
	}
	n, ws, _ := setupM1WorkerNode(t, adapter)
	a := n.app
	a.Workers.SetBudgets(workers.Budgets{InputCallerGrace: 15 * time.Second})
	worker, err := a.Workers.Create(context.Background(), workers.CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := a.Workers.Send(context.Background(), workers.SendInput{WorkerID: worker.ID, Prompt: "Ask a question"})
	if err != nil {
		t.Fatal(err)
	}
	var requestID string
	await(t, "pending worker question", func() bool {
		pending := a.Workers.ListAllPendingInteractions()
		if len(pending) != 1 {
			return false
		}
		requestID = pending[0].RequestID
		return true
	})
	roles, scopes := []string{"execute"}, map[string][]string{"workers": {turn.ID}}
	_, first := grantTestAutomation(t, a, roles, scopes)
	_, second := grantTestAutomation(t, a, roles, scopes)
	id := operations.NewID(time.Now())
	for i, token := range []string{first, second, second} {
		reply := testAutomationCall(a, token, "workers_reply", id, map[string]any{
			"turn_id": turn.ID, "request_id": requestID, "workspace_id": ws.ID, "defer_seconds": 60,
		})
		if reply.Error != nil {
			t.Fatal(reply.Error)
		}
		pending := a.Workers.ListAllPendingInteractions()
		if len(pending) != 1 || pending[0].DeferCount != min(i+1, 2) {
			t.Fatalf("caller request %d: %+v", i, pending)
		}
	}
}
