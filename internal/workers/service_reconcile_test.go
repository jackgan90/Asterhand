package workers

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestCorrelationReconciliationRepeatedPromptAndRevokedProtection(t *testing.T) {
	call := 0
	var nativeHistory []NativeTurnRecord
	var histMu sync.Mutex
	fa := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			call++
			if call == 1 {
				rec := NativeTurnRecord{
					NativeTurnID: "native_1",
					Status:       TurnCompleted,
					Items: []NativeItem{
						{ItemID: "u1", Type: "userMessage", ClientID: spec.ClientCorrelationID},
						{ItemID: "a1", Type: "agentMessage", Phase: "final_answer", Text: "First review answer"},
					},
				}
				histMu.Lock()
				nativeHistory = append(nativeHistory, rec)
				histMu.Unlock()
				ch := make(chan TurnOutcome, 1)
				ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: "native_1", Items: rec.Items}
				return "native_1", ch, nil
			}
			// Second turn with IDENTICAL prompt: receipt lost before returning!
			return "", nil, errors.New("broken pipe before turn/start reply")
		},
		inspectFn: func(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
			histMu.Lock()
			defer histMu.Unlock()
			return append([]NativeTurnRecord(nil), nativeHistory...), nil
		},
	}
	svc, _, ws := setupTestService(t, fa)
	w, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "corr-rev"})
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1 succeeds.
	t1, err := svc.Send(context.Background(), SendInput{OperationID: "op_t1", WorkerID: w.ID, Prompt: "identical prompt"})
	if err != nil {
		t.Fatal(err)
	}
	r1, _, _, _ := svc.Wait(context.Background(), t1.ID, ws.ID, 5*time.Second)
	if r1.State != TurnCompleted {
		t.Fatalf("expected t1 completed, got %s", r1.State)
	}

	// Turn 2 with identical prompt loses turn/start receipt -> enters reconciliation_required.
	t2, err := svc.Send(context.Background(), SendInput{OperationID: "op_t2", WorkerID: w.ID, Prompt: "identical prompt"})
	if err != nil {
		t.Fatal(err)
	}
	r2, _, _, _ := svc.Wait(context.Background(), t2.ID, ws.ID, 5*time.Second)
	if r2.State != TurnReconcile || r2.AnswerAvailable {
		t.Fatalf("expected t2 reconciliation_required with no answer, got %+v", r2)
	}

	// Reconcile when native history only has turn 1 -> MUST NOT match turn 1 despite identical prompt!
	rec1, err := svc.ReconcileTurn(context.Background(), t2.ID)
	if err != nil || rec1.State != TurnReconcile {
		t.Fatalf("must stay reconciliation_required without unique client_correlation_id match, got %+v err=%v", rec1, err)
	}

	// Now suppose native history DOES contain unique client_correlation_id for t2 -> recovers completed!
	histMu.Lock()
	nativeHistory = append(nativeHistory, NativeTurnRecord{
		NativeTurnID: "native_2",
		Status:       TurnCompleted,
		Items: []NativeItem{
			{ItemID: "u2", Type: "userMessage", ClientID: t2.ClientCorrelationID},
			{ItemID: "a2", Type: "agentMessage", Phase: "final_answer", Text: "Second review answer"},
		},
	})
	histMu.Unlock()
	rec2, err := svc.ReconcileTurn(context.Background(), t2.ID)
	if err != nil || rec2.State != TurnCompleted || !rec2.AnswerAvailable || rec2.NativeTurnID != "native_2" {
		t.Fatalf("expected exact correlation recovery to completed, got %+v err=%v", rec2, err)
	}
	page, err := svc.ReadResult(t2.ID, ws.ID, 0, 1024)
	if err != nil || page.Text != "Second review answer" {
		t.Fatalf("unexpected recovered text: %+v err=%v", page, err)
	}

	// Contrast case: reconciliation_required turn with revocation_requested persisted MUST NEVER promote to completed!
	t3 := Turn{
		ID:                  "turn_rev_rec",
		WorkerID:            w.ID,
		WorkspaceID:         ws.ID,
		HarnessID:           harnesses.HarnessCodex,
		SessionEpoch:        1,
		OperationID:         "op_t3",
		ClientCorrelationID: "corr_turn_rev_rec",
		State:               TurnReconcile,
		RevocationRequested: true,
		RevocationReason:    "workspace revoked",
		StartedAt:           time.Now().UTC(),
		UpdatedAt:           time.Now().UTC(),
	}
	if err := svc.store.SaveTurn(t3); err != nil {
		t.Fatal(err)
	}
	histMu.Lock()
	nativeHistory = append(nativeHistory, NativeTurnRecord{
		NativeTurnID: "native_3",
		Status:       TurnCompleted,
		Items: []NativeItem{
			{ItemID: "u3", Type: "userMessage", ClientID: t3.ClientCorrelationID},
			{ItemID: "a3", Type: "agentMessage", Phase: "final_answer", Text: "Should not be published"},
		},
	})
	histMu.Unlock()
	rec3, err := svc.ReconcileTurn(context.Background(), t3.ID)
	if err != nil || rec3.State != TurnCancelledRevoked || rec3.AnswerAvailable || rec3.NativeTurnID != "native_3" {
		t.Fatalf("revoked turn must only record audit native_turn_id and never promote to completed: %+v err=%v", rec3, err)
	}
}

func TestReconcilePanelTurnEmptyPhasePersistsAnswerItemIDs(t *testing.T) {
	var nativeHistory []NativeTurnRecord
	var histMu sync.Mutex
	fa := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			return "", nil, errors.New("pipe closed before turn/start ack")
		},
		inspectFn: func(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
			histMu.Lock()
			defer histMu.Unlock()
			return append([]NativeTurnRecord(nil), nativeHistory...), nil
		},
	}
	svc, _, ws := setupTestService(t, fa)
	w, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "panel-rec"})
	if err != nil {
		t.Fatal(err)
	}
	trn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_panel_rec",
		WorkerID:    w.ID,
		CallerID:    harnesses.HarnessAntigravity,
		PanelThread: "th-rec-empty-phase",
		Prompt:      "reconcile empty phase",
	})
	if err != nil {
		t.Fatal(err)
	}
	waiting, _, _, _ := svc.Wait(context.Background(), trn.ID, ws.ID, 5*time.Second)
	if waiting.State != TurnReconcile {
		t.Fatalf("expected reconciliation_required, got %s", waiting.State)
	}
	histMu.Lock()
	nativeHistory = append(nativeHistory, NativeTurnRecord{
		NativeTurnID: "native_rec_empty",
		Status:       TurnCompleted,
		Items: []NativeItem{
			{ItemID: "u_rec", Type: "userMessage", ClientID: trn.ClientCorrelationID},
			{ItemID: "c_rec", Type: "agentMessage", Phase: "commentary", Text: "working"},
			{ItemID: "ans_empty_phase", Type: "agentMessage", Phase: "", Text: "Recovered answer"},
		},
	})
	histMu.Unlock()
	rec, err := svc.ReconcileTurn(context.Background(), trn.ID)
	if err != nil || rec.State != TurnCompleted || !rec.AnswerAvailable {
		t.Fatalf("reconcile failed: %+v err=%v", rec, err)
	}
	loaded, err := svc.PanelTurn("th-rec-empty-phase", trn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ids := loaded.PanelAnswerItemIDs(); len(ids) != 1 || ids[0] != "ans_empty_phase" {
		t.Fatalf("expected reconciled answer_item_ids=[ans_empty_phase], got %v", ids)
	}
}
