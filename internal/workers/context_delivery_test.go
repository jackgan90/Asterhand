package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type multiHarnessAdapter struct {
	id string
	fakeAdapter
}

func (m *multiHarnessAdapter) HarnessID() string { return m.id }

func testErrCode(err error) string {
	if err == nil {
		return ""
	}
	var ae *core.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func setupContextTestEnv(t *testing.T, adapters ...Adapter) (*Service, *harnesses.Service, harnesses.DelegatedWorkspace, string) {
	t.Helper()
	home := t.TempDir()
	wsDir := t.TempDir()
	hs, err := harnesses.Open(home, `C:\Asterhand\asterhand.exe`)
	if err != nil {
		t.Fatal(err)
	}
	hs.AntigravityConfigPath = filepath.Join(home, "ag_mcp.json")
	hs.ClaudeConfigPath = filepath.Join(home, "claude.json")
	hs.DisableVersionProbe = true
	hs.CmdRunner = func(ctx context.Context, exe string, args ...string) (string, string, error) {
		return "", "", errors.New("exit 1")
	}
	ws, _, err := hs.ResolveWorkspace(wsDir, harnesses.AccessWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	tr := true
	for _, hid := range []string{harnesses.HarnessCodex, harnesses.HarnessClaudeCode, harnesses.HarnessDeepSeek} {
		exe := filepath.Join(home, hid+".exe")
		if err := os.WriteFile(exe, []byte("stub"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
			HarnessID:           hid,
			CollabWorkerEnabled: &tr,
			AllowWorkspaceWrite: &tr,
			ManualPath:          &exe,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		CollabCallerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(home, hs, adapters...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = svc.Close(ctx)
	})
	return svc, hs, ws, home
}

func seedSourceWorkerTurn(t *testing.T, svc *Service, wsRoot, promptText, answerText string) Worker {
	t.Helper()
	src, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: wsRoot,
		AccessMode:    harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatalf("create source worker: %v", err)
	}
	now := svc.now().UTC()
	turn := Turn{
		ID:                  "turn_src_" + src.ID[4:12],
		WorkerID:            src.ID,
		WorkspaceID:         src.WorkspaceID,
		HarnessID:           src.HarnessID,
		TurnSeq:             1,
		PromptPreview:       promptPreview(promptText),
		PromptBytes:         len(promptText),
		SessionEpoch:        1,
		ClientCorrelationID: "corr_src_1",
		AccessMode:          harnesses.AccessReadOnly,
		State:               TurnCompleted,
		AnswerAvailable:     true,
		AnswerSource:        AnswerSourceFinal,
		ResultBytes:         len(answerText),
		StartedAt:           now.Add(-2 * time.Minute),
		UpdatedAt:           now.Add(-1 * time.Minute),
		FinishedAt:          &now,
	}
	if _, err := svc.store.SaveNewTurn(turn, &src, promptText, now); err != nil {
		t.Fatalf("save source turn: %v", err)
	}
	if _, _, err := svc.store.SaveResultText(turn.ID, answerText, now); err != nil {
		t.Fatalf("save source result: %v", err)
	}
	return src
}

func TestContextDeliveryAndBeforeWriteFrameBarrier(t *testing.T) {
	var (
		mu             sync.Mutex
		seenPrompts    []string
		beforeWriteHit = make(chan struct{}, 1)
		releaseBarrier = make(chan struct{})
		stdinWritten   int
	)
	codexA := &multiHarnessAdapter{
		id: harnesses.HarnessCodex,
		fakeAdapter: fakeAdapter{
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				if spec.BeforeWriteFrame != nil {
					select {
					case beforeWriteHit <- struct{}{}:
					default:
					}
					<-releaseBarrier
					if err := spec.BeforeWriteFrame(); err != nil {
						return "", nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
					}
				}
				mu.Lock()
				stdinWritten++
				seenPrompts = append(seenPrompts, spec.Prompt)
				n := stdinWritten
				mu.Unlock()
				ch := make(chan TurnOutcome, 1)
				nid := fmt.Sprintf("codex_turn_%d", n)
				ch <- TurnOutcome{
					State:        TurnCompleted,
					NativeTurnID: nid,
					Items:        []NativeItem{{ItemID: "a1", Type: "agentMessage", Phase: "final_answer", Text: "replied"}},
				}
				return nid, ch, nil
			},
		},
	}
	svc, hs, ws, _ := setupContextTestEnv(t, codexA)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "Original design decision", "We rejected option X")

	// Issue caller credential for Antigravity and authenticate to obtain bound CollabCallerEpoch.
	if _, err := hs.IssueCallerCredential(harnesses.HarnessAntigravity); err != nil {
		t.Fatal(err)
	}
	tok1, err := hs.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	p1, ok1, authErr1 := hs.AuthenticateCaller(tok1)
	if authErr1 != nil || !ok1 || p1.CollabCallerEpoch == 0 {
		t.Fatalf("expected authenticated principal with CollabCallerEpoch>=1, got %+v ok=%v err=%v", p1, ok1, authErr1)
	}

	wk, err := svc.Create(context.Background(), CreateInput{
		OperationID:       "op_ctx_create_1",
		ActorID:           p1.ID,
		CallerID:          p1.CallerID,
		CollabCallerEpoch: p1.CollabCallerEpoch,
		HarnessID:         harnesses.HarnessCodex,
		WorkspaceRoot:     ws.RootPath,
		ContextSource:     &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatalf("create with context: %v", err)
	}

	// Creator-only Turn 1 check: a different managed actor must be rejected with forbidden.
	_, err = svc.Send(context.Background(), SendInput{
		ActorID:           "harness:other",
		CallerID:          harnesses.HarnessAntigravity,
		CollabCallerEpoch: p1.CollabCallerEpoch,
		WorkerID:          wk.ID,
		Prompt:            "hijack first turn",
	})
	if testErrCode(err) != "forbidden" {
		t.Fatalf("expected forbidden for non-creator first send, got %v", err)
	}

	// Start Turn 1, pause at BeforeWriteFrame barrier, rotate caller credential -> ZERO bytes written,
	// turn cancelled_authorization_revoked, snapshot rolled back to pending, Worker.NativeSessionID == "".
	t1, err := svc.Send(context.Background(), SendInput{
		ActorID:           p1.ID,
		CallerID:          p1.CallerID,
		CollabCallerEpoch: p1.CollabCallerEpoch,
		WorkerID:          wk.ID,
		Prompt:            "Critique the decision",
	})
	if err != nil {
		t.Fatalf("send turn 1: %v", err)
	}
	<-beforeWriteHit
	if _, err := hs.IssueCallerCredential(harnesses.HarnessAntigravity); err != nil {
		t.Fatal(err)
	}
	tok2, err := hs.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	close(releaseBarrier)
	res1, _, _, err := svc.Wait(context.Background(), t1.ID, ws.ID, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if res1.State != TurnCancelledRevoked {
		t.Fatalf("expected TurnCancelledRevoked on credential rotation at BeforeWriteFrame, got %s (%s)", res1.State, res1.ErrorCode)
	}
	if stdinWritten != 0 {
		t.Fatalf("expected ZERO bytes written to stdin on BeforeWriteFrame rejection, got %d", stdinWritten)
	}
	wkAfterRevoke, err := svc.GetWorker(wk.ID, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if wkAfterRevoke.NativeSessionID != "" {
		t.Fatalf("expected empty NativeSessionID after zero-write rollback, got %q", wkAfterRevoke.NativeSessionID)
	}
	if wkAfterRevoke.ContextSnapshot == nil || wkAfterRevoke.ContextSnapshot.Status != SnapshotPending {
		t.Fatalf("expected snapshot rolled back to pending, got %+v", wkAfterRevoke.ContextSnapshot)
	}

	// Re-authenticate with rotated token -> Turn 1 delivers snapshot once, Turn 2 does NOT resend snapshot.
	p2, ok2, authErr2 := hs.AuthenticateCaller(tok2)
	if authErr2 != nil || !ok2 || p2.CollabCallerEpoch <= p1.CollabCallerEpoch {
		t.Fatalf("expected bumped epoch after rotation: old=%d new=%d ok=%v err=%v", p1.CollabCallerEpoch, p2.CollabCallerEpoch, ok2, authErr2)
	}
	t2, err := svc.Send(context.Background(), SendInput{
		ActorID:           p2.ID,
		CallerID:          p2.CallerID,
		CollabCallerEpoch: p2.CollabCallerEpoch,
		WorkerID:          wk.ID,
		Prompt:            "Review now",
	})
	if err != nil {
		t.Fatalf("send with rotated token: %v", err)
	}
	res2, _, _, err := svc.Wait(context.Background(), t2.ID, ws.ID, 5*time.Second)
	if err != nil || res2.State != TurnCompleted {
		t.Fatalf("expected TurnCompleted, got state=%s err=%v", res2.State, err)
	}
	wkDel, _ := svc.GetWorker(wk.ID, ws.ID)
	if wkDel.ContextSnapshot == nil || wkDel.ContextSnapshot.Status != SnapshotDelivered || wkDel.NativeSessionID == "" {
		t.Fatalf("expected delivered snapshot and promoted SID, got %+v sid=%q", wkDel.ContextSnapshot, wkDel.NativeSessionID)
	}
	// workers_result(part="prompt") must contain ONLY the caller's original prompt, never the snapshot XML.
	promptPage, err := svc.ReadPrompt(t2.ID, ws.ID, 0, 16<<10)
	if err != nil || promptPage.Text != "Review now" {
		t.Fatalf("expected clean original prompt, got text=%q err=%v", promptPage.Text, err)
	}

	// Turn 2 must NOT resend snapshot.
	t3, err := svc.Send(context.Background(), SendInput{
		ActorID:           p2.ID,
		CallerID:          p2.CallerID,
		CollabCallerEpoch: p2.CollabCallerEpoch,
		WorkerID:          wk.ID,
		Prompt:            "Follow-up turn 2",
	})
	if err != nil {
		t.Fatal(err)
	}
	res3, _, _, err := svc.Wait(context.Background(), t3.ID, ws.ID, 5*time.Second)
	if err != nil || res3.State != TurnCompleted {
		t.Fatalf("expected turn 2 completed, got %s %v", res3.State, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenPrompts) != 2 {
		t.Fatalf("expected 2 delivered prompts, got %d", len(seenPrompts))
	}
	if !strings.Contains(seenPrompts[0], "<shared_context_snapshot") || !strings.Contains(seenPrompts[0], "Original design decision") {
		t.Fatalf("turn 1 missing shared context snapshot: %q", seenPrompts[0])
	}
	if strings.Contains(seenPrompts[1], "<shared_context_snapshot") || seenPrompts[1] != "Follow-up turn 2" {
		t.Fatalf("turn 2 must not resend snapshot, got: %q", seenPrompts[1])
	}

	// OperationLookup returns immutable CreateContextSummary even after body purge.
	_, _ = svc.store.db.Exec(`UPDATE worker_context_snapshots SET body=X'', byte_len=0, body_purged=1 WHERE worker_id=?`, wk.ID)
	rawSummary, found, err := svc.OperationLookup("workers_create", "op_ctx_create_1")
	if err != nil || !found {
		t.Fatalf("OperationLookup failed: found=%v err=%v", found, err)
	}
	sumMap := rawSummary.(map[string]any)
	ctxSum, okSum := sumMap["context_snapshot"].(*CreateContextSummary)
	if !okSum || ctxSum == nil || ctxSum.FrozenBytes == 0 || ctxSum.SourceMode != contexts.ModeWorker {
		t.Fatalf("expected immutable CreateContextSummary with original FrozenBytes>0 and SourceMode=worker, got %#v", sumMap["context_snapshot"])
	}
}

func TestBreakpoint3OrthogonalMatrixAndResolveBranches(t *testing.T) {
	// Test all 2x2 orthogonal outcomes for Breakpoint 3 on workspace_write workers:
	// (A) ZeroWrite + killErr!=nil -> snapshot pending, reconciliation_required, write lock RETAINED, Branch A resolve preserves pending.
	// (B) Unacknowledged write + killErr==nil -> snapshot delivery_uncertain, reconciliation_required, write lock RELEASED,
	//     and Codex late ACK dual timelines (pre-resolve vs post-resolve Branch C with SessionEpoch++).
	var (
		mu          sync.Mutex
		mode        string
		killFails   bool
		holdStartCh chan struct{}
		lateReplyCh chan string
	)
	codexA := &multiHarnessAdapter{
		id: harnesses.HarnessCodex,
		fakeAdapter: fakeAdapter{
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				mu.Lock()
				m := mode
				hold := holdStartCh
				late := lateReplyCh
				mu.Unlock()
				switch m {
				case "zero_write_err":
					return "", nil, fmt.Errorf("%w: injected pre-start failure", ErrPreStartFailed)
				case "written_no_ack":
					return "", nil, errors.New("broken pipe after write")
				case "slow_late_ack":
					close(hold)
					nid := <-late
					ch := make(chan TurnOutcome, 1)
					return nid, ch, nil
				default:
					ch := make(chan TurnOutcome, 1)
					ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: "ok_turn", Items: []NativeItem{{ItemID: "a1", Type: "agentMessage", Phase: "final_answer", Text: "done"}}}
					return "ok_turn", ch, nil
				}
			},
			forceKillFn: func(handle ThreadHandle) error {
				mu.Lock()
				defer mu.Unlock()
				if killFails {
					return ErrProcessStopUnconfirmed
				}
				return nil
			},
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, codexA)
	svc.SetBudgets(Budgets{InterruptGrace: 80 * time.Millisecond})
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "Shared topic", "Shared answer")

	// Case A: ZeroWrite=true + killErr!=nil -> snapshot rolls back to pending, write lock RETAINED!
	mu.Lock()
	mode = "zero_write_err"
	killFails = true
	mu.Unlock()
	wkA, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	wkPeer, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	tA, err := svc.Send(context.Background(), SendInput{WorkerID: wkA.ID, Prompt: "write task A"})
	if err != nil {
		t.Fatal(err)
	}
	resA, _, _, _ := svc.Wait(context.Background(), tA.ID, ws.ID, 5*time.Second)
	if resA.State != TurnReconcile || resA.ErrorCode != "process_stop_unconfirmed" || !resA.WriteLockRetained {
		t.Fatalf("Case A expected reconcile+retained lock, got %+v", resA)
	}
	snapA, _ := svc.store.GetContextSnapshot(wkA.ID)
	if snapA.Status != SnapshotPending || snapA.AttemptTurnID != "" {
		t.Fatalf("Case A expected snapshot rolled back to pending, got %+v", snapA)
	}
	// Peer worker on same worktree must be blocked by retained lock.
	if _, err := svc.Send(context.Background(), SendInput{WorkerID: wkPeer.ID, Prompt: "blocked"}); testErrCode(err) != "worktree_busy" {
		t.Fatalf("Case A expected worktree_busy for peer, got %v", err)
	}
	// Branch A resolve: unlocks worker, releases lock, preserves pending snapshot + body!
	if _, err := svc.ResolveTurn(tA.ID, "operator", "confirmed dead"); err != nil {
		t.Fatal(err)
	}
	snapAAfter, _ := svc.store.GetContextSnapshot(wkA.ID)
	if snapAAfter.Status != SnapshotPending || snapAAfter.BodyPurged || snapAAfter.Body == "" {
		t.Fatalf("Branch A resolve must preserve pending snapshot & body, got %+v", snapAAfter)
	}

	// Case B: ZeroWrite=false + killErr==nil -> snapshot delivery_uncertain + TurnReconcile + worktree lock RELEASED!
	mu.Lock()
	mode = "written_no_ack"
	killFails = false
	mu.Unlock()
	wkB, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	tB, err := svc.Send(context.Background(), SendInput{WorkerID: wkB.ID, Prompt: "write task B"})
	if err != nil {
		t.Fatal(err)
	}
	resB, _, _, _ := svc.Wait(context.Background(), tB.ID, ws.ID, 5*time.Second)
	if resB.State != TurnReconcile || resB.WriteLockRetained {
		t.Fatalf("Case B expected reconcile with RELEASED write lock, got state=%s retained=%v", resB.State, resB.WriteLockRetained)
	}
	snapB, _ := svc.store.GetContextSnapshot(wkB.ID)
	if snapB.Status != SnapshotDeliveryUncertain {
		t.Fatalf("Case B expected delivery_uncertain, got %s", snapB.Status)
	}
	// Peer worker CAN now write because write lock was released when stop was confirmed!
	mu.Lock()
	mode = "ok"
	mu.Unlock()
	tPeer, err := svc.Send(context.Background(), SendInput{WorkerID: wkPeer.ID, Prompt: "peer write succeeds"})
	if err != nil {
		t.Fatalf("Case B expected peer write allowed after confirmed stop, got %v", err)
	}
	resPeer, _, _, _ := svc.Wait(context.Background(), tPeer.ID, ws.ID, 5*time.Second)
	if resPeer.State != TurnCompleted {
		t.Fatalf("expected peer turn completed, got %s", resPeer.State)
	}

	// Codex late ACK Timeline 1 (arrives BEFORE workers_resolve): marks delivered & promotes SID, Turn stays TurnReconcile!
	mu.Lock()
	mode = "slow_late_ack"
	holdStartCh = make(chan struct{})
	lateReplyCh = make(chan string, 1)
	mu.Unlock()
	wkLate1, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	tLate1, err := svc.Send(context.Background(), SendInput{WorkerID: wkLate1.ID, Prompt: "late ack 1"})
	if err != nil {
		t.Fatal(err)
	}
	<-holdStartCh
	_, _ = svc.Cancel(context.Background(), tLate1.ID, ws.ID)
	curLate1, _ := svc.GetTurn(tLate1.ID, ws.ID)
	if curLate1.State != TurnReconcile {
		t.Fatalf("expected TurnReconcile after cancel during unacked start, got %s", curLate1.State)
	}
	lateReplyCh <- "remote_late_turn_1"
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s1, _ := svc.store.GetContextSnapshot(wkLate1.ID)
		if s1.Status == SnapshotDelivered {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	sLate1, _ := svc.store.GetContextSnapshot(wkLate1.ID)
	wLate1, _ := svc.GetWorker(wkLate1.ID, ws.ID)
	tLate1Now, _ := svc.GetTurn(tLate1.ID, ws.ID)
	if sLate1.Status != SnapshotDelivered || wLate1.NativeSessionID == "" || tLate1Now.State != TurnReconcile || tLate1Now.NativeTurnID != "remote_late_turn_1" {
		t.Fatalf("Timeline 1 late ACK mismatch: snap=%s sid=%q turnState=%s nativeTurn=%q", sLate1.Status, wLate1.NativeSessionID, tLate1Now.State, tLate1Now.NativeTurnID)
	}

	// Codex late ACK Timeline 2 (Branch C workers_resolve runs FIRST: SessionEpoch++, purges body, evicts resident;
	// late ACK arrives AFTER and MUST be rejected!).
	mu.Lock()
	mode = "slow_late_ack"
	holdStartCh = make(chan struct{})
	lateReplyCh = make(chan string, 1)
	mu.Unlock()
	wkLate2, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	tLate2, _ := svc.Send(context.Background(), SendInput{WorkerID: wkLate2.ID, Prompt: "late ack 2"})
	<-holdStartCh
	_, _ = svc.Cancel(context.Background(), tLate2.ID, ws.ID)
	if _, err := svc.ResolveTurn(tLate2.ID, "operator", "abandon unconfirmed start"); err != nil {
		t.Fatal(err)
	}
	wLate2Before, _ := svc.GetWorker(wkLate2.ID, ws.ID)
	if wLate2Before.SessionEpoch != 2 || wLate2Before.NativeSessionID != "" || !wLate2Before.ContextSnapshot.BodyPurged || wLate2Before.ContextSnapshot.Hint == "" {
		t.Fatalf("Branch C resolve mismatch: epoch=%d sid=%q snap=%+v", wLate2Before.SessionEpoch, wLate2Before.NativeSessionID, wLate2Before.ContextSnapshot)
	}
	lateReplyCh <- "remote_late_turn_2"
	time.Sleep(100 * time.Millisecond)
	sLate2, _ := svc.store.GetContextSnapshot(wkLate2.ID)
	wLate2After, _ := svc.GetWorker(wkLate2.ID, ws.ID)
	tLate2After, _ := svc.GetTurn(tLate2.ID, ws.ID)
	if sLate2.Status != SnapshotDeliveryUncertain || wLate2After.NativeSessionID != "" || tLate2After.State != TurnFailed {
		t.Fatalf("Timeline 2 stale ACK must be rejected after SessionEpoch++: snap=%s sid=%q state=%s", sLate2.Status, wLate2After.NativeSessionID, tLate2After.State)
	}
}

func TestClaudeAndDeepSeekNativeAcceptanceAndRecovery(t *testing.T) {
	// 1. Claude: local NativeTurnID + result(is_error=true, num_turns=0) WITHOUT turn_accepted -> delivery_uncertain + TurnReconcile!
	claudeMode := "zero_turn_error"
	claudeA := &multiHarnessAdapter{
		id: harnesses.HarnessClaudeCode,
		fakeAdapter: fakeAdapter{
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				ch := make(chan TurnOutcome, 1)
				switch claudeMode {
				case "zero_turn_error":
					// Only system:init, NO message_start/assistant, then failed result.
					onEvent(AdapterEvent{Kind: "system", Summary: "Claude session initialized"})
					ch <- TurnOutcome{State: TurnFailed, NativeTurnID: spec.ClientCorrelationID, ErrorCode: "claude_turn_failed", ErrorMessage: "num_turns=0 error"}
				case "wrong_session_event":
					// Emit turn_accepted with WRONG session ID -> must be ignored!
					onEvent(AdapterEvent{Kind: "turn_accepted", NativeSessionID: "wrong_sid", AttemptTurnID: spec.AttemptTurnID})
					ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: spec.ClientCorrelationID, Items: []NativeItem{{ItemID: "a1", Type: "agentMessage", Phase: "final_answer", Text: "spoof"}}}
				case "valid_accept":
					onEvent(AdapterEvent{Kind: "turn_accepted", NativeSessionID: handle.NativeSessionID, AttemptTurnID: spec.AttemptTurnID})
					ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: spec.ClientCorrelationID, Items: []NativeItem{{ItemID: "a1", Type: "agentMessage", Phase: "final_answer", Text: "accepted"}}}
				}
				return spec.ClientCorrelationID, ch, nil
			},
		},
	}

	// 2. Codex adapter for ReconcileTurn fallback via attempt_native_session_id (with RevocationRequested).
	var inspectedSID string
	var reconcileCorrID string
	codexA := &multiHarnessAdapter{
		id: harnesses.HarnessCodex,
		fakeAdapter: fakeAdapter{
			inspectFn: func(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
				inspectedSID = handle.NativeSessionID
				return []NativeTurnRecord{{
					NativeTurnID: "codex_reconciled_turn",
					Status:       TurnCompleted,
					Items: []NativeItem{
						{ItemID: "u1", Type: "userMessage", ClientID: reconcileCorrID},
						{ItemID: "a1", Type: "agentMessage", Phase: "final_answer", Text: "completed remotely"},
					},
				}}, nil
			},
		},
	}

	svc, _, ws, _ := setupContextTestEnv(t, codexA, claudeA)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "Q1", "A1")

	// Claude zero-turn error -> delivery_uncertain + TurnReconcile (never unlocks idle with dispatched!).
	wkC1, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	tC1, err := svc.Send(context.Background(), SendInput{WorkerID: wkC1.ID, Prompt: "run claude"})
	if err != nil {
		t.Fatal(err)
	}
	resC1, _, _, _ := svc.Wait(context.Background(), tC1.ID, ws.ID, 5*time.Second)
	snapC1, _ := svc.store.GetContextSnapshot(wkC1.ID)
	wC1Now, _ := svc.GetWorker(wkC1.ID, ws.ID)
	if resC1.State != TurnReconcile || snapC1.Status != SnapshotDeliveryUncertain || wC1Now.NativeSessionID != "" {
		t.Fatalf("Claude zero-turn error must enter reconcile + delivery_uncertain + empty SID: turn=%s snap=%s sid=%q", resC1.State, snapC1.Status, wC1Now.NativeSessionID)
	}

	// Mismatched sessionId in turn_accepted must NOT mark delivered!
	claudeMode = "wrong_session_event"
	wkC2, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	tC2, _ := svc.Send(context.Background(), SendInput{WorkerID: wkC2.ID, Prompt: "spoof test"})
	resC2, _, _, _ := svc.Wait(context.Background(), tC2.ID, ws.ID, 5*time.Second)
	snapC2, _ := svc.store.GetContextSnapshot(wkC2.ID)
	if resC2.State != TurnReconcile || snapC2.Status != SnapshotDeliveryUncertain {
		t.Fatalf("mismatched sessionId must not confirm delivery: turn=%s snap=%s", resC2.State, snapC2.Status)
	}

	// Valid turn_accepted -> delivered + promoted SID + completed!
	claudeMode = "valid_accept"
	wkC3, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	tC3, _ := svc.Send(context.Background(), SendInput{WorkerID: wkC3.ID, Prompt: "valid claude"})
	resC3, _, _, _ := svc.Wait(context.Background(), tC3.ID, ws.ID, 5*time.Second)
	snapC3, _ := svc.store.GetContextSnapshot(wkC3.ID)
	wC3Now, _ := svc.GetWorker(wkC3.ID, ws.ID)
	if resC3.State != TurnCompleted || snapC3.Status != SnapshotDelivered || wC3Now.NativeSessionID == "" {
		t.Fatalf("valid Claude accept expected completed+delivered+SID: turn=%s snap=%s sid=%q", resC3.State, snapC3.Status, wC3Now.NativeSessionID)
	}

	// Startup reverse-scan: Claude/DSH crashed with local t.NativeTurnID persisted AND another residual dispatched
	// snapshot whose turn is already terminal -> BOTH recovered to delivery_uncertain, terminal one purges body!
	wkCrash1, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	now := svc.now().UTC()
	crashTurn := Turn{ID: "turn_crash_claude", WorkerID: wkCrash1.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessClaudeCode, State: TurnRunning, NativeTurnID: "corr_turn_crash_claude", AccessMode: harnesses.AccessReadOnly, StartedAt: now, UpdatedAt: now}
	wkCrash1.State = WorkerRunning
	wkCrash1.ActiveTurnID = crashTurn.ID
	_ = svc.store.SaveTurnAndWorker(crashTurn, &wkCrash1)
	_, _ = svc.store.db.Exec(`UPDATE worker_context_snapshots SET status=?, attempt_turn_id=?, attempt_epoch=1, attempt_native_session_id='cand_sid_1' WHERE worker_id=?`, SnapshotDispatched, crashTurn.ID, wkCrash1.ID)

	wkCrash2, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	termTurn := Turn{ID: "turn_crash_term", WorkerID: wkCrash2.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessClaudeCode, State: TurnFailed, AccessMode: harnesses.AccessReadOnly, StartedAt: now, UpdatedAt: now, FinishedAt: &now}
	_ = svc.store.SaveTurn(termTurn)
	_, _ = svc.store.db.Exec(`UPDATE worker_context_snapshots SET status=?, attempt_turn_id=?, attempt_epoch=1, attempt_native_session_id='cand_sid_2' WHERE worker_id=?`, SnapshotDispatched, termTurn.ID, wkCrash2.ID)

	if err := svc.markInterruptedOnStartup(); err != nil {
		t.Fatalf("markInterruptedOnStartup: %v", err)
	}
	sc1, _ := svc.store.GetContextSnapshot(wkCrash1.ID)
	wc1, _ := svc.store.GetWorker(wkCrash1.ID)
	if sc1.Status != SnapshotDeliveryUncertain || wc1.NativeSessionID != "" {
		t.Fatalf("Claude crash with local NativeTurnID must recover to delivery_uncertain + empty SID: snap=%s sid=%q", sc1.Status, wc1.NativeSessionID)
	}
	sc2, _ := svc.store.GetContextSnapshot(wkCrash2.ID)
	if sc2.Status != SnapshotDeliveryUncertain || !sc2.BodyPurged || sc2.ByteLen != 0 {
		t.Fatalf("residual dispatched with terminal turn must recover to delivery_uncertain + purged body: %+v", sc2)
	}

	// Codex ReconcileTurn fallback via attempt_native_session_id with RevocationRequested -> marks delivered + promotes SID + TurnCancelledRevoked!
	wkRec, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	reconcileCorrID = "corr_codex_rec"
	recTurn := Turn{
		ID: "turn_codex_rec", WorkerID: wkRec.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		ClientCorrelationID: reconcileCorrID, State: TurnReconcile,
		RevocationRequested: true, RevocationReason: "caller revoked",
		AccessMode: harnesses.AccessReadOnly, StartedAt: now, UpdatedAt: now,
	}
	wkRec.State = WorkerReconcile
	wkRec.ActiveTurnID = recTurn.ID
	_ = svc.store.SaveTurnAndWorker(recTurn, &wkRec)
	_, _ = svc.store.db.Exec(`UPDATE worker_context_snapshots SET status=?, attempt_turn_id=?, attempt_epoch=1, attempt_native_session_id='thr_cand_codex' WHERE worker_id=?`, SnapshotDeliveryUncertain, recTurn.ID, wkRec.ID)

	reconciled, err := svc.ReconcileTurn(context.Background(), recTurn.ID)
	if err != nil {
		t.Fatalf("ReconcileTurn: %v", err)
	}
	if inspectedSID != "thr_cand_codex" || reconciled.State != TurnCancelledRevoked {
		t.Fatalf("expected fallback inspect on thr_cand_codex and TurnCancelledRevoked, got sid=%q state=%s", inspectedSID, reconciled.State)
	}
	sRec, _ := svc.store.GetContextSnapshot(wkRec.ID)
	wRecAfter, _ := svc.store.GetWorker(wkRec.ID)
	if sRec.Status != SnapshotDelivered || wRecAfter.NativeSessionID != "thr_cand_codex" {
		t.Fatalf("expected ReconcileTurn to commit delivered + promote SID, got snap=%s sid=%q", sRec.Status, wRecAfter.NativeSessionID)
	}

	// Breakpoint 5: pendingReconcile flush with contextAccepted=true commits delivered + promotes SID atomically.
	wkP5, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	tP5 := Turn{ID: "turn_p5", WorkerID: wkP5.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessClaudeCode, State: TurnRunning, AccessMode: harnesses.AccessReadOnly, StartedAt: now, UpdatedAt: now}
	wkP5.State = WorkerRunning
	wkP5.ActiveTurnID = tP5.ID
	_ = svc.store.SaveTurnAndWorker(tP5, &wkP5)
	_, _ = svc.store.db.Exec(`UPDATE worker_context_snapshots SET status=?, attempt_turn_id=?, attempt_epoch=1, attempt_native_session_id='sid_p5' WHERE worker_id=?`, SnapshotDispatched, tP5.ID, wkP5.ID)
	svc.mu.Lock()
	svc.contextDelivery.pendingReconcile[tP5.ID] = pendingReconcileInfo{
		turnID: tP5.ID, workerID: wkP5.ID, errCode: "state_persist_failed", errMsg: "transient io",
		contextAttempt: true, contextAccepted: true, attemptEpoch: 1, attemptNativeSID: "sid_p5", deliveredAt: now,
	}
	svc.mu.Unlock()
	if _, _, err := svc.flushPendingReconcile(tP5.ID); err != nil {
		t.Fatalf("flushPendingReconcile: %v", err)
	}
	sP5, _ := svc.store.GetContextSnapshot(wkP5.ID)
	wP5After, _ := svc.store.GetWorker(wkP5.ID)
	if sP5.Status != SnapshotDelivered || wP5After.NativeSessionID != "sid_p5" {
		t.Fatalf("Breakpoint 5 flush expected delivered + promoted SID, got snap=%s sid=%q", sP5.Status, wP5After.NativeSessionID)
	}
}

func TestDeepSeekSessionIDAndStopReasonGuards(t *testing.T) {
	// Direct adapter test verifying:
	// 1) session/update with mismatched sessionId is dropped and never emits turn_accepted.
	// 2) session/prompt response with missing/invalid stopReason fails with deepseek_invalid_response and never emits turn_accepted.
	// 3) session/update with matching sessionId emits turn_accepted bound to sessionID and attemptTurnID.
	var (
		mu       sync.Mutex
		accepted []AdapterEvent
	)
	sess := &acpSession{
		sessionID: "dsh_real_sid",
		active: &acpActiveTurn{
			turnID:        "corr_1",
			attemptTurnID: "turn_real_1",
			sessionID:     "dsh_real_sid",
			toolTitles:    map[string]string{},
			toolKinds:     map[string]string{},
			toolRawInputs: map[string]json.RawMessage{},
			done:          make(chan TurnOutcome, 1),
			onEvent: func(ev AdapterEvent) {
				if ev.Kind == "turn_accepted" {
					mu.Lock()
					accepted = append(accepted, ev)
					mu.Unlock()
				}
			},
		},
	}

	// Wrong sessionId -> ignored completely (no text appended, no turn_accepted).
	sess.handleSessionUpdate(sess.proc, json.RawMessage(`{"sessionId":"other_sid","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"evil"}}}`))
	if sess.active.answerBuf.Len() != 0 || len(accepted) != 0 {
		t.Fatalf("mismatched sessionId update leaked: buf=%q accepted=%d", sess.active.answerBuf.String(), len(accepted))
	}

	// Missing stopReason on session/prompt -> fails with deepseek_invalid_response, zero turn_accepted.
	act := sess.active
	replyCh := make(chan rpcReply, 1)
	replyCh <- rpcReply{result: json.RawMessage(`{}`)}
	sess.awaitPromptResponse(replyCh, act)
	out := <-act.done
	if out.State != TurnFailed || out.ErrorCode != "deepseek_invalid_response" || len(accepted) != 0 {
		t.Fatalf("missing stopReason must fail without acceptance: out=%+v accepted=%d", out, len(accepted))
	}

	// Matching sessionId -> emits turn_accepted bound to dsh_real_sid + turn_real_2.
	sess.active = &acpActiveTurn{
		turnID:        "corr_2",
		attemptTurnID: "turn_real_2",
		sessionID:     "dsh_real_sid",
		toolTitles:    map[string]string{},
		toolKinds:     map[string]string{},
		toolRawInputs: map[string]json.RawMessage{},
		done:          make(chan TurnOutcome, 1),
		onEvent: func(ev AdapterEvent) {
			if ev.Kind == "turn_accepted" {
				mu.Lock()
				accepted = append(accepted, ev)
				mu.Unlock()
			}
		},
	}
	sess.handleSessionUpdate(sess.proc, json.RawMessage(`{"sessionId":"dsh_real_sid","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking"}}}`))
	mu.Lock()
	defer mu.Unlock()
	if len(accepted) != 1 || accepted[0].NativeSessionID != "dsh_real_sid" || accepted[0].AttemptTurnID != "turn_real_2" {
		t.Fatalf("expected verified turn_accepted event, got %+v", accepted)
	}
}
