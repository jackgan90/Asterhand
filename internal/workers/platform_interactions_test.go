package workers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestPlatformWaitAndReplyApprovalBoundary(t *testing.T) {
	decisions := make(chan InteractionDecision, 2)
	adapter := &interactiveFakeAdapter{harnessID: harnesses.HarnessCodex, run: func(ctx context.Context, spec TurnStartSpec, _ func(AdapterEvent)) TurnOutcome {
		input, _ := spec.OnInteraction(ctx, InteractionRequest{Kind: InteractionInput, Questions: []InteractionQuestion{{ID: "chat-q", Question: "Which branch?"}}})
		decisions <- input
		approval, _ := spec.OnInteraction(ctx, InteractionRequest{Kind: InteractionApproval, ToolName: "Bash", Command: "mkdir output"})
		decisions <- approval
		return TurnOutcome{State: TurnCompleted}
	}}
	svc, root := setupInteractiveTestService(t, harnesses.HarnessCodex, adapter)
	svc.budgets.InputCallerGrace = 5 * time.Second
	w, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: root,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{WorkerID: w.ID, Prompt: "Ask then request approval"})
	if err != nil {
		t.Fatal(err)
	}
	pending := awaitPlatformWorkerInteraction(t, svc, turn.ID, TurnWaitingInput)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.WaitSnapshot(cancelled, turn.ID, "", WaitOptions{ReturnOnCancel: true}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	fresh, _ := svc.GetTurn(turn.ID, "")
	if fresh.PendingInteraction.ClaimedByCaller {
		t.Fatal("cancelled wait claimed the question")
	}
	in := ReplyInput{TurnID: turn.ID, RequestID: pending.RequestID, OperationID: "chat_defer", Actor: "assistant:chat", RejectWaitingApproval: true, DeferSeconds: 30}
	first, err := svc.ReplyTurnWithReceipt(in)
	if err != nil || !first.Deferred {
		t.Fatalf("%+v %v", first, err)
	}
	second, err := svc.ReplyTurnWithReceipt(in)
	if err != nil || !second.EscalateAt.Equal(*first.EscalateAt) || second.Turn.PendingInteraction.DeferCount != 1 {
		t.Fatalf("%+v %v", second, err)
	}
	in.OperationID, in.DeferSeconds, in.Text = "chat_answer", 0, "fixture"
	if _, err := svc.ReplyTurnWithReceipt(in); err != nil {
		t.Fatal(err)
	}
	if decision := <-decisions; decision.Actor != "assistant:chat" || decision.Text != "fixture" {
		t.Fatal(decision)
	}
	approval := awaitPlatformWorkerInteraction(t, svc, turn.ID, TurnWaitingApproval)
	ctx, stop := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer stop()
	wait, err := svc.WaitSnapshot(ctx, turn.ID, "", WaitOptions{WakeOnApproval: true, ReturnOnCancel: true, WaitDuration: 10 * time.Second})
	if err != nil || wait.Turn.State != TurnWaitingApproval {
		t.Fatalf("%+v %v", wait, err)
	}
	if _, err := svc.ReplyTurnWithReceipt(in); automation.PublicError(err).Code != "human_approval_pending" {
		t.Fatal(err)
	}
	if _, err := svc.Cancel(context.Background(), turn.ID, "", CancelOptions{RejectWaitingApproval: true}); automation.PublicError(err).Code != "human_approval_pending" {
		t.Fatal(err)
	}
	if _, err := svc.DecideInteractionHuman(approval.RequestID, InteractionDecision{Decision: DecisionDeny}); err != nil {
		t.Fatal(err)
	}
	if decision := <-decisions; decision.Actor != "human" || decision.Decision != DecisionDeny {
		t.Fatal(decision)
	}
}

func awaitPlatformWorkerInteraction(t *testing.T, s *Service, id, state string) InteractionView {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		turn, err := s.GetTurn(id, "")
		if err == nil && turn.State == state && turn.PendingInteraction != nil {
			return *turn.PendingInteraction
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("turn %s did not reach %s", id, state)
	return InteractionView{}
}
