package workers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// TestR3P13IdleResidentEvictedWhenManualPathChanges verifies that when a worker
// has an idle resident started under executable A and ManualPath is updated to B,
// the next Send evicts the old resident and starts a fresh process using B.
func TestR3P13IdleResidentEvictedWhenManualPathChanges(t *testing.T) {
	var (
		mu         sync.Mutex
		openedExes []string
		closedSIDs []string
	)
	codexA := &fakeAdapter{
		openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
			mu.Lock()
			openedExes = append(openedExes, spec.Executable)
			idx := len(openedExes)
			mu.Unlock()
			sid := spec.NativeSessionID
			if sid == "" {
				sid = "sid_manual_path_" + itoa(idx)
			}
			return ThreadHandle{Key: spec.WorkerID + ":" + itoa(idx), NativeSessionID: sid}, nil
		},
		closeFn: func(handle ThreadHandle) error {
			mu.Lock()
			closedSIDs = append(closedSIDs, handle.Key)
			mu.Unlock()
			return nil
		},
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			ch := make(chan TurnOutcome, 1)
			ch <- TurnOutcome{
				State:        TurnCompleted,
				NativeTurnID: "nt_" + spec.AttemptTurnID,
				Items:        []NativeItem{{Type: "agentMessage", Phase: "final_answer", Text: "ok from " + handle.Key}},
			}
			return "nt_" + spec.AttemptTurnID, ch, nil
		},
	}
	svc, hs, ws, _ := setupContextTestEnv(t, codexA)
	exe1 := filepath.Join(t.TempDir(), "codex-old.exe")
	exe2 := filepath.Join(t.TempDir(), "codex-new.exe")
	_ = os.WriteFile(exe1, []byte("old"), 0600)
	_ = os.WriteFile(exe2, []byte("new"), 0600)
	tr := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &tr, ManualPath: &exe1}); err != nil {
		t.Fatal(err)
	}

	wk, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "first turn"})
	if err != nil {
		t.Fatal(err)
	}
	res1, _, _, err := svc.Wait(context.Background(), t1.ID, ws.ID, 3*time.Second)
	if err != nil || res1.State != TurnCompleted {
		t.Fatalf("turn 1 failed: state=%s err=%v", res1.State, err)
	}

	// Update ManualPath to exe2 while the resident from exe1 is idle in s.residents!
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &tr, ManualPath: &exe2}); err != nil {
		t.Fatal(err)
	}
	t2, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "second turn"})
	if err != nil {
		t.Fatal(err)
	}
	res2, _, _, err := svc.Wait(context.Background(), t2.ID, ws.ID, 3*time.Second)
	if err != nil || res2.State != TurnCompleted {
		t.Fatalf("turn 2 failed: state=%s err=%v", res2.State, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(openedExes) != 2 || openedExes[0] != exe1 || openedExes[1] != exe2 {
		t.Fatalf("expected idle resident evicted and reopened with [%s, %s], got %v", exe1, exe2, openedExes)
	}
	if len(closedSIDs) == 0 {
		t.Fatal("expected stale resident handle from exe1 to be closed on eviction")
	}
}

// TestR3P14ClaudeStrictBlockValidationAndResultAckBeforeBlocked verifies that
// Claude rejects empty thinking/tool_use/unknown blocks as turn_accepted AND
// emits turn_accepted on explicit is_error=false result even when blocked/interrupted.
func TestR3P14ClaudeStrictBlockValidationAndResultAckBeforeBlocked(t *testing.T) {
	var accepted atomic.Int32
	p := newPipeFakeProc()
	cs := &claudeSession{
		proc:      p,
		sessionID: "cl_sid_strict",
		active: &claudeActiveTurn{
			attemptTurnID: "turn_cl_strict",
			onEvent: func(ev AdapterEvent) {
				if ev.Kind == "turn_accepted" {
					accepted.Add(1)
				}
			},
		},
	}
	// Empty thinking, empty tool_use, and unknown block with msg ID must NOT emit turn_accepted.
	cs.handleAssistant(p, json.RawMessage(`{"id":"m1","content":[{"type":"thinking"}]}`), true)
	cs.handleAssistant(p, json.RawMessage(`{"id":"m2","content":[{"type":"tool_use"}]}`), true)
	cs.handleAssistant(p, json.RawMessage(`{"id":"m3","content":[{"type":"tool_use","name":"Read"}]}`), true)
	cs.handleAssistant(p, json.RawMessage(`{"id":"m4","content":[{"type":"unknown_empty"}]}`), true)
	if accepted.Load() != 0 {
		t.Fatalf("empty/unknown Claude assistant blocks must NOT emit turn_accepted, got %d", accepted.Load())
	}
	// Valid thinking block with text DOES emit turn_accepted.
	cs.handleAssistant(p, json.RawMessage(`{"id":"m5","content":[{"type":"thinking","thinking":"analyzing code"}]}`), true)
	if accepted.Load() != 1 {
		t.Fatalf("valid thinking block should emit turn_accepted once, got %d", accepted.Load())
	}

	// Explicit is_error=false matching result MUST emit turn_accepted even when active.blockedCode != "".
	var resAccepted atomic.Int32
	act := &claudeActiveTurn{
		turnID:        "ct_blocked",
		attemptTurnID: "turn_cl_blocked",
		blockedCode:   TurnBlockedApproval,
		blockedMsg:    "blocked",
		done:          make(chan TurnOutcome, 1),
		onEvent: func(ev AdapterEvent) {
			if ev.Kind == "turn_accepted" {
				resAccepted.Add(1)
			}
		},
	}
	cs.active = act
	cs.handleResult(p, "success", false, true, "partial", nil, true)
	out := <-act.done
	if out.State != TurnBlockedApproval || resAccepted.Load() != 1 {
		t.Fatalf("expected TurnBlockedApproval with turn_accepted=1 on matching is_error=false result, got state=%s accepted=%d", out.State, resAccepted.Load())
	}
}

// TestR3P12RevokedNonCompletedTurnAndPersistFailurePreserveRevocation verifies:
// (1) concurrent revocation with TurnFailed pivots to TurnCancelledRevoked with zero partial output readable;
// (2) SaveResultText failure during concurrent revocation records revoked=true in pendingReconcile.
func TestR3P12RevokedNonCompletedTurnAndPersistFailurePreserveRevocation(t *testing.T) {
	svc, hs, ws, _ := setupContextTestEnv(t, &fakeAdapter{})
	tr := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessAntigravity, CollabCallerEnabled: &tr}); err != nil {
		t.Fatal(err)
	}
	tok, _ := hs.CallerTokenForTest(harnesses.HarnessAntigravity)
	p, ok, err := hs.AuthenticateCaller(tok)
	if err != nil || !ok {
		t.Fatalf("auth caller: ok=%v err=%v", ok, err)
	}

	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly,
		CallerID: p.CallerID, CollabCallerEpoch: p.CollabCallerEpoch,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tRow := Turn{
		ID: "turn_r3p12_partial", WorkerID: wk.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		AccessMode: harnesses.AccessReadOnly, CallerID: p.CallerID, State: TurnRunning, StartedAt: now, UpdatedAt: now,
	}
	wk.State = WorkerRunning
	wk.ActiveTurnID = tRow.ID
	if err := svc.store.SaveTurnAndWorker(tRow, &wk); err != nil {
		t.Fatal(err)
	}
	rt := &runningTurn{
		turnID: tRow.ID, workerID: wk.ID, workspaceID: ws.ID, harnessID: harnesses.HarnessCodex,
		accessMode: harnesses.AccessReadOnly, callerID: p.CallerID, callerEpoch: p.CollabCallerEpoch,
	}
	// Rotate credential concurrently while turn fails with partial output!
	if _, err := hs.IssueCallerCredential(harnesses.HarnessAntigravity); err != nil {
		t.Fatal(err)
	}
	committed, err := svc.finalizeTurn(rt, &wk, &tRow, TurnFailed, []NativeItem{
		{Type: "agentMessage", Phase: "partial_answer", Text: "PARTIAL_SHOULD_NOT_LEAK"},
	}, "boom", "failed")
	if err != nil || !committed {
		t.Fatalf("finalizeTurn failed: committed=%v err=%v", committed, err)
	}
	if tRow.State != TurnCancelledRevoked || tRow.PartialOutput != "" || tRow.ResultBytes != 0 {
		t.Fatalf("expected TurnCancelledRevoked with zero partial output, got state=%s partial=%q bytes=%d", tRow.State, tRow.PartialOutput, tRow.ResultBytes)
	}
	page, err := svc.ReadResult(tRow.ID, ws.ID, 0, 4096)
	if err != nil || page.Text != "" || page.PartialOutput != "" {
		t.Fatalf("ReadResult leaked partial output for revoked turn: %+v err=%v", page, err)
	}

	// (2) SaveResultText failure while revoked MUST record revoked=true in pendingReconcile!
	t2 := Turn{
		ID: "turn_r3p12_savefail", WorkerID: wk.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		AccessMode: harnesses.AccessReadOnly, CallerID: p.CallerID, State: TurnRunning, StartedAt: now, UpdatedAt: now,
	}
	wk.State = WorkerRunning
	wk.ActiveTurnID = t2.ID
	_ = svc.store.SaveTurnAndWorker(t2, &wk)
	rt2 := &runningTurn{
		turnID: t2.ID, workerID: wk.ID, workspaceID: ws.ID, harnessID: harnesses.HarnessCodex,
		accessMode: harnesses.AccessReadOnly, callerID: p.CallerID, callerEpoch: p.CollabCallerEpoch,
	}
	if _, err := svc.store.db.Exec(`CREATE TRIGGER fail_save_res BEFORE INSERT ON turn_results BEGIN SELECT RAISE(ABORT, 'disk full'); END;`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.finalizeTurn(rt2, &wk, &t2, TurnCompleted, []NativeItem{
		{Type: "agentMessage", Phase: "final_answer", Text: "should not publish"},
	}, "", ""); err == nil {
		t.Fatal("expected SaveResultText error")
	}
	_, _ = svc.store.db.Exec(`DROP TRIGGER fail_save_res`)
	svc.mu.Lock()
	pr, ok := svc.pendingReconcile[t2.ID]
	svc.mu.Unlock()
	if !ok || !pr.revoked {
		t.Fatalf("expected pendingReconcile to record revoked=true on SaveResultText failure, got ok=%v pr=%+v", ok, pr)
	}
}

// TestR3P18WorkerReaderSingleSnapshotExcludesFallbackAndHonorsCommitCtx verifies:
// (1) WorkerReader excludes fallback_last_candidate_assistant_message answers (exports only final_answer);
// (2) WorkerReader reads via readDB without blocking on Store.mu;
// (3) CreateWorkerWithSnapshot honors ctx timeout while waiting for Store.mu.
func TestR3P18WorkerReaderSingleSnapshotExcludesFallbackAndHonorsCommitCtx(t *testing.T) {
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{})
	now := time.Now().UTC()
	src, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly})
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1: completed with fallback_last_candidate_assistant_message -> prompt kept, fallback answer MUST NOT export!
	t1 := Turn{
		ID: "turn_fb_only", WorkerID: src.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		TurnSeq: 1, State: TurnCompleted, AnswerAvailable: true, AnswerSource: AnswerSourceFallback,
		PromptBytes: 16, StartedAt: now, UpdatedAt: now,
	}
	if _, _, err := svc.store.SaveNewTurnWithSnapshotCheck(t1, nil, "KEEP_PROMPT_1", now); err != nil {
		t.Fatal(err)
	}
	if n, _, err := svc.store.SaveResultText(t1.ID, "FALLBACK_ANSWER_MUST_NOT_EXPORT", now); err == nil {
		t1.ResultBytes = n
		_ = svc.store.SaveTurn(t1)
	}

	// Turn 2: completed with final_answer -> both prompt and final_answer export!
	t2 := Turn{
		ID: "turn_final_ok", WorkerID: src.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		TurnSeq: 2, State: TurnCompleted, AnswerAvailable: true, AnswerSource: AnswerSourceFinal,
		PromptBytes: 16, StartedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second),
	}
	if _, _, err := svc.store.SaveNewTurnWithSnapshotCheck(t2, nil, "KEEP_PROMPT_2", now); err != nil {
		t.Fatal(err)
	}
	if n, _, err := svc.store.SaveResultText(t2.ID, "FINAL_ANSWER_OK", now); err == nil {
		t2.ResultBytes = n
		_ = svc.store.SaveTurn(t2)
	}

	// Hold Store.mu exclusively while testing BOTH:
	// (a) ReadCompletedTurnsForContext still succeeds immediately via dedicated readDB!
	// (b) CreateWorkerWithSnapshot honors short ctx timeout on LockContext!
	svc.store.mu.Lock()
	defer svc.store.mu.Unlock()

	readRes, err := svc.store.ReadCompletedTurnsForContext(context.Background(), src.ID, 10)
	if err != nil {
		t.Fatalf("ReadCompletedTurnsForContext blocked or failed while Store.mu held: %v", err)
	}
	if len(readRes.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(readRes.Rows))
	}
	if readRes.Rows[0].PromptText != "KEEP_PROMPT_1" || readRes.Rows[0].AnswerText != "" {
		t.Fatalf("fallback answer MUST NOT be exported by WorkerReader: got prompt=%q answer=%q", readRes.Rows[0].PromptText, readRes.Rows[0].AnswerText)
	}
	if readRes.Rows[1].AnswerText != "FINAL_ANSWER_OK" {
		t.Fatalf("expected final_answer exported, got %q", readRes.Rows[1].AnswerText)
	}

	shortCtx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_, _, _, _, cErr := svc.store.CreateWorkerWithSnapshot(shortCtx, Worker{ID: "wkr_ctx_to", WorkspaceID: ws.ID}, nil, now, nil)
	if !errors.Is(cErr, context.DeadlineExceeded) {
		t.Fatalf("expected CreateWorkerWithSnapshot to fail context.DeadlineExceeded when Store.mu held past deadline, got %v", cErr)
	}
}

type blockingStdinProc struct {
	stdin  *blockingWriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
	killed atomic.Bool
	outW   *io.PipeWriter
	errW   *io.PipeWriter
}

type blockingWriteCloser struct {
	writeStarted chan struct{}
	startOnce    sync.Once
	closed       chan struct{}
	closeOnce    sync.Once
}

func (b *blockingWriteCloser) Write(p []byte) (int, error) {
	b.startOnce.Do(func() { close(b.writeStarted) })
	<-b.closed
	return 0, io.ErrClosedPipe
}

func (b *blockingWriteCloser) Close() error {
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}

func (p *blockingStdinProc) Stdin() io.WriteCloser { return p.stdin }
func (p *blockingStdinProc) Stdout() io.ReadCloser { return p.stdout }
func (p *blockingStdinProc) Stderr() io.ReadCloser { return p.stderr }
func (p *blockingStdinProc) Done() <-chan struct{} { return p.stdin.closed }
func (p *blockingStdinProc) Wait() error           { <-p.stdin.closed; return errors.New("killed") }
func (p *blockingStdinProc) Kill() error {
	p.killed.Store(true)
	_ = p.stdin.Close()
	_ = p.outW.Close()
	_ = p.errW.Close()
	return nil
}

// TestR3P110CodexProbeBlockedStdinWriteCancelledByClose verifies that when a real
// CodexAdapter candidate-SID reconcile probe blocks synchronously in stdin Write,
// Service.Close cancels probeCtx, kills the spawned process, unblocks stdin Write,
// drains s.wg, and closes the store cleanly without hanging.
func TestR3P110CodexProbeBlockedStdinWriteCancelledByClose(t *testing.T) {
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	bp := &blockingStdinProc{
		stdin: &blockingWriteCloser{
			writeStarted: make(chan struct{}),
			closed:       make(chan struct{}),
		},
		stdout: outR,
		stderr: errR,
		outW:   outW,
		errW:   errW,
	}
	codexA := &CodexAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			return bp, nil
		},
	}
	svc, hs, ws, _ := setupContextTestEnv(t, codexA)
	fakeExe := filepath.Join(t.TempDir(), "codex-stub.exe")
	_ = os.WriteFile(fakeExe, []byte("stub"), 0600)
	tr := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &tr, ManualPath: &fakeExe}); err != nil {
		t.Fatal(err)
	}
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "probe topic", "probe ans")
	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tRow := Turn{
		ID: "turn_probe_blocked_write", WorkerID: wk.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		State: TurnReconcile, ClientCorrelationID: "corr_probe_block", StartedAt: now, UpdatedAt: now,
	}
	wk.State = WorkerReconcile
	wk.ActiveTurnID = tRow.ID
	if err := svc.store.SaveTurnAndWorker(tRow, &wk); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.db.Exec(`UPDATE worker_context_snapshots SET status=?, attempt_turn_id=?, attempt_epoch=1, attempt_native_session_id=? WHERE worker_id=?`,
		SnapshotDeliveryUncertain, tRow.ID, "cand_sid_blocked", wk.ID); err != nil {
		t.Fatal(err)
	}

	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		_, _ = svc.ReconcileTurn(context.Background(), tRow.ID)
	}()

	// Wait until CodexAdapter.OpenThread is ACTUALLY blocked inside synchronous stdin Write!
	select {
	case <-bp.stdin.writeStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for candidate-SID probe to block on stdin Write")
	}

	closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := svc.Close(closeCtx); err != nil {
		t.Fatalf("Service.Close hung or failed on blocked-write candidate-SID probe: %v", err)
	}
	if !bp.killed.Load() {
		t.Fatal("expected blocked-write probe process to be killed on Service.Close")
	}
	<-probeDone
}

// TestFinal1ClaudeWrongSessionFramesDroppedBeforeMutatingActive verifies that
// once a Claude turn has a target sessionID, explicit wrong-session assistant
// and result frames are dropped completely without mutating or finishing s.active.
func TestFinal1ClaudeWrongSessionFramesDroppedBeforeMutatingActive(t *testing.T) {
	proc := &blockingStdinProc{}
	var (
		mu          sync.Mutex
		acceptedCnt int
		events      []AdapterEvent
	)
	active := &claudeActiveTurn{
		turnID:        "clt_real",
		attemptTurnID: "turn_real",
		sessionID:     "cl_sid_real",
		done:          make(chan TurnOutcome, 1),
		onEvent: func(ev AdapterEvent) {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, ev)
			if ev.Kind == "turn_accepted" {
				acceptedCnt++
			}
		},
	}
	sess := &claudeSession{
		proc:      proc,
		sessionID: "cl_sid_real",
		active:    active,
		pending:   map[string]chan claudeControlReply{},
	}

	// 1. Correct session message_start confirms turn_accepted.
	sess.handleLine(proc, `{"type":"stream_event","session_id":"cl_sid_real","event":{"type":"message_start"}}`)
	mu.Lock()
	gotAcc := acceptedCnt
	mu.Unlock()
	if gotAcc != 1 {
		t.Fatalf("expected turn_accepted=1 after matching message_start, got %d", gotAcc)
	}

	// 2. Explicit wrong-session assistant & result frames must be ignored completely.
	sess.handleLine(proc, `{"type":"assistant","session_id":"cl_sid_other","message":{"id":"m_wrong","content":[{"type":"text","text":"WRONG_SESSION_TEXT"}]}}`)
	sess.handleLine(proc, `{"type":"result","session_id":"cl_sid_other","subtype":"success","is_error":false,"result":"WRONG_SESSION_ANSWER"}`)

	sess.mu.Lock()
	stillActive := sess.active == active
	itemCount := len(active.items)
	sess.mu.Unlock()
	if !stillActive {
		t.Fatal("wrong-session result must not clear s.active")
	}
	if itemCount != 0 {
		t.Fatalf("wrong-session assistant/result mutated active.items: %+v", active.items)
	}
	select {
	case out := <-active.done:
		t.Fatalf("wrong-session result must not finish active turn, got %+v", out)
	default:
	}
	mu.Lock()
	for _, ev := range events {
		if strings.Contains(ev.Summary, "WRONG_SESSION") || (ev.Item != nil && strings.Contains(ev.Item.Text, "WRONG_SESSION")) {
			mu.Unlock()
			t.Fatalf("wrong-session frame leaked event: %+v", ev)
		}
	}
	mu.Unlock()

	// 3. Matching session result completes the turn cleanly with its own answer.
	sess.handleLine(proc, `{"type":"result","session_id":"cl_sid_real","subtype":"success","is_error":false,"result":"REAL_SESSION_ANSWER"}`)
	select {
	case out := <-active.done:
		if out.State != TurnCompleted {
			t.Fatalf("expected TurnCompleted, got %+v", out)
		}
		ans, _, avail, _ := SelectFinalAnswer(out.State, out.Items)
		if !avail || ans != "REAL_SESSION_ANSWER" {
			t.Fatalf("unexpected final answer: avail=%v ans=%q items=%+v", avail, ans, out.Items)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for matching session result to finish turn")
	}
}

// TestFinal3EnterReconciliationAtomicRevocationMerge verifies that
// enterReconciliationInternal captures live policy revocation atomically inside
// the same critical section that commits TurnReconcile or queues pendingReconcile,
// so subsequent native reconciliation can never promote a revoked turn to completed.
func TestFinal3EnterReconciliationAtomicRevocationMerge(t *testing.T) {
	codexA := &fakeAdapter{
		openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
			return ThreadHandle{Key: spec.WorkerID + ":sid", NativeSessionID: spec.NativeSessionID}, nil
		},
		inspectFn: func(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
			corr := "corr_rev_a"
			if handle.NativeSessionID == "sid_reconcile_b" {
				corr = "corr_rev_b"
			} else if handle.NativeSessionID == "sid_reconcile_c" {
				corr = "corr_rev_c"
			}
			return []NativeTurnRecord{{
				NativeTurnID: "nt_late_ok_" + corr,
				Status:       TurnCompleted,
				Items: []NativeItem{
					{ItemID: "u1", Type: "userMessage", ClientID: corr},
					{ItemID: "i1", Type: "agentMessage", Phase: "final_answer", Text: "MUST_NOT_PUBLISH"},
				},
			}}, nil
		},
	}
	svc, hs, ws, _ := setupContextTestEnv(t, codexA)
	tr := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		CollabCallerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	tok1, err := hs.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	p1, ok, err := hs.AuthenticateCaller(tok1)
	if err != nil || !ok {
		t.Fatalf("AuthenticateCaller 1: ok=%v err=%v", ok, err)
	}

	// Subtest A: normal DB commit path in enterReconciliationInternal merges live policy revocation.
	wkA, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	wkA.NativeSessionID = "sid_reconcile_a"
	tA := Turn{
		ID: "turn_reconcile_rev_a", WorkerID: wkA.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		State: TurnRunning, ClientCorrelationID: "corr_rev_a", StartedAt: now, UpdatedAt: now,
	}
	wkA.State = WorkerRunning
	wkA.ActiveTurnID = tA.ID
	if err := svc.store.SaveTurnAndWorker(tA, &wkA); err != nil {
		t.Fatal(err)
	}
	rtA := &runningTurn{
		turnID:      tA.ID,
		workerID:    wkA.ID,
		workspaceID: ws.ID,
		harnessID:   harnesses.HarnessCodex,
		accessMode:  harnesses.AccessReadOnly,
		callerID:    p1.CallerID,
		callerEpoch: p1.CollabCallerEpoch,
		cancelCh:    make(chan struct{}),
	}
	svc.mu.Lock()
	svc.activeTurns[tA.ID] = rtA
	svc.workerTurn[wkA.ID] = tA.ID
	svc.mu.Unlock()

	// Simulate revocation arriving AFTER enterReconciliationInternal starts (via s.now hook)
	// and BEFORE commitReconciliationWithEffectiveRevocation acquires s.mu to commit TurnReconcile.
	var rotErr error
	origNow := svc.now
	rotatedA := false
	svc.now = func() time.Time {
		if !rotatedA {
			rotatedA = true
			_, rotErr = hs.IssueCallerCredential(harnesses.HarnessAntigravity)
		}
		return origNow()
	}
	err = svc.enterReconciliationInternal(rtA, &wkA, &tA, "stream_lost", "stream disconnected", false)
	svc.now = origNow
	if rotErr != nil {
		t.Fatalf("IssueCallerCredential A: %v", rotErr)
	}
	if err != nil {
		t.Fatalf("enterReconciliationInternal A: %v", err)
	}
	tok2, err := hs.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	p2, ok, err := hs.AuthenticateCaller(tok2)
	if err != nil || !ok {
		t.Fatalf("AuthenticateCaller 2: ok=%v err=%v", ok, err)
	}
	svc.releaseTurnLocks(rtA)
	persistedA, err := svc.store.GetTurn(tA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persistedA.State != TurnReconcile || !persistedA.RevocationRequested {
		t.Fatalf("expected TurnReconcile with RevocationRequested=true, got %+v", persistedA)
	}
	recA, err := svc.ReconcileTurn(context.Background(), tA.ID)
	if err != nil {
		t.Fatalf("ReconcileTurn A: %v", err)
	}
	if recA.NativeTurnID != "nt_late_ok_corr_rev_a" || recA.State != TurnCancelledRevoked || recA.AnswerAvailable {
		t.Fatalf("expected revoked reconcile outcome with no answer, got %+v", recA)
	}

	// Subtest B: DB persist failure path records revoked=true atomically in pendingReconcile
	// even when policy rotated without rtB.revoked being pre-set, and preserves it through ReconcileTurn.
	wkB, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	wkB.NativeSessionID = "sid_reconcile_b"
	tB := Turn{
		ID: "turn_reconcile_rev_b", WorkerID: wkB.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		State: TurnRunning, ClientCorrelationID: "corr_rev_b", StartedAt: now, UpdatedAt: now,
	}
	wkB.State = WorkerRunning
	wkB.ActiveTurnID = tB.ID
	if err := svc.store.SaveTurnAndWorker(tB, &wkB); err != nil {
		t.Fatal(err)
	}
	// Rotate policy BEFORE inserting rtB into activeTurns so rtB.revoked stays false and
	// WithCollabPolicyAdmit inside commitReconciliationWithEffectiveRevocation must detect the stale epoch.
	if _, err := hs.IssueCallerCredential(harnesses.HarnessAntigravity); err != nil {
		t.Fatal(err)
	}
	rtB := &runningTurn{
		turnID:      tB.ID,
		workerID:    wkB.ID,
		workspaceID: ws.ID,
		harnessID:   harnesses.HarnessCodex,
		accessMode:  harnesses.AccessReadOnly,
		callerID:    p2.CallerID,
		callerEpoch: p2.CollabCallerEpoch,
		cancelCh:    make(chan struct{}),
	}
	svc.mu.Lock()
	svc.activeTurns[tB.ID] = rtB
	svc.workerTurn[wkB.ID] = tB.ID
	svc.mu.Unlock()

	if _, err := svc.store.db.Exec(`CREATE TRIGGER fail_turns_upd_rev_b BEFORE UPDATE ON turns WHEN NEW.turn_id='turn_reconcile_rev_b' BEGIN SELECT RAISE(ABORT, 'inject persist fail'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := svc.enterReconciliationInternal(rtB, &wkB, &tB, "stream_lost", "stream disconnected", false); err == nil {
		t.Fatal("expected injected DB failure in enterReconciliationInternal B")
	}
	svc.mu.Lock()
	prB, ok := svc.pendingReconcile[tB.ID]
	svc.mu.Unlock()
	if !ok || !prB.revoked {
		t.Fatalf("expected pendingReconcile to record revoked=true atomically, got ok=%v pr=%+v", ok, prB)
	}
	if _, err := svc.store.db.Exec(`DROP TRIGGER fail_turns_upd_rev_b`); err != nil {
		t.Fatal(err)
	}
	svc.releaseTurnLocks(rtB)
	recB, err := svc.ReconcileTurn(context.Background(), tB.ID)
	if err != nil {
		t.Fatalf("ReconcileTurn B: %v", err)
	}
	if recB.NativeTurnID != "nt_late_ok_corr_rev_b" || recB.State != TurnCancelledRevoked || recB.AnswerAvailable {
		t.Fatalf("expected revoked reconcile after flushing pendingReconcile, got %+v", recB)
	}

	// Subtest C: TurnReconcile commits cleanly with RevocationRequested=false, THEN
	// caller collaboration is revoked while rtC is still in activeTurns before runner exits.
	// Concurrent ReconcileTurn must wait for runner exit and observe synced RevocationRequested=true.
	tok3, err := hs.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	p3, ok, err := hs.AuthenticateCaller(tok3)
	if err != nil || !ok {
		t.Fatalf("AuthenticateCaller 3: ok=%v err=%v", ok, err)
	}
	wkC, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	wkC.NativeSessionID = "sid_reconcile_c"
	tC := Turn{
		ID: "turn_reconcile_rev_c", WorkerID: wkC.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		State: TurnRunning, ClientCorrelationID: "corr_rev_c", StartedAt: now, UpdatedAt: now,
	}
	wkC.State = WorkerRunning
	wkC.ActiveTurnID = tC.ID
	if err := svc.store.SaveTurnAndWorker(tC, &wkC); err != nil {
		t.Fatal(err)
	}
	rtC := &runningTurn{
		turnID:      tC.ID,
		workerID:    wkC.ID,
		workspaceID: ws.ID,
		harnessID:   harnesses.HarnessCodex,
		accessMode:  harnesses.AccessReadOnly,
		callerID:    p3.CallerID,
		callerEpoch: p3.CollabCallerEpoch,
		cancelCh:    make(chan struct{}),
		doneCh:      make(chan struct{}),
	}
	svc.mu.Lock()
	svc.activeTurns[tC.ID] = rtC
	svc.workerTurn[wkC.ID] = tC.ID
	svc.mu.Unlock()

	if err := svc.enterReconciliationInternal(rtC, &wkC, &tC, "stream_lost", "stream disconnected", false); err != nil {
		t.Fatalf("enterReconciliationInternal C: %v", err)
	}
	persistedC, err := svc.store.GetTurn(tC.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persistedC.State != TurnReconcile || persistedC.RevocationRequested {
		t.Fatalf("expected persisted TurnReconcile with RevocationRequested=false before late revoke, got %+v", persistedC)
	}

	// Start concurrent ReconcileTurn while runner is still exiting; it MUST wait on rtC.doneCh.
	type recRes struct {
		turn Turn
		err  error
	}
	recCh := make(chan recRes, 1)
	go func() {
		rt, rErr := svc.ReconcileTurn(context.Background(), tC.ID)
		recCh <- recRes{turn: rt, err: rErr}
	}()
	select {
	case early := <-recCh:
		t.Fatalf("ReconcileTurn must wait for active runner exit before publishing, got %+v", early)
	case <-time.After(80 * time.Millisecond):
	}

	// Revoke caller collaboration while rtC is still in activeTurns (post-DB-commit, pre-exit window).
	fl := false
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		CollabCallerEnabled: &fl,
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate runTurn deferred exit sequence: releaseTurnLocks syncs revocation to DB, then closes doneCh.
	svc.releaseTurnLocks(rtC)
	close(rtC.doneCh)

	select {
	case res := <-recCh:
		if res.err != nil {
			t.Fatalf("ReconcileTurn C: %v", res.err)
		}
		if res.turn.NativeTurnID != "nt_late_ok_corr_rev_c" || res.turn.State != TurnCancelledRevoked || res.turn.AnswerAvailable {
			t.Fatalf("expected revoked reconcile after post-commit pre-exit revoke, got %+v", res.turn)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ReconcileTurn C after runner exit")
	}
}

// TestFinal4ServiceCloseReturnsErrorWhenFinalLateAckFlushFails verifies that
// normal drained Service.Close surfaces an error when the final pendingLateAcks
// flush still fails against the store instead of returning nil.
func TestFinal4ServiceCloseReturnsErrorWhenFinalLateAckFlushFails(t *testing.T) {
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{})
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "late ack close", "late ack ans")
	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tRow := Turn{
		ID: "turn_late_close_fail", WorkerID: wk.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		State: TurnReconcile, StartedAt: now, UpdatedAt: now,
	}
	wk.State = WorkerReconcile
	wk.ActiveTurnID = tRow.ID
	if err := svc.store.SaveTurnAndWorker(tRow, &wk); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.db.Exec(`UPDATE worker_context_snapshots SET status=?, attempt_turn_id=?, attempt_epoch=1, attempt_native_session_id=? WHERE worker_id=?`,
		SnapshotDeliveryUncertain, tRow.ID, "sid_late_close", wk.ID); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.pendingLateAcks["turn_late_close_fail"] = pendingLateAckInfo{
		workerID:     wk.ID,
		turnID:       "turn_late_close_fail",
		attemptEpoch: 1,
		deliveredAt:  now,
	}
	svc.mu.Unlock()
	if _, err := svc.store.db.Exec(`CREATE TRIGGER fail_snap_upd_on_close BEFORE UPDATE ON worker_context_snapshots BEGIN SELECT RAISE(ABORT, 'inject close late ack fail'); END;`); err != nil {
		t.Fatal(err)
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = svc.Close(closeCtx)
	if err == nil || !strings.Contains(err.Error(), "flush late ack turn_late_close_fail") {
		t.Fatalf("expected Service.Close to surface final late ACK flush error, got %v", err)
	}
}
