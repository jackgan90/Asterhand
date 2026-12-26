package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// TestP01FirstTurnCancelRetainsWriteLockWhenForceKillFailsAfterNormalOutcome verifies
// that when a Claude/DSH Turn 1 cancel receives a normal non-LocalClose outcome before
// turn_accepted, Service MUST explicitly ForceKill the resident process BEFORE releasing
// the worktree write lock, retaining the lock if ForceKill fails.
func TestP01FirstTurnCancelRetainsWriteLockWhenForceKillFailsAfterNormalOutcome(t *testing.T) {
	started := make(chan struct{})
	interruptSeen := make(chan struct{})
	var forceKillCalled atomic.Int32
	claudeA := &multiHarnessAdapter{
		id: harnesses.HarnessClaudeCode,
		fakeAdapter: fakeAdapter{
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				ch := make(chan TurnOutcome, 1)
				close(started)
				go func() {
					<-interruptSeen
					// Normal outcome with LocalClose == false (resident process STILL ALIVE!) and NO turn_accepted!
					ch <- TurnOutcome{State: TurnInterrupted, NativeTurnID: spec.ClientCorrelationID, ErrorCode: "cancelled", LocalClose: false}
				}()
				return spec.ClientCorrelationID, ch, nil
			},
			interruptFn: func(ctx context.Context, handle ThreadHandle, nativeTurnID string) error {
				select {
				case <-interruptSeen:
				default:
					close(interruptSeen)
				}
				return nil
			},
			forceKillFn: func(handle ThreadHandle) error {
				forceKillCalled.Add(1)
				return ErrProcessStopUnconfirmed
			},
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{}, claudeA)
	svc.SetBudgets(Budgets{InterruptGrace: 200 * time.Millisecond})
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "P0-1 topic", "P0-1 answer")

	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessClaudeCode,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessWorkspaceWrite,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessClaudeCode,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "write task"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	_, _ = svc.Cancel(context.Background(), t1.ID, ws.ID)
	cur, _ := svc.GetTurn(t1.ID, ws.ID)
	if forceKillCalled.Load() == 0 {
		t.Fatal("expected ForceKill to be called before Breakpoint 3 adjudication")
	}
	if cur.State != TurnReconcile || cur.ErrorCode != "process_stop_unconfirmed" || !cur.WriteLockRetained {
		t.Fatalf("expected process_stop_unconfirmed with retained write lock, got state=%s code=%s retained=%v", cur.State, cur.ErrorCode, cur.WriteLockRetained)
	}
	if _, err := svc.Send(context.Background(), SendInput{WorkerID: peer.ID, Prompt: "peer write"}); testErrCode(err) != "worktree_busy" {
		t.Fatalf("peer writer MUST be blocked by retained lock, got %v", err)
	}
}

// TestP02StaleReconcileDoesNotEvictNextTurnsResident verifies that a stale Codex
// ReconcileTurn probing an old candidate SID cannot reuse, evict, or close a live
// resident opened by a newer turn after ResolveTurn (Branch C).
func TestP02StaleReconcileDoesNotEvictNextTurnsResident(t *testing.T) {
	var (
		mu             sync.Mutex
		closedHandles  []string
		openSeq        int
		turn2Resident  string
		allowTurn2Done = make(chan struct{})
	)
	codexA := &multiHarnessAdapter{
		id: harnesses.HarnessCodex,
		fakeAdapter: fakeAdapter{
			openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
				mu.Lock()
				openSeq++
				sid := spec.NativeSessionID
				if sid == "" {
					sid = fmt.Sprintf("sid_%d", openSeq)
				}
				if openSeq == 2 {
					turn2Resident = sid
				}
				mu.Unlock()
				return ThreadHandle{Key: spec.WorkerID + ":" + sid, NativeSessionID: sid, ProcessRef: sid}, nil
			},
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				if handle.NativeSessionID == "sid_1" {
					return "", nil, errors.New("post-write EOF")
				}
				ch := make(chan TurnOutcome, 1)
				go func() {
					<-allowTurn2Done
					ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: "nt_2", Items: []NativeItem{{ItemID: "a2", Type: "agentMessage", Phase: "final_answer", Text: "ok2"}}}
				}()
				return "nt_2", ch, nil
			},
			inspectFn: func(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
				return nil, nil // simulate not found on candidate SID
			},
			closeFn: func(handle ThreadHandle) error {
				mu.Lock()
				closedHandles = append(closedHandles, handle.NativeSessionID)
				mu.Unlock()
				return nil
			},
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, codexA)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "P0-2 topic", "P0-2 answer")

	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "first unacked"})
	if err != nil {
		t.Fatal(err)
	}
	res1, _, _, _ := svc.Wait(context.Background(), t1.ID, ws.ID, 5*time.Second)
	if res1.State != TurnReconcile {
		t.Fatalf("expected TurnReconcile, got %s", res1.State)
	}
	if _, err := svc.ResolveTurn(t1.ID, "operator", "move on"); err != nil {
		t.Fatal(err)
	}
	// Start Turn 2 which opens a brand-new resident sid_2.
	t2, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "second turn"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		svc.mu.Lock()
		rp := svc.residentPool.residents[wk.ID]
		svc.mu.Unlock()
		if rp != nil && rp.handle.NativeSessionID != "sid_1" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// ReconcileTurn on stale t1 MUST NOT touch or close Turn 2's resident!
	if _, err := svc.ReconcileTurn(context.Background(), t1.ID); err != nil {
		t.Fatalf("stale ReconcileTurn error: %v", err)
	}
	svc.mu.Lock()
	curRP := svc.residentPool.residents[wk.ID]
	svc.mu.Unlock()
	if curRP == nil || curRP.handle.NativeSessionID != turn2Resident {
		t.Fatalf("stale ReconcileTurn evicted Turn 2's resident! got %+v want %s", curRP, turn2Resident)
	}
	mu.Lock()
	for _, cid := range closedHandles {
		if cid == turn2Resident {
			mu.Unlock()
			t.Fatalf("stale ReconcileTurn closed Turn 2's live resident %s!", turn2Resident)
		}
	}
	mu.Unlock()
	close(allowTurn2Done)
	res2, _, _, _ := svc.Wait(context.Background(), t2.ID, ws.ID, 5*time.Second)
	if res2.State != TurnCompleted {
		t.Fatalf("expected Turn 2 completed, got %s", res2.State)
	}
}

// TestP03ConcurrentTurnAcceptedAndSetSessionAutoApprovePreservesSID verifies that
// concurrent handleContextTurnAccepted and SetSessionAutoApproveHuman serialize
// cleanly on Service.mu without data races or clobbering the promoted SID.
func TestP03ConcurrentTurnAcceptedAndSetSessionAutoApprovePreservesSID(t *testing.T) {
	acceptedGate := make(chan struct{})
	doneGate := make(chan struct{})
	claudeA := &multiHarnessAdapter{
		id: harnesses.HarnessClaudeCode,
		fakeAdapter: fakeAdapter{
			openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
				return ThreadHandle{Key: spec.WorkerID + ":sid_p03", NativeSessionID: "sid_p03", ProcessRef: "p03"}, nil
			},
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				ch := make(chan TurnOutcome, 1)
				go func() {
					<-acceptedGate
					onEvent(AdapterEvent{Kind: "turn_accepted", NativeSessionID: handle.NativeSessionID, AttemptTurnID: spec.AttemptTurnID})
					<-doneGate
					ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: spec.ClientCorrelationID, Items: []NativeItem{{ItemID: "a1", Type: "agentMessage", Phase: "final_answer", Text: "ok"}}}
				}()
				return spec.ClientCorrelationID, ch, nil
			},
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{}, claudeA)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "P0-3 prompt", "P0-3 answer")
	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessClaudeCode,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessWorkspaceWrite,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "run concurrent"})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			_, _ = svc.SetSessionAutoApproveHuman(wk.ID, i%2 == 0)
		}
	}()
	close(acceptedGate)
	wg.Wait()
	close(doneGate)
	res, _, _, _ := svc.Wait(context.Background(), t1.ID, ws.ID, 5*time.Second)
	if res.State != TurnCompleted {
		t.Fatalf("expected completed, got %s", res.State)
	}
	wkAfter, err := svc.GetWorker(wk.ID, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if wkAfter.NativeSessionID != "sid_p03" || wkAfter.ContextSnapshot == nil || wkAfter.ContextSnapshot.Status != SnapshotDelivered {
		t.Fatalf("promoted SID was clobbered or snapshot not delivered: sid=%q snap=%+v", wkAfter.NativeSessionID, wkAfter.ContextSnapshot)
	}
}

// TestP04DisableAllowWorkspaceWriteBlocksCreateCommitAndBeforeWriteFrame verifies
// that disabling ONLY allow_workspace_write (keeping collab_worker_enabled=true)
// rejects workspace_write in BeforeWriteFrame (zero write) while read_only succeeds.
func TestP04DisableAllowWorkspaceWriteBlocksCreateCommitAndBeforeWriteFrame(t *testing.T) {
	var writes atomic.Int32
	atBeforeWrite := make(chan struct{})
	proceedBeforeWrite := make(chan struct{})
	codexA := &multiHarnessAdapter{
		id: harnesses.HarnessCodex,
		fakeAdapter: fakeAdapter{
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				if spec.AccessMode == harnesses.AccessWorkspaceWrite && spec.BeforeWriteFrame != nil {
					close(atBeforeWrite)
					<-proceedBeforeWrite
					if err := spec.BeforeWriteFrame(); err != nil {
						return "", nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
					}
					writes.Add(1)
				}
				ch := make(chan TurnOutcome, 1)
				ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: "nt_ok", Items: []NativeItem{{ItemID: "a", Type: "agentMessage", Phase: "final_answer", Text: "ok"}}}
				return "nt_ok", ch, nil
			},
		},
	}
	svc, hs, ws, _ := setupContextTestEnv(t, codexA)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "P0-4 prompt", "P0-4 answer")

	wkWrite, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessWorkspaceWrite,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	wkRO, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessReadOnly,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}

	tWrite, err := svc.Send(context.Background(), SendInput{WorkerID: wkWrite.ID, Prompt: "write task"})
	if err != nil {
		t.Fatal(err)
	}
	<-atBeforeWrite
	// Disable ONLY allow_workspace_write (without disabling collab_worker_enabled),
	// suppressing OnRevokeWorkerWrite to prove BeforeWriteFrame + WorkerWriteEpoch
	// synchronously block the write even BEFORE the async callback runs!
	hs.OnRevokeWorkerWrite = nil
	fl := false
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		AllowWorkspaceWrite: &fl,
	}); err != nil {
		t.Fatal(err)
	}
	close(proceedBeforeWrite)

	resW, _, _, _ := svc.Wait(context.Background(), tWrite.ID, ws.ID, 5*time.Second)
	if writes.Load() != 0 {
		t.Fatalf("expected ZERO bytes written after allow_workspace_write disabled, got %d", writes.Load())
	}
	if resW.State != TurnCancelledRevoked {
		t.Fatalf("expected TurnCancelledRevoked, got %s (%s)", resW.State, resW.ErrorCode)
	}
	snapW, _ := svc.store.GetContextSnapshot(wkWrite.ID)
	if snapW.Status != SnapshotPending {
		t.Fatalf("expected snapshot rolled back to pending, got %s", snapW.Status)
	}
	// Read-only worker on the SAME harness must STILL succeed!
	tRO, err := svc.Send(context.Background(), SendInput{WorkerID: wkRO.ID, Prompt: "read-only task"})
	if err != nil {
		t.Fatalf("read_only send should succeed when only allow_workspace_write is disabled: %v", err)
	}
	resRO, _, _, _ := svc.Wait(context.Background(), tRO.ID, ws.ID, 5*time.Second)
	if resRO.State != TurnCompleted {
		t.Fatalf("read_only turn should complete, got %s", resRO.State)
	}
}

// TestP11Breakpoint5TransientAcceptPersistFailureFlushedBeforeTurnFinalize verifies
// that if CommitSnapshotDeliveredAndPromoteSID fails transiently and DB recovers
// before the turn finishes, finalizeTurn flushes delivered + SID cleanly instead of
// losing the confirmed ACK.
func TestP11Breakpoint5TransientAcceptPersistFailureFlushedBeforeTurnFinalize(t *testing.T) {
	acceptDone := make(chan struct{})
	allowComplete := make(chan struct{})
	claudeA := &multiHarnessAdapter{
		id: harnesses.HarnessClaudeCode,
		fakeAdapter: fakeAdapter{
			openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
				return ThreadHandle{Key: spec.WorkerID + ":sid_bp5", NativeSessionID: "sid_bp5", ProcessRef: "bp5"}, nil
			},
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				ch := make(chan TurnOutcome, 1)
				go func() {
					onEvent(AdapterEvent{Kind: "turn_accepted", NativeSessionID: handle.NativeSessionID, AttemptTurnID: spec.AttemptTurnID})
					close(acceptDone)
					<-allowComplete
					ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: spec.ClientCorrelationID, Items: []NativeItem{{ItemID: "a1", Type: "agentMessage", Phase: "final_answer", Text: "bp5_ok"}}}
				}()
				return spec.ClientCorrelationID, ch, nil
			},
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{}, claudeA)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "BP5 prompt", "BP5 answer")
	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessClaudeCode,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Inject transient SQLite error ONLY on transitioning snapshot -> delivered.
	if _, err := svc.store.db.Exec(`CREATE TRIGGER fail_deliver_once BEFORE UPDATE ON worker_context_snapshots WHEN NEW.status = 'delivered' BEGIN SELECT RAISE(ABORT, 'transient_disk_busy'); END;`); err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "bp5 turn"})
	if err != nil {
		t.Fatal(err)
	}
	<-acceptDone
	// Confirm snapshot is still dispatched and pendingReconcile captured the failure.
	snapMid, _ := svc.store.GetContextSnapshot(wk.ID)
	if snapMid.Status != SnapshotDispatched {
		t.Fatalf("expected dispatched during transient failure, got %s", snapMid.Status)
	}
	// DB recovers before turn completes!
	if _, err := svc.store.db.Exec(`DROP TRIGGER fail_deliver_once`); err != nil {
		t.Fatal(err)
	}
	close(allowComplete)

	res, _, _, _ := svc.Wait(context.Background(), t1.ID, ws.ID, 5*time.Second)
	if res.State != TurnCompleted {
		t.Fatalf("expected TurnCompleted after DB recovery, got %s (%s)", res.State, res.ErrorCode)
	}
	wkAfter, _ := svc.GetWorker(wk.ID, ws.ID)
	if wkAfter.NativeSessionID != "sid_bp5" || wkAfter.ContextSnapshot == nil || wkAfter.ContextSnapshot.Status != SnapshotDelivered {
		t.Fatalf("Breakpoint 5 lost confirmed ACK on finalize: sid=%q snap=%+v", wkAfter.NativeSessionID, wkAfter.ContextSnapshot)
	}
	svc.mu.Lock()
	_, stillPending := svc.contextDelivery.pendingReconcile[t1.ID]
	svc.mu.Unlock()
	if stillPending {
		t.Fatal("pendingReconcile should be cleared after finalize flushed delivered + SID")
	}
}

// TestP12PreExpiredSnapshotRejectedAndAdmittedSlowStartupDelivered covers both
// halves of P1-2: background-expired snapshots reject Turn 1 send, while a turn
// admitted before expiry still delivers even if OpenThread crosses ExpiresAt.
func TestP12PreExpiredSnapshotRejectedAndAdmittedSlowStartupDelivered(t *testing.T) {
	openEntered := make(chan struct{})
	openProceed := make(chan struct{})
	var seenPrompt string
	codexA := &multiHarnessAdapter{
		id: harnesses.HarnessCodex,
		fakeAdapter: fakeAdapter{
			openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
				if openEntered != nil {
					select {
					case <-openEntered:
					default:
						close(openEntered)
					}
					<-openProceed
				}
				return ThreadHandle{Key: spec.WorkerID + ":sid_slow", NativeSessionID: "sid_slow", ProcessRef: "slow"}, nil
			},
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				seenPrompt = spec.Prompt
				ch := make(chan TurnOutcome, 1)
				ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: "nt_slow", Items: []NativeItem{{ItemID: "a", Type: "agentMessage", Phase: "final_answer", Text: "ok"}}}
				return "nt_slow", ch, nil
			},
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, codexA)
	curNow := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	svc.now = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	}
	close(openProceed) // unblock seedSourceWorkerTurn
	openEntered = nil
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "TTL source prompt", "TTL source answer")

	// (A) Background PruneContextSnapshots flips pending -> expired BEFORE Send -> MUST reject with context_snapshot_expired!
	wkExp, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	nowMu.Lock()
	curNow = curNow.Add(SnapshotTTL + time.Minute)
	nowMu.Unlock()
	svc.PruneRetention(curNow)
	snapExp, _ := svc.store.GetContextSnapshot(wkExp.ID)
	if snapExp.Status != SnapshotExpired {
		t.Fatalf("expected background prune to mark expired, got %s", snapExp.Status)
	}
	if _, err := svc.Send(context.Background(), SendInput{WorkerID: wkExp.ID, Prompt: "must reject"}); testErrCode(err) != "context_snapshot_expired" {
		t.Fatalf("expected context_snapshot_expired on already-expired snapshot, got %v", err)
	}

	// (B) Admitted before TTL, then clock crosses ExpiresAt during slow OpenThread -> MUST STILL DELIVER!
	// Seed a fresh source turn at the new clock time so its detail body is within retention.
	srcB := seedSourceWorkerTurn(t, svc, ws.RootPath, "TTL source B prompt", "TTL source B answer")
	openEntered = make(chan struct{})
	openProceed = make(chan struct{})
	wkSlow, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: srcB.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	tSlow, err := svc.Send(context.Background(), SendInput{WorkerID: wkSlow.ID, Prompt: "slow startup task"})
	if err != nil {
		t.Fatalf("expected admission before TTL to succeed: %v", err)
	}
	<-openEntered
	nowMu.Lock()
	curNow = curNow.Add(SnapshotTTL + time.Hour)
	nowMu.Unlock()
	close(openProceed)

	resSlow, _, _, _ := svc.Wait(context.Background(), tSlow.ID, ws.ID, 5*time.Second)
	if resSlow.State != TurnCompleted {
		t.Fatalf("admitted turn should deliver even when OpenThread crosses TTL, got state=%s err=%s", resSlow.State, resSlow.ErrorCode)
	}
	if !strings.Contains(seenPrompt, "<shared_context_snapshot") {
		t.Fatalf("expected shared snapshot delivered on slow startup, got prompt %q", seenPrompt)
	}
}

// TestP13RealCodexSessionLateAckAndPostWriteRevokeReason exercises the REAL
// codexSession.requestWithGuard pipe path so late turn/start ACKs arriving after
// ctx cancellation still reach handleCancelDuringStart and promote delivered + SID.
func TestP13RealCodexSessionLateAckAndPostWriteRevokeReason(t *testing.T) {
	turnStartWritten := make(chan int64, 1)
	allowAck := make(chan struct{})
	adapter := &CodexAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
				for sc.Scan() {
					var req struct {
						ID     int64  `json:"id"`
						Method string `json:"method"`
					}
					if json.Unmarshal(sc.Bytes(), &req) != nil {
						continue
					}
					switch req.Method {
					case "initialize":
						writeJSONLine(p.outW, map[string]any{"id": req.ID, "result": map[string]any{}})
					case "thread/start":
						writeJSONLine(p.outW, map[string]any{"id": req.ID, "result": map[string]any{"thread": map[string]any{"id": "thr_real_late"}}})
					case "turn/start":
						turnStartWritten <- req.ID
						go func(id int64) {
							<-allowAck
							writeJSONLine(p.outW, map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn_real_late_ack"}}})
						}(req.ID)
					case "turn/interrupt":
						writeJSONLine(p.outW, map[string]any{"id": req.ID, "result": map[string]any{}})
						writeJSONLine(p.outW, map[string]any{"method": "turn/completed", "params": map[string]any{"turn": map[string]any{"id": "turn_real_late_ack", "status": "interrupted"}}})
					}
				}
			}()
			return p, nil
		},
	}
	svc, hs, ws, _ := setupContextTestEnv(t, adapter)
	svc.SetBudgets(Budgets{InterruptGrace: 500 * time.Millisecond})
	// Manually seed a source worker turn into store so we don't need turn/start on source.
	now := time.Now().UTC()
	srcW := Worker{ID: "wkr_src_p13", WorkspaceID: ws.ID, WorkspaceRoot: ws.RootPath, HarnessID: harnesses.HarnessCodex, AccessMode: harnesses.AccessReadOnly, State: WorkerIdle, SessionEpoch: 1, CreatedAt: now, UpdatedAt: now}
	_ = svc.store.SaveWorker(srcW)
	srcT := Turn{ID: "turn_src_p13", WorkerID: srcW.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex, TurnSeq: 1, State: TurnCompleted, AnswerAvailable: true, AnswerSource: AnswerSourceFinal, StartedAt: now, UpdatedAt: now, FinishedAt: &now}
	_, _, _ = svc.store.SaveNewTurnWithSnapshotCheck(srcT, nil, "P13 source prompt", now)
	_, _, _ = svc.store.SaveResultText(srcT.ID, "P13 source answer", now)
	_ = hs

	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: srcW.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "real codex late ack"})
	if err != nil {
		t.Fatal(err)
	}
	<-turnStartWritten
	// Cancel while turn/start is in-flight AFTER stdin write; then release the real RPC response within grace!
	go func() {
		time.Sleep(40 * time.Millisecond)
		close(allowAck)
	}()
	if _, err := svc.Cancel(context.Background(), t1.ID, ws.ID); err != nil {
		t.Fatal(err)
	}
	res, _, _, _ := svc.Wait(context.Background(), t1.ID, ws.ID, 5*time.Second)
	if res.NativeTurnID != "turn_real_late_ack" {
		t.Fatalf("real Codex late ACK was dropped before reaching handleCancelDuringStart! turn=%+v", res)
	}
	wkAfter, _ := svc.GetWorker(wk.ID, ws.ID)
	if wkAfter.NativeSessionID != "thr_real_late" || wkAfter.ContextSnapshot == nil || wkAfter.ContextSnapshot.Status != SnapshotDelivered {
		t.Fatalf("expected delivered snapshot and promoted SID from real Codex late ACK, got sid=%q snap=%+v", wkAfter.NativeSessionID, wkAfter.ContextSnapshot)
	}
}

// TestP14CallerRotationInterruptsActiveCollabTurn verifies that rotating or revoking
// a managed caller's credential interrupts active in-flight turns started under the
// previous caller epoch via harnesses.OnRevokeCaller -> workers.RevokeCaller.
func TestP14CallerRotationInterruptsActiveCollabTurn(t *testing.T) {
	started := make(chan struct{})
	codexA := &multiHarnessAdapter{
		id: harnesses.HarnessCodex,
		fakeAdapter: fakeAdapter{
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				close(started)
				return "nt_caller_rot", make(chan TurnOutcome, 1), nil
			},
		},
	}
	svc, hs, ws, _ := setupContextTestEnv(t, codexA)
	svc.SetBudgets(Budgets{InterruptGrace: 60 * time.Millisecond})
	tr := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		GeneralToolsEnabled: &tr,
		CollabCallerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	tok, err := hs.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	p, ok, err := hs.AuthenticateCaller(tok)
	if err != nil || !ok {
		t.Fatalf("auth caller failed: ok=%v err=%v", ok, err)
	}
	wk, err := svc.Create(context.Background(), CreateInput{
		ActorID:           p.ID,
		CallerID:          p.CallerID,
		CollabCallerEpoch: p.CollabCallerEpoch,
		HarnessID:         harnesses.HarnessCodex,
		WorkspaceRoot:     ws.RootPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{
		ActorID:           p.ID,
		CallerID:          p.CallerID,
		CollabCallerEpoch: p.CollabCallerEpoch,
		WorkerID:          wk.ID,
		Prompt:            "long running turn",
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	// Rotate caller credential mid-turn -> OnRevokeCaller must immediately interrupt t1!
	if _, err := hs.IssueCallerCredential(harnesses.HarnessAntigravity); err != nil {
		t.Fatal(err)
	}
	res, _, _, _ := svc.Wait(context.Background(), t1.ID, ws.ID, 5*time.Second)
	if res.State != TurnCancelledRevoked {
		t.Fatalf("expected active turn interrupted as TurnCancelledRevoked on caller rotation, got %s (%s)", res.State, res.ErrorCode)
	}
}
