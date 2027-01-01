package workers

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// Secret input questions must escalate directly to human UI, forbid caller
// workers_reply, and redact the answer from persisted turn_logs.
func TestSecretQuestionImmediateHumanRedactedLogAndCallerForbidden(t *testing.T) {
	const secretVal = "sk-super-secret-token-987654"
	var delivered string
	var mu sync.Mutex

	adapter := &interactiveFakeAdapter{
		harnessID: harnesses.HarnessCodex,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			dec, err := spec.OnInteraction(ctx, InteractionRequest{
				Kind:     InteractionInput,
				ToolName: "requestUserInput",
				Summary:  "Enter API key",
				Questions: []InteractionQuestion{{
					ID:       "api_key",
					Question: "Enter API key",
					IsSecret: true,
				}},
			})
			if err != nil {
				return TurnOutcome{State: TurnFailed, ErrorMessage: err.Error()}
			}
			mu.Lock()
			if vals := dec.Answers["api_key"]; len(vals) > 0 {
				delivered = vals[0]
			} else {
				delivered = dec.Text
			}
			mu.Unlock()
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "f1", Type: "agentMessage", Phase: "final_answer", Text: "configured"}},
			}
		},
	}

	svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, adapter)
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_sec_c1", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_sec_s1", WorkerID: w.ID, Prompt: "setup secret",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Must appear immediately in ListHumanInteractions (skipping caller grace).
	var reqView InteractionView
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if items := svc.ListHumanInteractions(); len(items) > 0 {
			reqView = items[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqView.RequestID == "" || !reqView.VisibleToHuman || reqView.EscalateAt != nil {
		t.Fatalf("expected secret input immediately visible to human without grace timer, got %+v", reqView)
	}

	// Caller A must be forbidden from answering a secret question via ReplyTurn.
	if _, _, err := svc.ReplyTurn(ReplyInput{TurnID: turn.ID, Text: secretVal}); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("expected forbidden when caller tries to reply to secret question, got %v", err)
	}

	// Human submits the secret answer.
	if _, err := svc.DecideInteractionHuman(reqView.RequestID, InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"api_key": {secretVal}},
	}); err != nil {
		t.Fatalf("DecideInteractionHuman failed: %v", err)
	}

	doneTurn, _, _, err := svc.Wait(context.Background(), turn.ID, "", 3*time.Second)
	if err != nil || doneTurn.State != TurnCompleted {
		t.Fatalf("expected completed turn, got %s err=%v", doneTurn.State, err)
	}
	mu.Lock()
	gotSecret := delivered
	mu.Unlock()
	if gotSecret != secretVal {
		t.Fatalf("expected full secret delivered to adapter, got %q", gotSecret)
	}

	// Persisted turn_logs must NEVER contain the secret value.
	_, entries, _, err := svc.ReadLogs(turn.ID, "", 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	foundRedacted := false
	for _, e := range entries {
		if strings.Contains(e.Summary, secretVal) || strings.Contains(e.Summary, "sk-super") {
			t.Fatalf("secret leaked into persisted log entry: %+v", e)
		}
		if e.Kind == "interaction_resolved" && strings.Contains(e.Summary, "secret redacted") {
			foundRedacted = true
		}
	}
	if !foundRedacted {
		t.Fatalf("expected redacted interaction_resolved log entry, got %+v", entries)
	}
}

func concurrentQuestionsAdapter() *interactiveFakeAdapter {
	return &interactiveFakeAdapter{
		harnessID: harnesses.HarnessCodex,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			var answers [2]string
			var wg sync.WaitGroup
			for i, q := range []InteractionQuestion{{ID: "q1", Question: "First question"}, {ID: "q2", Question: "Second question"}} {
				wg.Go(func() {
					d, err := spec.OnInteraction(ctx, InteractionRequest{
						Kind: InteractionInput, ToolName: "requestUserInput",
						Summary: q.Question, Questions: []InteractionQuestion{q},
					})
					if err == nil {
						answers[i] = d.Text
					}
				})
			}
			wg.Wait()
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "f", Type: "agentMessage", Phase: "final_answer", Text: strings.Join(answers[:], "+")}},
			}
		},
	}
}

func waitForConcurrentQuestions(t *testing.T, svc *Service, turnID string) (*runningTurn, []InteractionView) {
	t.Helper()
	// The adapter can issue either question first, even before StartTurn returns.
	deadline := time.Now().Add(2 * time.Second)
	for {
		pending := svc.ListAllPendingInteractions()
		svc.mu.Lock()
		rt := svc.activeTurns[turnID]
		started := rt != nil && !rt.execStarted.IsZero()
		svc.mu.Unlock()
		if started && len(pending) == 2 && len(pending[0].Questions) == 1 && len(pending[1].Questions) == 1 {
			return rt, pending
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected running turn with 2 pending questions, started=%v pending=%+v", started, pending)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Advance the execution clock independently of real I/O and scheduling.
// Waiting for the adapter and for test completion still has real deadlines.
func useInteractionTestClock(svc *Service) *atomic.Int64 {
	start := time.Now().UTC()
	var elapsed atomic.Int64
	svc.now = func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
	return &elapsed
}

// Both timeouts stay paused until the last pending question is answered.
func TestConcurrentTwoQuestionsStayWaitingAndPausedUntilBothResolved(t *testing.T) {
	svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, concurrentQuestionsAdapter())
	elapsed := useInteractionTestClock(svc)
	budgets := Budgets{
		WallClockTimeout:   300 * time.Millisecond,
		StallTimeout:       200 * time.Millisecond,
		InputCallerGrace:   5 * time.Second,
		InteractionTimeout: 5 * time.Second,
	}
	svc.SetBudgets(budgets)

	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_twoq_c1", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_twoq_s1", WorkerID: w.ID, Prompt: "ask two",
	})
	if err != nil {
		t.Fatal(err)
	}

	rt, pending := waitForConcurrentQuestions(t, svc, turn.ID)
	answers := map[string]string{"q1": "A1", "q2": "A2"}

	// Answer the first question.
	afterFirst, _, err := svc.ReplyTurn(ReplyInput{
		TurnID:    turn.ID,
		RequestID: pending[0].RequestID,
		Text:      answers[pending[0].Questions[0].ID],
	})
	if err != nil {
		t.Fatalf("ReplyTurn first question failed: %v", err)
	}
	if afterFirst.State != TurnWaitingInput {
		t.Fatalf("expected turn to remain waiting_input after answering 1 of 2 questions, got %s", afterFirst.State)
	}
	if afterFirst.PendingInteraction == nil || afterFirst.PendingInteraction.RequestID != pending[1].RequestID {
		t.Fatalf("expected pending_interaction to advance to second question %s, got %+v", pending[1].RequestID, afterFirst.PendingInteraction)
	}

	// Advance past both limits and run the actual timeout check synchronously.
	elapsed.Add(int64(380 * time.Millisecond))
	if code := svc.turnTimeout(rt, budgets.WallClockTimeout); code != "" {
		t.Fatalf("timeout while a question was still pending: %s", code)
	}
	midTurn, err := svc.GetTurn(turn.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if midTurn.State != TurnWaitingInput || midTurn.PendingInteraction == nil || midTurn.PendingInteraction.RequestID != pending[1].RequestID {
		t.Fatalf("expected turn still waiting_input on second question without timeout, got %+v", midTurn)
	}

	// Answer the second question by explicit request_id -> turn resumes & completes.
	if _, _, err := svc.ReplyTurn(ReplyInput{
		TurnID:    turn.ID,
		RequestID: pending[1].RequestID,
		Text:      answers[pending[1].Questions[0].ID],
	}); err != nil {
		t.Fatalf("ReplyTurn second question failed: %v", err)
	}

	doneTurn, preview, _, err := svc.Wait(context.Background(), turn.ID, "", 3*time.Second)
	if err != nil || doneTurn.State != TurnCompleted || preview != "A1+A2" {
		t.Fatalf("expected completed turn with A1+A2, got state=%s code=%s preview=%q err=%v", doneTurn.State, doneTurn.ErrorCode, preview, err)
	}
	checkResumedTurnTimeouts(t, svc, rt, budgets, elapsed)
}

func checkResumedTurnTimeouts(t *testing.T, svc *Service, rt *runningTurn, budgets Budgets, elapsed *atomic.Int64) {
	t.Helper()
	// Use the completed turn's timing state so the live ticker cannot race
	// these exact boundary probes or interrupt a valid answer.
	for _, tc := range []struct {
		advance time.Duration
		want    string
	}{
		{budgets.StallTimeout - time.Nanosecond, ""},
		{time.Nanosecond, "stall_timeout"},
		{budgets.WallClockTimeout - budgets.StallTimeout, "wall_clock_timeout"},
	} {
		elapsed.Add(int64(tc.advance))
		if code := svc.turnTimeout(rt, budgets.WallClockTimeout); code != tc.want {
			t.Fatalf("after resume at %s: timeout=%q want %q", time.Duration(elapsed.Load()), code, tc.want)
		}
	}
}

// Revoking session_auto_approve immediately after human allow_session must
// never be reverted to true by a late-waking native interaction callback.
func TestRevokedSessionAutoApproveNotReenabledByLateCallback(t *testing.T) {
	firstDecisionSeen := make(chan struct{})
	releaseSecondReq := make(chan struct{})
	var secondDecision string
	var mu sync.Mutex

	adapter := &interactiveFakeAdapter{
		harnessID: harnesses.HarnessCodex,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			d1, err := spec.OnInteraction(ctx, InteractionRequest{
				Kind:     InteractionApproval,
				ToolName: "commandExecution",
				Summary:  "First safe command",
				Command:  "echo first",
			})
			if err != nil || d1.Decision != DecisionAllowSession {
				return TurnOutcome{State: TurnFailed, ErrorMessage: "unexpected d1"}
			}
			close(firstDecisionSeen)
			<-releaseSecondReq

			d2, err := spec.OnInteraction(ctx, InteractionRequest{
				Kind:     InteractionApproval,
				ToolName: "commandExecution",
				Summary:  "Second safe command after revoke",
				Command:  "echo second",
			})
			if err != nil {
				return TurnOutcome{State: TurnFailed, ErrorMessage: err.Error()}
			}
			mu.Lock()
			secondDecision = d2.Decision + "/" + d2.Actor
			mu.Unlock()
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "f1", Type: "agentMessage", Phase: "final_answer", Text: "ok"}},
			}
		},
	}

	svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, adapter)
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_rev_auto_c1", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_rev_auto_s1", WorkerID: w.ID, Prompt: "run commands",
	})
	if err != nil {
		t.Fatal(err)
	}

	var req1 string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if list := svc.ListHumanInteractions(); len(list) > 0 {
			req1 = list[0].RequestID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if req1 == "" {
		t.Fatal("expected first approval pending")
	}

	// Approve session and immediately revoke before/concurrently with callback waking up.
	if _, err := svc.DecideInteractionHuman(req1, InteractionDecision{Decision: DecisionAllowSession}); err != nil {
		t.Fatal(err)
	}
	revokedW, err := svc.SetSessionAutoApproveHuman(w.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if revokedW.SessionAutoApprove {
		t.Fatal("expected revoked worker SessionAutoApprove=false")
	}

	<-firstDecisionSeen
	// Give callback time to finish any post-decision steps and check persisted state.
	time.Sleep(30 * time.Millisecond)
	gotW, _, err := svc.Get(w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if gotW.SessionAutoApprove {
		t.Fatal("late interaction callback re-enabled revoked SessionAutoApprove!")
	}

	// Trigger second approval: it MUST prompt human instead of auto-approving.
	close(releaseSecondReq)
	var req2 string
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if list := svc.ListHumanInteractions(); len(list) > 0 {
			req2 = list[0].RequestID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if req2 == "" {
		t.Fatal("expected second approval to prompt human after revoke")
	}
	if _, err := svc.DecideInteractionHuman(req2, InteractionDecision{Decision: DecisionAllowOnce}); err != nil {
		t.Fatal(err)
	}
	doneT, _, _, err := svc.Wait(context.Background(), turn.ID, "", 3*time.Second)
	if err != nil || doneT.State != TurnCompleted {
		t.Fatalf("expected completed turn, got %s err=%v", doneT.State, err)
	}
	mu.Lock()
	gotD2 := secondDecision
	mu.Unlock()
	if gotD2 != "allow_once/human" {
		t.Fatalf("expected second decision from human, got %q", gotD2)
	}
}

// Answering 1 of 2 pending questions keeps waiting progress for Q2 (never
// "resuming..."), and deferring Q2 returns Q2's own RequestID & EscalateAt.
func TestMultiQuestionProgressAndTargetDeferReceipt(t *testing.T) {
	adapter := &interactiveFakeAdapter{
		harnessID: harnesses.HarnessCodex,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, _ = spec.OnInteraction(ctx, InteractionRequest{
					Kind:      InteractionInput,
					Summary:   "Question One",
					Questions: []InteractionQuestion{{ID: "q1", Question: "Question One"}},
				})
			}()
			go func() {
				defer wg.Done()
				time.Sleep(25 * time.Millisecond)
				_, _ = spec.OnInteraction(ctx, InteractionRequest{
					Kind:      InteractionInput,
					Summary:   "Question Two",
					Questions: []InteractionQuestion{{ID: "q2", Question: "Question Two"}},
				})
			}()
			wg.Wait()
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "f1", Type: "agentMessage", Phase: "final_answer", Text: "ok"}},
			}
		},
	}

	svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, adapter)
	svc.SetBudgets(Budgets{InputCallerGrace: 15 * time.Second})
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_multiq_c1", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_multiq_s1", WorkerID: w.ID, Prompt: "two questions",
	})
	if err != nil {
		t.Fatal(err)
	}

	var pending []InteractionView
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		pending = svc.ListAllPendingInteractions()
		if len(pending) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(pending) != 2 {
		t.Fatalf("expected 2 pending interactions, got %d", len(pending))
	}
	q1, q2 := pending[0], pending[1]

	// Defer Q2 by 180s -> receipt must report Q2's RequestID and ~180s EscalateAt (NOT Q1's 15s).
	beforeDefer := time.Now().UTC()
	defRes, err := svc.ReplyTurnWithReceipt(ReplyInput{
		TurnID:       turn.ID,
		RequestID:    q2.RequestID,
		DeferSeconds: 180,
		Note:         "Verifying Q2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if defRes.RequestID != q2.RequestID || !defRes.Deferred || defRes.EscalateAt == nil {
		t.Fatalf("expected defer receipt targeting Q2 %s, got %+v", q2.RequestID, defRes)
	}
	if delta := defRes.EscalateAt.Sub(beforeDefer); delta < 150*time.Second || delta > 210*time.Second {
		t.Fatalf("expected Q2 EscalateAt ~180s from now, got delta=%v (possibly returned Q1's escalate_at!)", delta)
	}

	// Answer Q1 -> turn remains waiting_input on Q2, and Progress MUST reflect Q2 (NOT "resuming...").
	ans1Res, err := svc.ReplyTurnWithReceipt(ReplyInput{
		TurnID:    turn.ID,
		RequestID: q1.RequestID,
		Text:      "ans1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if ans1Res.Turn.State != TurnWaitingInput {
		t.Fatalf("expected waiting_input, got %s", ans1Res.Turn.State)
	}
	if strings.Contains(strings.ToLower(ans1Res.Turn.Progress), "resum") || !strings.Contains(ans1Res.Turn.Progress, "Question Two") {
		t.Fatalf("expected progress to reflect remaining head Q2 (not resuming), got %q", ans1Res.Turn.Progress)
	}

	// Clean up by answering Q2.
	if _, err := svc.ReplyTurnWithReceipt(ReplyInput{TurnID: turn.ID, RequestID: q2.RequestID, Text: "ans2"}); err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = svc.Wait(context.Background(), turn.ID, "", 3*time.Second)
}

// If persisting SessionAutoApprove=true fails in DecideInteractionHuman,
// the API must return an error, keep the interaction pending for retry, and
// must NOT deliver allow_session to the native adapter.
func TestAllowSessionPersistFailureKeepsRequestPending(t *testing.T) {
	var delivered atomic.Int32
	adapter := &interactiveFakeAdapter{
		harnessID: harnesses.HarnessCodex,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			dec, err := spec.OnInteraction(ctx, InteractionRequest{
				Kind:     InteractionApproval,
				ToolName: "commandExecution",
				Summary:  "Run unit tests",
				Command:  "go test ./...",
			})
			if err != nil {
				return TurnOutcome{State: TurnFailed, ErrorMessage: err.Error()}
			}
			delivered.Add(1)
			if dec.Decision != DecisionAllowSession {
				return TurnOutcome{State: TurnFailed, ErrorMessage: "unexpected decision: " + dec.Decision}
			}
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "f1", Type: "agentMessage", Phase: "final_answer", Text: "tests passed"}},
			}
		},
	}

	svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, adapter)
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_allow_fail_w", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_allow_fail_s", WorkerID: w.ID, Prompt: "run tests",
	})
	if err != nil {
		t.Fatal(err)
	}

	var reqID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if list := svc.ListHumanInteractions(); len(list) > 0 {
			reqID = list[0].RequestID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatal("expected pending approval interaction")
	}

	// Inject SQLite failure when updating workers table.
	if _, err := svc.store.db.Exec(`CREATE TRIGGER fail_worker_auto_approve BEFORE UPDATE ON workers BEGIN SELECT RAISE(ABORT, 'inject_worker_save_fail'); END;`); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.DecideInteractionHuman(reqID, InteractionDecision{Decision: DecisionAllowSession}); err == nil || !strings.Contains(err.Error(), "inject_worker_save_fail") {
		t.Fatalf("expected DecideInteractionHuman to return storage error, got %v", err)
	}
	if delivered.Load() != 0 {
		t.Fatalf("native adapter must NOT receive allow_session when persistence failed, got %d", delivered.Load())
	}
	if list := svc.ListHumanInteractions(); len(list) != 1 || list[0].RequestID != reqID {
		t.Fatalf("expected interaction %s to remain pending after storage failure, got %+v", reqID, list)
	}
	wMid, _, err := svc.Get(w.ID, w.WorkspaceID)
	if err != nil || wMid.SessionAutoApprove {
		t.Fatalf("expected worker SessionAutoApprove=false after failed persist, got %+v err=%v", wMid, err)
	}

	// Clear fault trigger and retry: must now succeed and persist SessionAutoApprove=true.
	if _, err := svc.store.db.Exec(`DROP TRIGGER fail_worker_auto_approve;`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecideInteractionHuman(reqID, InteractionDecision{Decision: DecisionAllowSession}); err != nil {
		t.Fatalf("retry DecideInteractionHuman failed: %v", err)
	}
	wt, _, _, err := svc.Wait(context.Background(), turn.ID, w.WorkspaceID, 3*time.Second)
	if err != nil || wt.State != TurnCompleted {
		t.Fatalf("expected turn completed after retry, got %+v err=%v", wt, err)
	}
	wDone, _, err := svc.Get(w.ID, w.WorkspaceID)
	if err != nil || !wDone.SessionAutoApprove {
		t.Fatalf("expected persisted SessionAutoApprove=true after retry, got %+v err=%v", wDone, err)
	}
}

// A human allow_session decision racing with native request cancellation must
// arbitrate under s.mu so a failed/conflicted human call NEVER leaves
// SessionAutoApprove=true, and a committed allow_session is consumed identically
// by both DB and native callback.
func TestHumanAllowSessionRaceWithCancelNeverLeaksGrant(t *testing.T) {
	t.Run("blocked_write_and_concurrent_cancel_stay_consistent", func(t *testing.T) {
		var nativeDec string
		var decMu sync.Mutex
		reqCancelCh := make(chan context.CancelFunc, 1)

		adapter := &interactiveFakeAdapter{
			harnessID: harnesses.HarnessCodex,
			run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
				reqCtx, reqCancel := context.WithCancel(ctx)
				reqCancelCh <- reqCancel
				defer reqCancel()
				d, err := spec.OnInteraction(reqCtx, InteractionRequest{
					Kind: InteractionApproval, ToolName: "Bash", Command: "echo ok",
				})
				decMu.Lock()
				if err == nil {
					nativeDec = d.Decision
				}
				decMu.Unlock()
				return TurnOutcome{
					State: TurnCompleted,
					Items: []NativeItem{{ItemID: "f1", Type: "agentMessage", Phase: "final_answer", Text: "done"}},
				}
			},
		}

		svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, adapter)
		w, err := svc.Create(context.Background(), CreateInput{
			OperationID: "op_allow_race_w", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
			AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
		})
		if err != nil {
			t.Fatal(err)
		}
		turn, err := svc.Send(context.Background(), SendInput{
			OperationID: "op_allow_race_s", WorkerID: w.ID, Prompt: "run",
		})
		if err != nil {
			t.Fatal(err)
		}

		reqCancel := <-reqCancelCh
		var reqID string
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if list := svc.ListHumanInteractions(); len(list) > 0 {
				reqID = list[0].RequestID
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if reqID == "" {
			t.Fatal("expected pending approval interaction")
		}

		// Hold an exclusive SQLite transaction on a second connection to pause SaveWorker.
		dbPath := filepath.Join(svc.home, "workers", "workers.db")
		blocker, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Close()
		tx, err := blocker.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`UPDATE workers SET updated_at = updated_at WHERE worker_id = ?`, w.ID); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}

		humanErrCh := make(chan error, 1)
		go func() {
			_, hErr := svc.DecideInteractionHuman(reqID, InteractionDecision{Decision: DecisionAllowSession})
			humanErrCh <- hErr
		}()
		// Give DecideInteractionHuman time to acquire s.mu and block in SaveWorker,
		// then cancel the native interaction context before releasing the DB lock.
		time.Sleep(60 * time.Millisecond)
		reqCancel()
		time.Sleep(40 * time.Millisecond)
		_ = tx.Rollback()

		humanErr := <-humanErrCh
		if _, _, _, err := svc.Wait(context.Background(), turn.ID, w.WorkspaceID, 3*time.Second); err != nil {
			t.Fatalf("Wait: %v", err)
		}
		wAfter, _, err := svc.Get(w.ID, w.WorkspaceID)
		if err != nil {
			t.Fatal(err)
		}
		decMu.Lock()
		gotNative := nativeDec
		decMu.Unlock()

		if humanErr != nil {
			if wAfter.SessionAutoApprove {
				t.Fatalf("DecideInteractionHuman returned error (%v) yet DB persisted SessionAutoApprove=true!", humanErr)
			}
		} else {
			if !wAfter.SessionAutoApprove {
				t.Fatalf("DecideInteractionHuman succeeded yet DB SessionAutoApprove=false")
			}
			if gotNative != DecisionAllowSession {
				t.Fatalf("DecideInteractionHuman succeeded and persisted true, but native received %q instead of allow_session", gotNative)
			}
		}
	})

	t.Run("cancel_before_human_decide_never_persists_session_grant", func(t *testing.T) {
		reqCancelCh := make(chan context.CancelFunc, 1)
		adapter := &interactiveFakeAdapter{
			harnessID: harnesses.HarnessCodex,
			run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
				reqCtx, reqCancel := context.WithCancel(ctx)
				reqCancelCh <- reqCancel
				defer reqCancel()
				_, _ = spec.OnInteraction(reqCtx, InteractionRequest{
					Kind: InteractionApproval, ToolName: "Bash", Command: "echo ok",
				})
				return TurnOutcome{State: TurnCancelled}
			},
		}
		svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, adapter)
		w, err := svc.Create(context.Background(), CreateInput{
			OperationID: "op_allow_cancel_w", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
			AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
		})
		if err != nil {
			t.Fatal(err)
		}
		turn, err := svc.Send(context.Background(), SendInput{
			OperationID: "op_allow_cancel_s", WorkerID: w.ID, Prompt: "run",
		})
		if err != nil {
			t.Fatal(err)
		}
		reqCancel := <-reqCancelCh
		var reqID string
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if list := svc.ListHumanInteractions(); len(list) > 0 {
				reqID = list[0].RequestID
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		reqCancel()
		_, _, _, _ = svc.Wait(context.Background(), turn.ID, w.WorkspaceID, 3*time.Second)

		if _, err := svc.DecideInteractionHuman(reqID, InteractionDecision{Decision: DecisionAllowSession}); err == nil {
			t.Fatal("expected error deciding already-cancelled interaction")
		}
		wAfter, _, err := svc.Get(w.ID, w.WorkspaceID)
		if err != nil || wAfter.SessionAutoApprove {
			t.Fatalf("expected SessionAutoApprove=false after cancelled interaction, got %+v err=%v", wAfter, err)
		}
	})
}

func TestInteractionLogLifecycleTimeoutDeclineSecretAndAutoEscalation(t *testing.T) {
	// 1. formatDecisionLog distinguishes answer / timeout / decline / cancel (including secret questions).
	secretReq := InteractionRequest{
		Kind:      InteractionInput,
		Summary:   "Enter token",
		Questions: []InteractionQuestion{{ID: "tok", Question: "Enter token", IsSecret: true}},
	}
	if got := formatDecisionLog(secretReq, InteractionDecision{Decision: DecisionDeny, Actor: "timeout"}); got != "Input timed out" {
		t.Fatalf("secret timeout misformatted: %q", got)
	}
	if got := formatDecisionLog(secretReq, InteractionDecision{Decision: DecisionDeny, Actor: "human"}); got != "Input declined by human" {
		t.Fatalf("secret decline misformatted: %q", got)
	}
	if got := formatDecisionLog(secretReq, InteractionDecision{Decision: DecisionCancelTurn, Actor: "policy"}); got != "Input cancelled (policy)" {
		t.Fatalf("secret cancel misformatted: %q", got)
	}
	if got := formatDecisionLog(secretReq, InteractionDecision{Decision: DecisionAnswer, Actor: "human", Text: "sk-hidden"}); got != "Input answered by human (secret redacted)" {
		t.Fatalf("secret answer misformatted: %q", got)
	}

	// 2. End-to-end auto-escalation + timeout logs share the same reqID and accurate ToolStatus.
	adapter := &interactiveFakeAdapter{
		harnessID: harnesses.HarnessCodex,
		run: func(ctx context.Context, spec TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			_, _ = spec.OnInteraction(ctx, InteractionRequest{
				Kind:      InteractionInput,
				ToolName:  "requestUserInput",
				Summary:   "Which port?",
				Questions: []InteractionQuestion{{ID: "p", Question: "Which port?"}},
			})
			return TurnOutcome{
				State: TurnCompleted,
				Items: []NativeItem{{ItemID: "f", Type: "agentMessage", Phase: "final_answer", Text: "done"}},
			}
		},
	}
	svc, ws := setupInteractiveTestService(t, harnesses.HarnessCodex, adapter)
	svc.SetBudgets(Budgets{
		WallClockTimeout:   5 * time.Second,
		StallTimeout:       5 * time.Second,
		InputCallerGrace:   30 * time.Millisecond,
		InteractionTimeout: 250 * time.Millisecond,
	})
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_int_life_c", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_int_life_s", WorkerID: w.ID, Prompt: "ask port",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Wait for the 30ms caller grace timer to auto-escalate to human WITHOUT calling Wait
	// (which marks caller observation and extends the grace period).
	escDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(escDeadline) {
		if len(svc.ListHumanInteractions()) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(svc.ListHumanInteractions()) == 0 {
		t.Fatal("expected question to auto-escalate to human after InputCallerGrace")
	}
	var doneTurn Turn
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var wErr error
		doneTurn, _, _, wErr = svc.Wait(context.Background(), turn.ID, "", time.Until(deadline))
		if wErr != nil {
			t.Fatalf("Wait failed: %v", wErr)
		}
		if IsTurnTerminal(doneTurn.State) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if doneTurn.State != TurnCompleted {
		t.Fatalf("expected completed turn after timeout fallback, got state=%s", doneTurn.State)
	}
	_, entries, _, err := svc.ReadLogs(turn.ID, "", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var reqID string
	var sawWait, sawEscalated, sawTimeout bool
	for _, e := range entries {
		switch e.Kind {
		case TurnWaitingInput:
			if e.ItemID != "" && e.ToolStatus == TurnWaitingInput {
				reqID = e.ItemID
				sawWait = true
			}
		case "input_escalated":
			if e.ItemID == reqID && reqID != "" && e.ToolStatus == TurnWaitingInput {
				sawEscalated = true
			}
		case "interaction_resolved":
			if e.ItemID == reqID && reqID != "" && e.ToolStatus == "failed" && e.Summary == "Input timed out" {
				sawTimeout = true
			}
		}
	}
	if !sawWait || !sawEscalated || !sawTimeout {
		t.Fatalf("expected linked waiting_input + auto input_escalated + failed timeout resolved (wait=%v esc=%v to=%v), logs=%+v",
			sawWait, sawEscalated, sawTimeout, entries)
	}
}
