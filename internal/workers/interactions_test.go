package workers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type interactiveFakeAdapter struct {
	harnessID string
	run       func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome
}

func (f *interactiveFakeAdapter) HarnessID() string { return f.harnessID }
func (f *interactiveFakeAdapter) OpenThread(_ context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
	return ThreadHandle{Key: spec.WorkerID + ":th1", NativeSessionID: "th1"}, nil
}
func (f *interactiveFakeAdapter) StartTurn(_ context.Context, _ ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
	ch := make(chan TurnOutcome, 1)
	go func() {
		ch <- f.run(context.Background(), spec, onEvent)
		close(ch)
	}()
	return "nt_1", ch, nil
}
func (f *interactiveFakeAdapter) InterruptTurn(_ context.Context, _ ThreadHandle, _ string) error {
	return nil
}
func (f *interactiveFakeAdapter) ForceKill(_ ThreadHandle) error { return nil }
func (f *interactiveFakeAdapter) InspectThreadTurns(_ context.Context, _ ThreadHandle) ([]NativeTurnRecord, error) {
	return nil, nil
}
func (f *interactiveFakeAdapter) CloseThread(_ ThreadHandle) error { return nil }

func setupInteractiveTestService(t *testing.T, harnessID string, adapter Adapter) (*Service, string) {
	t.Helper()
	home := t.TempDir()
	ws := t.TempDir()
	hs, err := harnesses.Open(home, "")
	if err != nil {
		t.Fatal(err)
	}
	fakeExe := filepath.Join(t.TempDir(), "fake.exe")
	if err := os.WriteFile(fakeExe, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnessID,
		ManualPath:          &fakeExe,
		CollabWorkerEnabled: boolPtr(true),
		AllowWorkspaceWrite: boolPtr(true),
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(home, hs, adapter)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	return svc, ws
}

func boolPtr(v bool) *bool { return &v }

func approvalFlowAdapter(decisions chan<- []string) *interactiveFakeAdapter {
	return &interactiveFakeAdapter{
		harnessID: harnesses.HarnessCodex,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			// 1) First approval: human denies once -> turn must CONTINUE, not die.
			d1, _ := spec.OnInteraction(ctx, InteractionRequest{
				Kind: InteractionApproval, ToolName: "Bash", Command: "npm install left-pad",
			})
			// 2) Second approval: human grants allow_session -> worker becomes session_auto_approve.
			d2, _ := spec.OnInteraction(ctx, InteractionRequest{
				Kind: InteractionApproval, ToolName: "Bash", Command: "mkdir dist",
			})
			// 3) Third safe approval: auto-approved silently by policy!
			d3, _ := spec.OnInteraction(ctx, InteractionRequest{
				Kind: InteractionApproval, ToolName: "Bash", Command: "echo ok > dist/a.txt",
			})
			// 4) Fourth hard-redline approval: MUST still ask human (never auto-approved)!
			d4, _ := spec.OnInteraction(ctx, InteractionRequest{
				Kind: InteractionApproval, ToolName: "Bash", Command: "shutdown /s /t 0",
			})
			decisions <- []string{d1.Decision, d2.Decision, d3.Decision, d4.Decision}
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "i1", Type: "agentMessage", Phase: "final_answer", Text: "all handled"}},
			}
		},
	}
}

func waitForHumanApproval(t *testing.T, svc *Service, turnID string) (*runningTurn, InteractionView) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		list := svc.ListHumanInteractions()
		// A request can be visible before the adapter returns from StartTurn.
		svc.mu.Lock()
		rt := svc.activeTurns[turnID]
		started := rt != nil && !rt.execStarted.IsZero()
		svc.mu.Unlock()
		if started && len(list) == 1 && list[0].TurnID == turnID && list[0].Kind == InteractionApproval {
			return rt, list[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for pending human approval")
	return nil, InteractionView{}
}

func TestInteractionBridgeApprovalFlowsAndTimerPause(t *testing.T) {
	decisions := make(chan []string, 1)
	svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, approvalFlowAdapter(decisions))
	elapsed := useInteractionTestClock(svc)
	budgets := Budgets{
		StallTimeout:       250 * time.Millisecond,
		WallClockTimeout:   450 * time.Millisecond,
		InteractionTimeout: 5 * time.Second,
	}
	svc.SetBudgets(budgets)

	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_c1", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_s1", WorkerID: w.ID, Prompt: "do work",
	})
	if err != nil {
		t.Fatal(err)
	}

	rt, r1 := waitForHumanApproval(t, svc, turn.ID)
	elapsed.Add(int64(500 * time.Millisecond))
	if code := svc.turnTimeout(rt, budgets.WallClockTimeout); code != "" {
		t.Fatalf("timeout while approval pending: %s", code)
	}
	curTurn, err := svc.GetTurn(turn.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if curTurn.State != TurnWaitingApproval {
		t.Fatalf("expected turn to remain waiting_approval during pause, got %s (%s)", curTurn.State, curTurn.ErrorCode)
	}
	// Caller A must be strictly forbidden from approving waiting_approval.
	if _, _, err := svc.ReplyTurn(ReplyInput{TurnID: turn.ID, Text: "approve"}); err == nil {
		t.Fatalf("caller ReplyTurn must be forbidden on waiting_approval")
	}
	// Idempotent decide: first wins, second fails.
	if _, err := svc.DecideInteractionHuman(r1.RequestID, InteractionDecision{Decision: DecisionDeny}); err != nil {
		t.Fatalf("decide r1 deny failed: %v", err)
	}
	if _, err := svc.DecideInteractionHuman(r1.RequestID, InteractionDecision{Decision: DecisionAllowOnce}); err == nil {
		t.Fatalf("expected duplicate decide on same request_id to fail")
	}

	// Approval 2: allow_session.
	_, r2 := waitForHumanApproval(t, svc, turn.ID)
	if !r2.AllowSessionOK {
		t.Fatalf("expected AllowSessionOK=true for safe command")
	}
	if _, err := svc.DecideInteractionHuman(r2.RequestID, InteractionDecision{Decision: DecisionAllowSession}); err != nil {
		t.Fatalf("decide r2 allow_session failed: %v", err)
	}

	// Approval 3 is auto-approved silently, so next human prompt MUST be Approval 4 (hard redline)!
	_, r4 := waitForHumanApproval(t, svc, turn.ID)
	if !r4.HardRedline || r4.AllowSessionOK || !strings.Contains(r4.Command, "shutdown") {
		t.Fatalf("expected hard-redline prompt for shutdown, got %+v", r4)
	}
	// Attempting allow_session on hard-redline request must be forbidden.
	if _, err := svc.DecideInteractionHuman(r4.RequestID, InteractionDecision{Decision: DecisionAllowSession}); err == nil {
		t.Fatalf("expected allow_session to be rejected on hard-redline request")
	}
	if _, err := svc.DecideInteractionHuman(r4.RequestID, InteractionDecision{Decision: DecisionDeny}); err != nil {
		t.Fatalf("decide r4 deny failed: %v", err)
	}

	doneTurn, ans, _, err := svc.Wait(context.Background(), turn.ID, "", 3*time.Second)
	if err != nil || doneTurn.State != TurnCompleted || ans != "all handled" {
		t.Fatalf("unexpected final turn: state=%s code=%s ans=%q err=%v", doneTurn.State, doneTurn.ErrorCode, ans, err)
	}
	checkResumedTurnTimeouts(t, svc, rt, budgets, elapsed)
	var got []string
	select {
	case got = <-decisions:
	default:
		t.Fatal("completed turn did not publish its approval decisions")
	}
	want := []string{DecisionDeny, DecisionAllowSession, DecisionAllowOnce, DecisionDeny}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("decision[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
}

func TestInteractionBridgeUserInputCallerReplyAndAutoEscalation(t *testing.T) {
	var answers []string
	var mu sync.Mutex
	adapter := &interactiveFakeAdapter{
		harnessID: harnesses.HarnessClaudeCode,
		run: func(ctx context.Context, spec TurnStartSpec, _ func(AdapterEvent)) TurnOutcome {
			d1, _ := spec.OnInteraction(ctx, InteractionRequest{
				Kind:     InteractionInput,
				ToolName: "AskUserQuestion",
				Questions: []InteractionQuestion{{
					ID: "q_fw", Question: "Which test framework?",
					Options: []InteractionOption{{Label: "pytest"}, {Label: "unittest"}},
				}},
			})
			d2, _ := spec.OnInteraction(ctx, InteractionRequest{
				Kind:     InteractionInput,
				ToolName: "AskUserQuestion",
				Questions: []InteractionQuestion{{
					ID: "q_port", Question: "Which port should the server listen on?",
				}},
			})
			mu.Lock()
			answers = []string{d1.Text, d2.Text}
			mu.Unlock()
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "i1", Type: "agentMessage", Phase: "final_answer", Text: "done"}},
			}
		},
	}

	svc, ws := setupInteractiveTestService(t, harnesses.HarnessClaudeCode, adapter)
	svc.SetBudgets(Budgets{InputCallerGrace: 80 * time.Millisecond})

	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_ic1", HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_is1", WorkerID: w.ID, Prompt: "review",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Question 1: workers_wait wakes immediately for caller A before human grace expires.
	wt, _, _, err := svc.Wait(context.Background(), turn.ID, "", 2*time.Second)
	if err != nil || wt.State != TurnWaitingInput || wt.PendingInteraction == nil {
		t.Fatalf("expected immediate waiting_input wakeup, got state=%s pi=%+v err=%v", wt.State, wt.PendingInteraction, err)
	}
	if _, escalated, err := svc.ReplyTurn(ReplyInput{TurnID: turn.ID, Text: "pytest"}); err != nil || escalated {
		t.Fatalf("caller reply failed: escalated=%v err=%v", escalated, err)
	}

	// Question 2: caller does not answer -> auto-escalates to human after 80ms grace!
	deadline := time.Now().Add(2 * time.Second)
	var humanQ InteractionView
	for time.Now().Before(deadline) {
		list := svc.ListHumanInteractions()
		if len(list) > 0 && list[0].Kind == InteractionInput {
			humanQ = list[0]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if humanQ.RequestID == "" {
		t.Fatalf("expected second question to auto-escalate to human")
	}
	if _, err := svc.DecideInteractionHuman(humanQ.RequestID, InteractionDecision{
		Decision: DecisionAnswer, Text: "8080",
	}); err != nil {
		t.Fatalf("human answer failed: %v", err)
	}

	doneTurn, _, _, err := svc.Wait(context.Background(), turn.ID, "", 3*time.Second)
	if err != nil || doneTurn.State != TurnCompleted {
		t.Fatalf("expected completed turn, got %s err=%v", doneTurn.State, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(answers) != 2 || answers[0] != "pytest" || answers[1] != "8080" {
		t.Fatalf("unexpected delivered answers: %v", answers)
	}
}

func TestFinalizeTurnPreservesConcurrentRevokeAndStrictDenyMode(t *testing.T) {
	gate := make(chan struct{})
	adapter := &interactiveFakeAdapter{
		harnessID: harnesses.HarnessClaudeCode,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			// Simulate Claude system(init) reporting acceptEdits under strict_deny.
			onEvent(AdapterEvent{Kind: "approval_mode", Summary: ApprovalModeAskHuman})
			<-gate
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "i1", Type: "agentMessage", Phase: "final_answer", Text: "ok"}},
			}
		},
	}

	svc, ws := setupInteractiveTestService(t, harnesses.HarnessClaudeCode, adapter)
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_rev_c1", HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeStrictDeny,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Enable session_auto_approve BEFORE turn starts so turn's local Worker copy has true.
	if _, err := svc.SetSessionAutoApproveHuman(w.ID, true); err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_rev_s1", WorkerID: w.ID, Prompt: "run",
	})
	if err != nil {
		t.Fatal(err)
	}
	// While turn is running, human revokes session_auto_approve via Web UI!
	if _, err := svc.SetSessionAutoApproveHuman(w.ID, false); err != nil {
		t.Fatal(err)
	}
	close(gate)

	doneTurn, _, _, err := svc.Wait(context.Background(), turn.ID, "", 3*time.Second)
	if err != nil || doneTurn.State != TurnCompleted {
		t.Fatalf("expected completed turn, got %s err=%v", doneTurn.State, err)
	}
	after, _, err := svc.Get(w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if after.SessionAutoApprove {
		t.Fatalf("finalizeTurn clobbered concurrent session_auto_approve revoke back to true!")
	}
	if after.EffectiveApprovalMode != ApprovalModeStrictDeny {
		t.Fatalf("system(init) approval_mode overwrote strict_deny to %q!", after.EffectiveApprovalMode)
	}
}

func TestDecideAllowSessionPersistsSynchronouslyBeforeReturning(t *testing.T) {
	resumeGate := make(chan struct{})
	adapter := &interactiveFakeAdapter{
		harnessID: harnesses.HarnessCodex,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			dec, err := spec.OnInteraction(ctx, InteractionRequest{
				Kind:     InteractionApproval,
				ToolName: "commandExecution",
				Summary:  "Write file outside workspace",
				Command:  "pwsh -Command Set-Content outside.txt ok",
			})
			if err != nil || dec.Decision != DecisionAllowSession {
				return TurnOutcome{State: TurnFailed, ErrorMessage: "expected allow_session"}
			}
			<-resumeGate
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "i1", Type: "agentMessage", Phase: "final_answer", Text: "done"}},
			}
		},
	}

	svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, adapter)
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_sync_c1", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_sync_s1", WorkerID: w.ID, Prompt: "write outside",
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	var reqID string
	for time.Now().Before(deadline) {
		if list := svc.ListHumanInteractions(); len(list) > 0 {
			reqID = list[0].RequestID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatalf("expected pending approval interaction")
	}
	if _, err := svc.DecideInteractionHuman(reqID, InteractionDecision{Decision: DecisionAllowSession}); err != nil {
		t.Fatalf("DecideInteractionHuman failed: %v", err)
	}
	// Immediately after DecideInteractionHuman returns (even while turn goroutine is still blocked),
	// persisted Worker MUST already report SessionAutoApprove == true so Web UI never sees a stale false!
	gotW, _, err := svc.Get(w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !gotW.SessionAutoApprove {
		t.Fatalf("expected SessionAutoApprove to be persisted synchronously inside DecideInteractionHuman")
	}
	close(resumeGate)
	doneTurn, _, _, err := svc.Wait(context.Background(), turn.ID, "", 3*time.Second)
	if err != nil || doneTurn.State != TurnCompleted {
		t.Fatalf("expected completed turn, got %s err=%v", doneTurn.State, err)
	}
}

func TestWaitingInputTwoStageClaimDeferAndNoteEscalation(t *testing.T) {
	var mu sync.Mutex
	var answers []string
	adapter := &interactiveFakeAdapter{
		harnessID: harnesses.HarnessClaudeCode,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			// Q1: caller claims -> defers -> escalates with verification note -> human answers.
			dec1, err := spec.OnInteraction(ctx, InteractionRequest{
				Kind:    InteractionInput,
				Summary: "Pick storage engine",
				Questions: []InteractionQuestion{{
					ID: "q1", Question: "Pick storage engine",
					Options: []InteractionOption{{Label: "SQLite"}, {Label: "JSON"}},
				}},
			})
			if err != nil {
				return TurnOutcome{State: TurnFailed, ErrorMessage: err.Error()}
			}
			// Q2: caller defers, then human takes over early -> late caller reply gets conflict.
			dec2, err := spec.OnInteraction(ctx, InteractionRequest{
				Kind:      InteractionInput,
				Summary:   "Confirm port",
				Questions: []InteractionQuestion{{ID: "q2", Question: "Confirm port"}},
			})
			if err != nil {
				return TurnOutcome{State: TurnFailed, ErrorMessage: err.Error()}
			}
			mu.Lock()
			answers = append(answers, dec1.Text, dec2.Text)
			mu.Unlock()
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "i1", Type: "agentMessage", Phase: "final_answer", Text: "all_answered"}},
			}
		},
	}

	svc, ws := setupInteractiveTestService(t, harnesses.HarnessClaudeCode, adapter)
	svc.budgets.InputCallerGrace = 120 * time.Millisecond
	svc.budgets.InputClaimedGrace = 450 * time.Millisecond

	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_def_c1", HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_def_s1", WorkerID: w.ID, Prompt: "review",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Stage 1 -> Stage 2: caller observes Q1 via Wait -> ClaimedByCaller=true and stays silent for desktop past 120ms.
	wt, _, _, err := svc.Wait(context.Background(), turn.ID, "", 2*time.Second)
	if err != nil || wt.State != TurnWaitingInput || wt.PendingInteraction == nil {
		t.Fatalf("expected waiting_input Q1, got state=%s pi=%+v err=%v", wt.State, wt.PendingInteraction, err)
	}
	if !wt.PendingInteraction.ClaimedByCaller || wt.PendingInteraction.EscalateAt == nil {
		t.Fatalf("expected caller observation to claim Q1 and set escalate_at, got %+v", wt.PendingInteraction)
	}
	time.Sleep(180 * time.Millisecond)
	if len(svc.ListHumanInteractions()) != 0 {
		t.Fatalf("expected claimed Q1 NOT to escalate after unclaimed 120ms grace")
	}

	// Caller explicitly defers escalation while verifying code.
	defT, escalated, err := svc.ReplyTurn(ReplyInput{
		TurnID: turn.ID, DeferSeconds: 60, Note: "Verifying storage benchmarks",
	})
	if err != nil || escalated || defT.PendingInteraction == nil || defT.PendingInteraction.DeferCount != 1 {
		t.Fatalf("expected deferred Q1, got esc=%v pi=%+v err=%v", escalated, defT.PendingInteraction, err)
	}
	if len(svc.ListHumanInteractions()) != 0 {
		t.Fatalf("deferred Q1 must not pop desktop notification")
	}
	allPending := svc.ListAllPendingInteractions()
	if len(allPending) != 1 || allPending[0].EscalationNote != "Verifying storage benchmarks" {
		t.Fatalf("expected Web ListAllPendingInteractions to expose claimed/deferred Q1 with note, got %+v", allPending)
	}

	// Caller finishes verifying and escalates to human WITH a decision note.
	escT, escalated, err := svc.ReplyTurn(ReplyInput{
		TurnID: turn.ID, EscalateToHuman: true, Note: "SQLite needs 0 extra deps; JSON is simpler—please choose",
	})
	if err != nil || !escalated || escT.PendingInteraction == nil || !escT.PendingInteraction.VisibleToHuman {
		t.Fatalf("expected escalated Q1, got esc=%v pi=%+v err=%v", escalated, escT.PendingInteraction, err)
	}
	humanList := svc.ListHumanInteractions()
	if len(humanList) != 1 || humanList[0].EscalationNote != "SQLite needs 0 extra deps; JSON is simpler—please choose" {
		t.Fatalf("expected human popup to carry escalation_note, got %+v", humanList)
	}
	if _, err := svc.DecideInteractionHuman(humanList[0].RequestID, InteractionDecision{
		Decision: DecisionAnswer, Text: "SQLite",
	}); err != nil {
		t.Fatalf("human answer Q1 failed: %v", err)
	}

	// Q2: caller claims & defers, then human takes over early from Web!
	wt2, _, _, err := svc.Wait(context.Background(), turn.ID, "", 2*time.Second)
	if err != nil || wt2.State != TurnWaitingInput || wt2.PendingInteraction == nil {
		t.Fatalf("expected waiting_input Q2, got state=%s err=%v", wt2.State, err)
	}
	if _, _, err := svc.ReplyTurn(ReplyInput{TurnID: turn.ID, DeferSeconds: 60}); err != nil {
		t.Fatalf("defer Q2 failed: %v", err)
	}
	q2ReqID := wt2.PendingInteraction.RequestID
	if _, err := svc.DecideInteractionHuman(q2ReqID, InteractionDecision{
		Decision: DecisionAnswer, Text: "9090",
	}); err != nil {
		t.Fatalf("human early takeover Q2 failed: %v", err)
	}
	// Late caller reply after human early takeover must fail cleanly with conflict.
	if _, _, err := svc.ReplyTurn(ReplyInput{TurnID: turn.ID, Text: "8080"}); err == nil {
		t.Fatalf("expected conflict on late caller ReplyTurn after human early takeover")
	}

	doneTurn, _, _, err := svc.Wait(context.Background(), turn.ID, "", 3*time.Second)
	if err != nil || doneTurn.State != TurnCompleted {
		t.Fatalf("expected completed turn, got %s err=%v", doneTurn.State, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(answers) != 2 || answers[0] != "SQLite" || answers[1] != "9090" {
		t.Fatalf("unexpected delivered answers: %v", answers)
	}
}
