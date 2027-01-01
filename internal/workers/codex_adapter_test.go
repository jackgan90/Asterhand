package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestCodexSessionServerRequestRejection(t *testing.T) {
	runCase := func(t *testing.T, method, wantState string, wantDecisionCancel bool) {
		t.Helper()
		inR, inW, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer inR.Close()
		defer inW.Close()

		sess := &codexSession{
			proc:     &managedProc{stdin: inW},
			threadID: "thr_test",
			active: &codexActiveTurn{
				turnID: "nt_1",
				deltas: map[string]*strings.Builder{},
				done:   make(chan TurnOutcome, 1),
			},
		}

		// Simulate server -> client approval or user-input request.
		reqBytes, _ := json.Marshal(map[string]any{
			"id":     10,
			"method": method,
			"params": map[string]any{"turnId": "nt_1"},
		})
		sess.handleMessage(reqBytes)

		// Read the immediate response written to stdin.
		scanner := bufio.NewScanner(inR)
		if !scanner.Scan() {
			t.Fatalf("expected immediate reply for %s", method)
		}
		var reply map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &reply); err != nil {
			t.Fatalf("invalid json reply: %v (%s)", err, scanner.Text())
		}
		if reply["id"] != float64(10) {
			t.Fatalf("expected reply id=10, got %+v", reply)
		}
		if wantDecisionCancel {
			resMap, ok := reply["result"].(map[string]any)
			if !ok || resMap["decision"] != "cancel" {
				t.Fatalf("expected result.decision=cancel, got %+v", reply)
			}
		} else {
			errMap, ok := reply["error"].(map[string]any)
			if !ok || errMap["code"] != float64(-32001) {
				t.Fatalf("expected json-rpc error -32001, got %+v", reply)
			}
		}

		doneCh := sess.active.done
		// Simulate turn/completed arriving afterwards: outcome must stay blocked_* with no final answer!
		doneNotif, _ := json.Marshal(map[string]any{
			"method": "turn/completed",
			"params": map[string]any{
				"turn": map[string]any{"id": "nt_1", "status": "interrupted"},
			},
		})
		sess.handleMessage(doneNotif)

		select {
		case out := <-doneCh:
			if out.State != wantState || out.ErrorCode != wantState {
				t.Fatalf("expected state=%s, got %+v", wantState, out)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for turn outcome")
		}
	}

	t.Run("commandExecution_approval", func(t *testing.T) {
		runCase(t, "item/commandExecution/requestApproval", TurnBlockedApproval, true)
	})
	t.Run("tool_requestUserInput", func(t *testing.T) {
		runCase(t, "item/tool/requestUserInput", TurnBlockedUserInput, false)
	})
}

func TestWindow1PreStartAndWindow3RunningRevocation(t *testing.T) {
	// Window 1: revoke workspace while OpenThread is in progress -> StartTurn MUST NEVER be called.
	inOpen := make(chan struct{})
	releaseOpen := make(chan struct{})
	var startCalled int
	var mu sync.Mutex
	fa1 := &fakeAdapter{
		openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
			close(inOpen)
			<-releaseOpen
			return ThreadHandle{Key: spec.WorkerID + ":thr1", NativeSessionID: "thr1"}, nil
		},
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			mu.Lock()
			startCalled++
			mu.Unlock()
			return "never", make(chan TurnOutcome, 1), nil
		},
	}
	svc1, hs1, ws1 := setupTestService(t, fa1)
	w1, err := svc1.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws1.RootPath, Alias: "win1"})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc1.Send(context.Background(), SendInput{OperationID: "op_w1", WorkerID: w1.ID, Prompt: "check"})
	if err != nil {
		t.Fatal(err)
	}
	<-inOpen
	fl1 := false
	if _, err := hs1.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		CollabWorkerEnabled: &fl1,
	}); err != nil {
		t.Fatal(err)
	}
	close(releaseOpen)
	r1, _, _, err := svc1.Wait(context.Background(), t1.ID, ws1.ID, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	sc := startCalled
	mu.Unlock()
	if sc != 0 || r1.State != TurnCancelledRevoked || r1.AnswerAvailable {
		t.Fatalf("Window 1 expected 0 StartTurn calls and cancelled_authorization_revoked, got calls=%d turn=%+v", sc, r1)
	}

	// Window 3: running turn revoked via disabling worker harness -> InterruptTurn invoked!
	running := make(chan struct{})
	interrupted := make(chan struct{})
	fa3 := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			close(running)
			ch := make(chan TurnOutcome, 1)
			go func() {
				<-interrupted
				ch <- TurnOutcome{State: TurnInterrupted, NativeTurnID: "nt_w3"}
			}()
			return "nt_w3", ch, nil
		},
		interruptFn: func(ctx context.Context, handle ThreadHandle, nativeTurnID string) error {
			select {
			case <-interrupted:
			default:
				close(interrupted)
			}
			return nil
		},
	}
	svc3, hs3, ws3 := setupTestService(t, fa3)
	w3, err := svc3.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws3.RootPath, Alias: "win3"})
	if err != nil {
		t.Fatal(err)
	}
	t3, err := svc3.Send(context.Background(), SendInput{OperationID: "op_w3", WorkerID: w3.ID, Prompt: "long run"})
	if err != nil {
		t.Fatal(err)
	}
	<-running
	fl := false
	if _, err := hs3.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		CollabWorkerEnabled: &fl,
	}); err != nil {
		t.Fatal(err)
	}
	r3, _, _, err := svc3.Wait(context.Background(), t3.ID, ws3.ID, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if r3.State != TurnCancelledRevoked || r3.AnswerAvailable || len(fa3.interruptedIDs) == 0 {
		t.Fatalf("Window 3 expected InterruptTurn and cancelled_authorization_revoked, got interrupted=%v turn=%+v", fa3.interruptedIDs, r3)
	}
}

func TestModelAndReasoningEffortDefaultsAndPerTurnOverride(t *testing.T) {
	var seen []TurnStartSpec
	var mu sync.Mutex
	fa := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			mu.Lock()
			seen = append(seen, spec)
			mu.Unlock()
			ch := make(chan TurnOutcome, 1)
			ch <- TurnOutcome{
				State:        TurnCompleted,
				NativeTurnID: "nt_eff",
				Items:        []NativeItem{{ItemID: "a", Type: "agentMessage", Phase: "final_answer", Text: "ok"}},
			}
			return "nt_eff", ch, nil
		},
	}
	svc, _, ws := setupTestService(t, fa)

	if _, err := svc.Create(context.Background(), CreateInput{
		HarnessID:       harnesses.HarnessCodex,
		WorkspaceRoot:   ws.RootPath,
		Alias:           "bad-effort",
		ReasoningEffort: "high;rm -rf",
	}); err == nil {
		t.Fatal("expected invalid reasoning_effort rejected")
	}

	w, err := svc.Create(context.Background(), CreateInput{
		HarnessID:       harnesses.HarnessCodex,
		WorkspaceRoot:   ws.RootPath,
		Alias:           "eff-reviewer",
		Model:           "gpt-5.4",
		ReasoningEffort: "HIGH",
	})
	if err != nil {
		t.Fatal(err)
	}
	if w.Model != "gpt-5.4" || w.ReasoningEffort != "high" {
		t.Fatalf("unexpected worker model/effort: %+v", w)
	}

	// Turn 1 inherits worker defaults.
	t1, err := svc.Send(context.Background(), SendInput{OperationID: "op_e1", WorkerID: w.ID, Prompt: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = svc.Wait(context.Background(), t1.ID, ws.ID, 5*time.Second)

	// Turn 2 overrides model + reasoning_effort for this turn.
	t2, err := svc.Send(context.Background(), SendInput{
		OperationID:     "op_e2",
		WorkerID:        w.ID,
		Prompt:          "p2",
		Model:           "gpt-5.3-codex",
		ReasoningEffort: "xhigh",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = svc.Wait(context.Background(), t2.ID, ws.ID, 5*time.Second)

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("expected 2 StartTurn calls, got %d", len(seen))
	}
	if seen[0].Model != "gpt-5.4" || seen[0].ReasoningEffort != "high" {
		t.Fatalf("turn 1 did not inherit defaults: %+v", seen[0])
	}
	if seen[1].Model != "gpt-5.3-codex" || seen[1].ReasoningEffort != "xhigh" {
		t.Fatalf("turn 2 did not apply overrides: %+v", seen[1])
	}
}

func TestSummarizeCodexItems(t *testing.T) {
	exit0 := 0
	dur := int64(125)
	// Structured commandActions (read + search).
	k, s, ok := summarizeCodexItem(codexThreadItem{
		Type:       "commandExecution",
		Command:    "rg UpdateAtlas engine/world/gi",
		ExitCode:   &exit0,
		DurationMs: &dur,
		CommandActions: []struct {
			Type    string `json:"type"`
			Command string `json:"command"`
			Path    string `json:"path"`
			Query   string `json:"query"`
		}{
			{Type: "search", Query: "UpdateAtlas", Path: "engine/world/gi"},
		},
	})
	if !ok || k != "command" || s != "search UpdateAtlas in engine/world/gi (125ms)" {
		t.Fatalf("unexpected structured command summary: ok=%v k=%q s=%q", ok, k, s)
	}

	// Raw shell command fallback when commandActions has unknown action.
	k, s, ok = summarizeCodexItem(codexThreadItem{
		Type:     "commandExecution",
		Command:  "pwsh -c \"Get-Content foo.cpp\"",
		ExitCode: &exit0,
	})
	if !ok || k != "command" || s != `pwsh -c "Get-Content foo.cpp"` {
		t.Fatalf("unexpected raw command summary: ok=%v k=%q s=%q", ok, k, s)
	}
	exit1 := 1
	if status, code := codexCompletedEventMeta(codexThreadItem{Type: "commandExecution", Status: "completed", ExitCode: &exit0}); status != "completed" || code == nil || *code != 0 {
		t.Fatalf("unexpected completed exit 0 meta: status=%q code=%v", status, code)
	}
	if status, code := codexCompletedEventMeta(codexThreadItem{Type: "commandExecution", Status: "completed", ExitCode: &exit1}); status != "failed" || code == nil || *code != 1 {
		t.Fatalf("unexpected non-zero exit meta: status=%q code=%v", status, code)
	}
	if status, code := codexCompletedEventMeta(codexThreadItem{Type: "fileChange", Status: "declined"}); status != "failed" || code != nil {
		t.Fatalf("unexpected declined edit meta: status=%q code=%v", status, code)
	}
	if status, code := codexCompletedEventMeta(codexThreadItem{Type: "agentMessage", Text: "hi"}); status != "" || code != nil {
		t.Fatalf("non-tool item must not emit tool meta: status=%q code=%v", status, code)
	}

	// File changes list paths clearly (including move targets).
	k, s, ok = summarizeCodexItem(codexThreadItem{
		Type:   "fileChange",
		Status: "completed",
		Changes: []codexFileChangeEntry{
			{Path: "note.txt"},
			{Path: "calc.go", Kind: &codexFileChangeKind{Type: "update", MovePath: "pkg/calc.go"}},
		},
	})
	if !ok || k != "edit" || s != "note.txt, calc.go -> pkg/calc.go" {
		t.Fatalf("unexpected fileChange summary: ok=%v k=%q s=%q", ok, k, s)
	}

	// UserMessage and empty reasoning are suppressed from activity logs.
	if _, _, ok := summarizeCodexItem(codexThreadItem{Type: "userMessage", Text: "hi"}); ok {
		t.Fatal("expected userMessage suppressed")
	}
	if _, _, ok := summarizeCodexItem(codexThreadItem{Type: "reasoning"}); ok {
		t.Fatal("expected empty reasoning suppressed")
	}
}

func TestCodexAdapterStreamingDeltaNotificationsRefreshHeartbeat(t *testing.T) {
	var deltas []AdapterEvent
	sess := &codexSession{
		active: &codexActiveTurn{
			turnID: "nt1",
			deltas: map[string]*strings.Builder{},
			onEvent: func(ev AdapterEvent) {
				deltas = append(deltas, ev)
			},
		},
	}
	for _, method := range []string{
		"item/reasoning/summaryTextDelta",
		"item/commandExecution/outputDelta",
		"item/fileChange/outputDelta",
		"item/plan/delta",
	} {
		sess.handleNotification(method, json.RawMessage(`{"turnId":"nt1","delta":"chunk"}`))
	}
	if len(deltas) != 4 {
		t.Fatalf("expected 4 delta heartbeat events, got %d", len(deltas))
	}
	for i, ev := range deltas {
		if ev.Kind != "delta" || ev.Bytes <= 0 || ev.VisibleDelta != "" {
			t.Fatalf("delta[%d] expected hidden heartbeat only, got %+v", i, ev)
		}
	}
}

func TestCodexAutoApprovalReviewLifecycleAndGuardianEchoBudget(t *testing.T) {
	var events []AdapterEvent
	sess := &codexSession{
		active: &codexActiveTurn{
			turnID: "nt1",
			deltas: map[string]*strings.Builder{},
			onEvent: func(ev AdapterEvent) {
				events = append(events, ev)
			},
		},
	}

	// 1. Wrong turnId and empty turnId are ignored once at.turnID is known.
	sess.handleNotification("item/autoApprovalReview/started", json.RawMessage(`{"turnId":"other","reviewId":"r_wrong","action":{"type":"command","command":"echo wrong"}}`))
	sess.handleNotification("item/autoApprovalReview/started", json.RawMessage(`{"turnId":"","reviewId":"r_empty_turn","action":{"type":"command","command":"echo empty"}}`))
	if len(events) != 0 {
		t.Fatalf("wrong/empty turnId review notifications must be ignored, got %+v", events)
	}

	// 2. Single review r1 with duplicate started: must NOT inflate echo budget past 1.
	sess.handleNotification("item/autoApprovalReview/started", json.RawMessage(`{"turnId":"nt1","reviewId":"r1","startedAtMs":1000,"action":{"type":"command","command":"go test ./internal/workers"}}`))
	sess.handleNotification("item/autoApprovalReview/started", json.RawMessage(`{"turnId":"nt1","reviewId":"r1","startedAtMs":1000,"action":{"type":"command","command":"go test ./internal/workers"}}`))
	// First matching echo consumes the sole budget (1 -> 0) and is suppressed.
	sess.handleNotification("guardianWarning", json.RawMessage(`{"threadId":"th1","message":"Automatic approval review approved (risk: low, authorization: high): safe test"}`))
	// Second echo BEFORE r1 completes proves duplicate started did not grant a 2nd suppression budget.
	sess.handleNotification("guardianWarning", json.RawMessage(`{"threadId":"th1","message":"Automatic approval review approved (risk: low): extra warning must stay"}`))
	sess.handleNotification("item/autoApprovalReview/completed", json.RawMessage(`{"turnId":"nt1","reviewId":"r1","startedAtMs":1000,"completedAtMs":1180,"action":{"type":"command","command":"go test ./internal/workers"},"review":{"status":"approved","riskLevel":"low","userAuthorization":"high","rationale":"safe test"}}`))

	// 3. writeStdin review r2 never logs stdin content and completes WITHOUT echo -> budget clamps back to 0.
	sess.handleNotification("item/autoApprovalReview/started", json.RawMessage(`{"turnId":"nt1","reviewId":"r2","startedAtMs":1050,"action":{"type":"writeStdin","stdin":"SECRET_PASSWORD_INPUT","cwd":"F:\\proj","processId":"p1","approvalId":"a1"}}`))
	sess.handleNotification("item/autoApprovalReview/completed", json.RawMessage(`{"turnId":"nt1","reviewId":"r2","startedAtMs":1050,"completedAtMs":1250,"action":{"type":"writeStdin","stdin":"SECRET_PASSWORD_INPUT","cwd":"F:\\proj","processId":"p1","approvalId":"a1"},"review":{"status":"denied","riskLevel":"high","userAuthorization":"low","rationale":"blocked stdin"}}`))

	// 4. Active review r3 receives a degradation warning BEFORE the real result echo:
	//    degradation warning MUST be preserved AND must NOT consume the echo budget; normal git command stays untouched.
	sess.handleNotification("item/autoApprovalReview/started", json.RawMessage(`{"turnId":"nt1","reviewId":"r3","startedAtMs":2000,"action":{"type":"command","command":"git diff -u C:\\repo\\src\\curl.go"}}`))
	sess.handleNotification("guardianWarning", json.RawMessage(`{"threadId":"th1","message":"Automatic approval review unavailable; falling back"}`))
	sess.handleNotification("guardianWarning", json.RawMessage(`{"threadId":"th1","message":"Automatic approval review approved (risk: low): diff ok"}`))
	sess.handleNotification("item/autoApprovalReview/completed", json.RawMessage(`{"turnId":"nt1","reviewId":"r3","startedAtMs":2000,"completedAtMs":2120,"action":{"type":"command","command":"git diff -u C:\\repo\\src\\curl.go"},"review":{"status":"approved","riskLevel":"low","userAuthorization":"high","rationale":"safe diff"}}`))

	// 5. networkAccess prefers structured protocol://host[:port], or extracts scheme://host/path via net/url without userinfo/query/fragment.
	sess.handleNotification("item/autoApprovalReview/started", json.RawMessage(`{"turnId":"nt1","reviewId":"r4","startedAtMs":3000,"action":{"type":"networkAccess","target":"https://u:NETPASS42@api.invalid/v1?token=NETTOK42#frag=NETFRAG42"}}`))
	sess.handleNotification("item/autoApprovalReview/completed", json.RawMessage(`{"turnId":"nt1","reviewId":"r4","startedAtMs":3000,"completedAtMs":3050,"action":{"type":"networkAccess","protocol":"https","host":"api.invalid","port":8443,"target":"https://u:NETPASS42@api.invalid:8443/v1?token=NETTOK42"},"review":{"status":"denied","riskLevel":"high"}}`))

	// 6. Two consecutive completions missing reviewId must use empty ItemID ("") so they do not collide on "review:".
	sess.handleNotification("item/autoApprovalReview/completed", json.RawMessage(`{"turnId":"nt1","reviewId":"","action":{"type":"applyPatch","files":["a.go","b.go"]},"review":{"status":"approved","riskLevel":"low"}}`))
	sess.handleNotification("item/autoApprovalReview/completed", json.RawMessage(`{"turnId":"nt1","reviewId":"","action":{"type":"mcpToolCall","server":"srv","toolName":"run"},"review":{"status":"timedOut","riskLevel":"medium"}}`))

	if len(events) != 13 {
		t.Fatalf("expected 13 structured review events, got %d: %+v", len(events), events)
	}
	// r1 start + dup start + 2nd un-suppressed echo + complete
	if events[0].ItemID != "review:r1" || events[0].ToolStatus != "running" || !strings.Contains(events[0].Summary, "go test ./internal/workers") {
		t.Fatalf("unexpected r1 start: %+v", events[0])
	}
	if events[2].ItemID != "" || !strings.Contains(events[2].Summary, "extra warning must stay") {
		t.Fatalf("duplicate started inflated guardian echo budget: expected 2nd echo preserved at events[2], got %+v", events[2])
	}
	if events[3].ItemID != "review:r1" || events[3].ToolStatus != "completed" || !strings.Contains(events[3].Summary, "auth: high") || !strings.Contains(events[3].Summary, "(180ms)") {
		t.Fatalf("unexpected r1 complete: %+v", events[3])
	}
	// r2 writeStdin start/complete
	if events[5].ItemID != "review:r2" || events[5].ToolStatus != "failed" || !strings.Contains(events[5].Summary, "stdin") {
		t.Fatalf("unexpected r2 complete: %+v", events[5])
	}
	// r3: degradation warning preserved during active review, real echo suppressed, git command verbatim.
	if events[6].ItemID != "review:r3" || !strings.Contains(events[6].Summary, `git diff -u C:\repo\src\curl.go`) {
		t.Fatalf("unexpected r3 start: %+v", events[6])
	}
	if events[7].ItemID != "" || !strings.Contains(events[7].Summary, "falling back") {
		t.Fatalf("degradation warning during active review must be preserved, got %+v", events[7])
	}
	if events[8].ItemID != "review:r3" || events[8].ToolStatus != "completed" || !strings.Contains(events[8].Summary, `git diff -u C:\repo\src\curl.go`) {
		t.Fatalf("expected real result echo suppressed and r3 complete at events[8], got %+v", events[8])
	}
	// r4 networkAccess uses net/url origin+path (no userinfo/query/fragment) and structured host:port when present.
	if events[9].ItemID != "review:r4" || events[9].Summary != "Codex Guardian reviewing: https://api.invalid/v1" {
		t.Fatalf("unexpected r4 start: %+v", events[9])
	}
	if events[10].ItemID != "review:r4" || events[10].ToolStatus != "failed" || !strings.Contains(events[10].Summary, "https://api.invalid:8443") {
		t.Fatalf("unexpected r4 complete: %+v", events[10])
	}
	for i, ev := range events {
		for _, secret := range []string{"SECRET_PASSWORD_INPUT", "NETPASS42", "NETTOK42", "NETFRAG42"} {
			if strings.Contains(ev.Summary, secret) {
				t.Fatalf("events[%d] leaked %q: %+v", i, secret, ev)
			}
		}
	}
	// Unkeyed completions use "" (never "review:").
	if events[11].ItemID != "" || events[11].ToolStatus != "completed" || !strings.Contains(events[11].Summary, "a.go, b.go") {
		t.Fatalf("unexpected unkeyed applyPatch complete: %+v", events[11])
	}
	if events[12].ItemID != "" || events[12].ToolStatus != "failed" || !strings.Contains(events[12].Summary, "srv/run") {
		t.Fatalf("unexpected unkeyed mcp complete: %+v", events[12])
	}
}

func TestCodexAutoApprovalReviewParallelBudgetClamp(t *testing.T) {
	var events []AdapterEvent
	sess := &codexSession{
		active: &codexActiveTurn{
			turnID: "nt_par",
			deltas: map[string]*strings.Builder{},
			onEvent: func(ev AdapterEvent) {
				events = append(events, ev)
			},
		},
	}

	// Parallel reviews r1 & r2: r1 completes without echo -> budget clamps 2 -> 1 (non-zero len(activeReviews)).
	// r2 matching echo is suppressed (1 -> 0); extra matching warning while r2 is active MUST be preserved;
	// after r2 completes, standalone warning MUST be preserved.
	sess.handleNotification("item/autoApprovalReview/started", json.RawMessage(`{"turnId":"nt_par","reviewId":"r1","startedAtMs":1000,"action":{"type":"command","command":"go test ./internal/workers"}}`))
	sess.handleNotification("item/autoApprovalReview/started", json.RawMessage(`{"turnId":"nt_par","reviewId":"r2","startedAtMs":1020,"action":{"type":"command","command":"git checkout -b fix=42"}}`))
	sess.handleNotification("item/autoApprovalReview/completed", json.RawMessage(`{"turnId":"nt_par","reviewId":"r1","startedAtMs":1000,"completedAtMs":1060,"action":{"type":"command","command":"go test ./internal/workers"},"review":{"status":"approved","riskLevel":"low"}}`))
	// r2 normal echo suppressed (consumes clamped budget 1 -> 0).
	sess.handleNotification("guardianWarning", json.RawMessage(`{"threadId":"th1","message":"Automatic approval review approved (risk: low): r2 suppressed"}`))
	// Extra matching warning while r2 is STILL active proves budget was clamped from 2 -> 1.
	sess.handleNotification("guardianWarning", json.RawMessage(`{"threadId":"th1","message":"Automatic approval review denied (risk: high): extra warning kept"}`))
	sess.handleNotification("item/autoApprovalReview/completed", json.RawMessage(`{"turnId":"nt_par","reviewId":"r2","startedAtMs":1020,"completedAtMs":1100,"action":{"type":"command","command":"git checkout -b fix=42"},"review":{"status":"approved","riskLevel":"low"}}`))
	// Standalone warning with no active review is preserved.
	sess.handleNotification("guardianWarning", json.RawMessage(`{"threadId":"th1","message":"Automatic approval review unavailable; falling back"}`))

	if len(events) != 6 {
		t.Fatalf("expected 6 events (r1 start, r2 start, r1 complete, extra warning, r2 complete, standalone warning), got %d: %+v", len(events), events)
	}
	if events[1].Summary != "Codex Guardian reviewing: git checkout -b fix=42" {
		t.Fatalf("command summary must stay verbatim without regex mangling, got %+v", events[1])
	}
	if events[3].ItemID != "" || !strings.Contains(events[3].Summary, "extra warning kept") {
		t.Fatalf("expected clamped extra warning preserved at events[3], got %+v", events[3])
	}
	if events[4].ItemID != "review:r2" || events[4].ToolStatus != "completed" {
		t.Fatalf("expected r2 complete at events[4], got %+v", events[4])
	}
	if events[5].ItemID != "" || !strings.Contains(events[5].Summary, "falling back") {
		t.Fatalf("expected standalone degradation warning preserved at events[5], got %+v", events[5])
	}
}

func TestCodexAdapterPanelStreamingToolsAndPermissionsDetails(t *testing.T) {
	var events []AdapterEvent
	sess := &codexSession{
		active: &codexActiveTurn{
			turnID: "nt1",
			deltas: map[string]*strings.Builder{},
			onEvent: func(ev AdapterEvent) {
				events = append(events, ev)
			},
		},
	}
	// Agent message delta populates VisibleDelta.
	sess.handleNotification("item/agentMessage/delta", json.RawMessage(`{"turnId":"nt1","itemId":"msg-1","delta":"Hello "}`))
	// Tool item/started emits ToolStatus="running" with tool kind.
	sess.handleNotification("item/started", json.RawMessage(`{"turnId":"nt1","item":{"id":"cmd-1","type":"commandExecution","command":"go test ./...","status":"inProgress"}}`))
	// Tool item/completed emits structured ToolStatus + ExitCode without duplicating exit in summary.
	sess.handleNotification("item/completed", json.RawMessage(`{"turnId":"nt1","item":{"id":"cmd-1","type":"commandExecution","command":"go test ./...","status":"completed","exitCode":1,"durationMs":42}}`))
	// Non-tool item/started stays progress without ToolStatus.
	sess.handleNotification("item/started", json.RawMessage(`{"turnId":"nt1","item":{"id":"plan-1","type":"plan","text":"Step 1"}}`))

	if len(events) != 4 {
		t.Fatalf("expected 4 events, got %d: %+v", len(events), events)
	}
	if events[0].Kind != "delta" || events[0].ItemID != "msg-1" || events[0].VisibleDelta != "Hello " {
		t.Fatalf("expected visible agent delta, got %+v", events[0])
	}
	if events[1].Kind != "command" || events[1].ToolStatus != "running" || events[1].Summary != "go test ./..." {
		t.Fatalf("expected running command start event, got %+v", events[1])
	}
	if events[2].Kind != "command" || events[2].ToolStatus != "failed" || events[2].ExitCode == nil || *events[2].ExitCode != 1 || events[2].Summary != "go test ./... (42ms)" {
		t.Fatalf("expected structured failed command completion, got %+v", events[2])
	}
	if events[3].Kind != "progress" || events[3].ToolStatus != "" {
		t.Fatalf("expected non-tool started item as plain progress, got %+v", events[3])
	}

	// Permissions approval preserves split read/write paths AND network flag even with custom reason.
	req := parseCodexInteractionRequest("item/permissions/requestApproval", json.RawMessage(`{
		"reason": "Need build output access and package registry",
		"permissions": {
			"fileSystem": {"write": ["F:\\out"], "read": ["F:\\docs", "F:\\specs"]},
			"network": {"enabled": true}
		}
	}`))
	if !req.NetworkRequested || len(req.WritePaths) != 1 || req.WritePaths[0] != `F:\out` ||
		len(req.ReadPaths) != 2 || req.ReadPaths[0] != `F:\docs` || len(req.Paths) != 3 {
		t.Fatalf("permissions details not preserved: %+v", req)
	}
}

func TestCodexPermissionsCommandFileChangeSchemasAndRisk(t *testing.T) {
	ws := t.TempDir()
	outside := filepath.Join(filepath.Dir(ws), "outside-secret-dir")

	// 1. item/permissions/requestApproval with cwd + modern fileSystem.entries (path, glob_pattern, deny ignored) + network.
	permParams, _ := json.Marshal(map[string]any{
		"itemId": "perm-1",
		"cwd":    ws,
		"reason": "Build artifact access",
		"permissions": map[string]any{
			"fileSystem": map[string]any{
				"entries": []map[string]any{
					{"access": "write", "path": map[string]any{"type": "path", "path": outside}},
					{"access": "read", "path": map[string]any{"type": "glob_pattern", "pattern": filepath.Join(ws, "docs", "*.md")}},
					{"access": "deny", "path": map[string]any{"type": "path", "path": `C:\Windows`}},
				},
			},
			"network": map[string]any{"enabled": true},
		},
	})
	permReq := parseCodexInteractionRequest("item/permissions/requestApproval", permParams)
	if permReq.Workdir != ws || !permReq.NetworkRequested || permReq.BroadScope ||
		len(permReq.WritePaths) != 1 || permReq.WritePaths[0] != outside ||
		len(permReq.ReadPaths) != 1 || !strings.HasSuffix(permReq.ReadPaths[0], "*.md") {
		t.Fatalf("modern permissions entries not parsed cleanly: %+v", permReq)
	}
	permRisk := EvaluateInteractionRisk("", ws, harnesses.AccessWorkspaceWrite, permReq)
	if !permRisk.OutsideWorkspace || permRisk.RiskLevel != "high" || permRisk.HardRedline {
		t.Fatalf("expected outside-workspace high risk for entries write path, got %+v", permRisk)
	}

	// 2. item/permissions/requestApproval with special:root must trigger BroadScope -> HardRedline critical.
	rootReq := parseCodexInteractionRequest("item/permissions/requestApproval", json.RawMessage(`{
		"cwd": ".",
		"permissions": {
			"fileSystem": {
				"entries": [
					{"access": "write", "path": {"type": "special", "value": {"kind": "root"}}}
				]
			}
		}
	}`))
	if !rootReq.BroadScope || len(rootReq.WritePaths) != 1 || rootReq.WritePaths[0] != "special:root" {
		t.Fatalf("expected special:root BroadScope, got %+v", rootReq)
	}
	rootRisk := EvaluateInteractionRisk("", ws, harnesses.AccessWorkspaceWrite, rootReq)
	if !rootRisk.HardRedline || rootRisk.RiskLevel != "critical" || !rootRisk.OutsideWorkspace {
		t.Fatalf("special:root must be critical HardRedline, got %+v", rootRisk)
	}

	// 3. item/commandExecution/requestApproval with additionalPermissions + networkApprovalContext.
	cmdParams, _ := json.Marshal(map[string]any{
		"command": "curl https://api.github.com",
		"cwd":     ws,
		"additionalPermissions": map[string]any{
			"fileSystem": map[string]any{
				"entries": []map[string]any{
					{"access": "write", "path": map[string]any{"type": "path", "path": outside}},
				},
			},
			"network": map[string]any{"enabled": true},
		},
		"networkApprovalContext": map[string]any{
			"host":     "api.github.com",
			"protocol": "https",
		},
	})
	cmdReq := parseCodexInteractionRequest("item/commandExecution/requestApproval", cmdParams)
	if cmdReq.Workdir != ws || !cmdReq.NetworkRequested || cmdReq.NetworkTarget != "https://api.github.com" ||
		len(cmdReq.WritePaths) != 1 || cmdReq.WritePaths[0] != outside {
		t.Fatalf("commandExecution additionalPermissions/networkApprovalContext lost: %+v", cmdReq)
	}
	cmdRisk := EvaluateInteractionRisk("", ws, harnesses.AccessWorkspaceWrite, cmdReq)
	if !cmdRisk.OutsideWorkspace || cmdRisk.RiskLevel != "high" {
		t.Fatalf("commandExecution additionalPermissions outside path not flagged: %+v", cmdRisk)
	}

	// 4. item/fileChange/requestApproval resolves paths from preceding item/started via itemId on codexSession.
	gotReqCh := make(chan InteractionRequest, 1)
	sess := &codexSession{
		active: &codexActiveTurn{
			turnID: "nt-fc",
			deltas: map[string]*strings.Builder{},
			onInteraction: func(_ context.Context, req InteractionRequest) (InteractionDecision, error) {
				gotReqCh <- req
				return InteractionDecision{Decision: DecisionDeny}, nil
			},
		},
	}
	startedParams, _ := json.Marshal(map[string]any{
		"turnId": "nt-fc",
		"item": map[string]any{
			"id":      "fc-1",
			"type":    "fileChange",
			"changes": []map[string]any{{"path": outside}},
		},
	})
	sess.handleNotification("item/started", startedParams)
	sess.handleServerRequest(json.RawMessage(`99`), "item/fileChange/requestApproval", json.RawMessage(`{"itemId":"fc-1","reason":"Apply patch"}`))
	fcReq := <-gotReqCh
	if fcReq.ScopeIncomplete || len(fcReq.WritePaths) != 1 || fcReq.WritePaths[0] != outside || len(fcReq.Paths) != 1 {
		t.Fatalf("fileChange approval did not link item/started paths: %+v", fcReq)
	}
	fcRisk := EvaluateInteractionRisk("", ws, harnesses.AccessWorkspaceWrite, fcReq)
	if !fcRisk.OutsideWorkspace || fcRisk.RiskLevel != "high" {
		t.Fatalf("fileChange linked outside path not flagged: %+v", fcRisk)
	}

	// 4b. item/fileChange/requestApproval with kind.move_path moving a workspace file outside workspace
	// must include move_path in WritePaths/Paths and trigger outside-workspace high risk.
	insideFile := filepath.Join(ws, "docs", "readme.md")
	outsideDest := filepath.Join(outside, "index.md")
	moveStartedParams, _ := json.Marshal(map[string]any{
		"turnId": "nt-fc",
		"item": map[string]any{
			"id":   "fc-move",
			"type": "fileChange",
			"changes": []map[string]any{{
				"path": insideFile,
				"kind": map[string]any{"type": "update", "move_path": outsideDest},
			}},
		},
	})
	sess.handleNotification("item/started", moveStartedParams)
	sess.handleServerRequest(json.RawMessage(`100`), "item/fileChange/requestApproval", json.RawMessage(`{"itemId":"fc-move","reason":"Move docs"}`))
	moveReq := <-gotReqCh
	if moveReq.ScopeIncomplete || len(moveReq.WritePaths) != 2 || moveReq.WritePaths[0] != insideFile || moveReq.WritePaths[1] != outsideDest {
		t.Fatalf("fileChange move approval missed kind.move_path: %+v", moveReq)
	}
	moveRisk := EvaluateInteractionRisk("", ws, harnesses.AccessWorkspaceWrite, moveReq)
	if !moveRisk.OutsideWorkspace || moveRisk.RiskLevel != "high" {
		t.Fatalf("fileChange move to outside destination not flagged high/outside: %+v", moveRisk)
	}

	// 5. item/fileChange/requestApproval with neither grantRoot nor item/started paths sets ScopeIncomplete,
	// elevates risk to high, disables AllowSessionOK, and refuses session auto-approve.
	emptyFC := parseCodexInteractionRequest("item/fileChange/requestApproval", json.RawMessage(`{"itemId":"fc-missing","reason":"Edit"}`))
	if !emptyFC.ScopeIncomplete {
		t.Fatalf("expected ScopeIncomplete=true when fileChange has no paths: %+v", emptyFC)
	}
	emptyRisk := EvaluateInteractionRisk("", ws, harnesses.AccessWorkspaceWrite, emptyFC)
	if emptyRisk.RiskLevel != "high" {
		t.Fatalf("expected ScopeIncomplete risk high, got %+v", emptyRisk)
	}
	view := buildInteractionView("wir_1", Worker{ID: "w1", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws}, "t1", emptyFC, emptyRisk, false, time.Now().UTC())
	if view.AllowSessionOK {
		t.Fatalf("ScopeIncomplete approval must disable AllowSessionOK: %+v", view)
	}
	svc := &Service{}
	if _, auto := svc.evaluateApprovalAutoPolicy("t1", Worker{SessionAutoApprove: true, ApprovalMode: ApprovalModeAskHuman}, emptyFC, emptyRisk); auto {
		t.Fatal("ScopeIncomplete approval must not be silently auto-approved by session auto-approve")
	}
}
