package workers

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type steerableFakeAdapter struct {
	interactiveFakeAdapter
	mu      sync.Mutex
	steered []string
	onSteer func(text string)
}

func (a *steerableFakeAdapter) SteerTurn(_ context.Context, _ ThreadHandle, _ string, text string) error {
	a.mu.Lock()
	a.steered = append(a.steered, text)
	fn := a.onSteer
	a.mu.Unlock()
	if fn != nil {
		fn(text)
	}
	return nil
}

func TestSteerTurnAndCommentaryWake(t *testing.T) {
	steerReceived := make(chan string, 1)
	finishGate := make(chan struct{})
	adapter := &steerableFakeAdapter{
		interactiveFakeAdapter: interactiveFakeAdapter{
			harnessID: harnesses.HarnessCodex,
			run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
				it1 := NativeItem{ItemID: "c1", Type: "agentMessage", Phase: "commentary", Text: "Found race in interactions.go"}
				onEvent(AdapterEvent{Kind: "commentary", ItemID: "c1", Phase: "commentary", Summary: it1.Text, Item: &it1})
				steeredText := <-steerReceived
				it2 := NativeItem{ItemID: "c2", Type: "agentMessage", Phase: "commentary", Text: "Incorporated steer: " + steeredText}
				onEvent(AdapterEvent{Kind: "commentary", ItemID: "c2", Phase: "commentary", Summary: it2.Text, Item: &it2})
				<-finishGate
				// Simulate Claude emitting final text also as a commentary event right before completion;
				// finalizeTurn must deduplicate the trailing entry matching final_answer!
				dupFinal := NativeItem{ItemID: "f1", Type: "agentMessage", Phase: "commentary", Text: "REVIEW_DONE"}
				onEvent(AdapterEvent{Kind: "commentary", ItemID: "f1", Phase: "commentary", Summary: dupFinal.Text, Item: &dupFinal})
				return TurnOutcome{
					State: TurnCompleted,
					Items: []NativeItem{it1, it2, {ItemID: "f1", Type: "agentMessage", Phase: "final_answer", Text: "REVIEW_DONE"}},
				}
			},
		},
		onSteer: func(text string) { steerReceived <- text },
	}

	svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, adapter)
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_st_c1", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_st_s1", WorkerID: w.ID, Prompt: "review repo",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait with wake_on_commentary=true must wake immediately on commentary #1.
	t1, _, _, comms1, err := svc.WaitWithOptions(context.Background(), turn.ID, "", WaitOptions{
		WaitDuration:     5 * time.Second,
		WakeOnCommentary: true,
	})
	if err != nil || t1.State != TurnRunning || len(comms1) != 1 || comms1[0].Seq != 1 || !strings.Contains(comms1[0].Text, "Found race") {
		t.Fatalf("expected immediate wake on commentary #1, got state=%s comms=%+v err=%v", t1.State, comms1, err)
	}

	// Inject mid-turn steer message.
	if _, err := svc.SteerTurn(context.Background(), SteerInput{
		TurnID: turn.ID, Text: "also check workers_api.go",
	}); err != nil {
		t.Fatalf("SteerTurn failed: %v", err)
	}

	// Wait with after_commentary_seq=1 and wake_on_commentary=true wakes on commentary #2 only.
	t2, _, _, comms2, err := svc.WaitWithOptions(context.Background(), turn.ID, "", WaitOptions{
		WaitDuration:       5 * time.Second,
		AfterCommentarySeq: 1,
		WakeOnCommentary:   true,
	})
	if err != nil || t2.State != TurnRunning || len(comms2) != 1 || comms2[0].Seq != 2 || !strings.Contains(comms2[0].Text, "also check workers_api.go") {
		t.Fatalf("expected incremental commentary #2, got state=%s comms=%+v err=%v", t2.State, comms2, err)
	}

	close(finishGate)
	doneT, preview, _, doneComms, err := svc.WaitWithOptions(context.Background(), turn.ID, "", WaitOptions{WaitDuration: 3 * time.Second})
	if err != nil || doneT.State != TurnCompleted || preview != "REVIEW_DONE" {
		t.Fatalf("expected completed REVIEW_DONE, got state=%s preview=%q err=%v", doneT.State, preview, err)
	}
	for _, c := range doneComms {
		if c.Text == "REVIEW_DONE" {
			t.Fatalf("expected duplicate trailing commentary matching final_answer to be deduplicated, got %+v", doneComms)
		}
	}
	// Steering a completed turn returns turn_not_running.
	if _, err := svc.SteerTurn(context.Background(), SteerInput{TurnID: turn.ID, Text: "too late"}); err == nil {
		t.Fatalf("expected error steering completed turn")
	}

	// Non-steerable adapter (DeepSeek) returns unsupported_steer without cancelling turn.
	dsGate := make(chan struct{})
	dsAdapter := &interactiveFakeAdapter{
		harnessID: harnesses.HarnessDeepSeek,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			<-dsGate
			return TurnOutcome{State: TurnCompleted, Items: []NativeItem{{ItemID: "d1", Type: "agentMessage", Phase: "final_answer", Text: "DS_OK"}}}
		},
	}
	svcDS, wsDS := setupInteractiveTestService(t, harnesses.HarnessDeepSeek, dsAdapter)
	wDS, err := svcDS.Create(context.Background(), CreateInput{
		OperationID: "op_ds_c1", HarnessID: harnesses.HarnessDeepSeek, WorkspaceRoot: wsDS,
		AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	tDS, err := svcDS.Send(context.Background(), SendInput{OperationID: "op_ds_s1", WorkerID: wDS.ID, Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	// Wait briefly for turn to reach running state.
	for i := 0; i < 40; i++ {
		if cur, _ := svcDS.GetTurn(tDS.ID, ""); cur.State == TurnRunning {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	_, err = svcDS.SteerTurn(context.Background(), SteerInput{TurnID: tDS.ID, Text: "try steer"})
	if err == nil || !strings.Contains(err.Error(), "does not support mid-turn steering") {
		t.Fatalf("expected unsupported_steer error for DeepSeek, got %v", err)
	}
	close(dsGate)
	doneDS, _, _, err := svcDS.Wait(context.Background(), tDS.ID, "", 3*time.Second)
	if err != nil || doneDS.State != TurnCompleted {
		t.Fatalf("unsupported steer must NOT cancel running DeepSeek turn, got %s err=%v", doneDS.State, err)
	}
}
