package workers

import (
	"context"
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

type dynamicPayloadRef struct {
	Tag     string
	Payload any
}

// CloseWorker must atomically verify state/locks and persist WorkerClosed
// under s.mu BEFORE releasing s.mu to close the resident thread, so no
// concurrent Send can slip in and acquire a retained write lock while
// CloseWorker is closing the old resident.
func TestCloseWorkerCommitsClosedBeforeClosingResident(t *testing.T) {
	inClose := make(chan struct{})
	releaseClose := make(chan struct{})
	var closeCalls atomic.Int32

	fa := &fakeAdapter{
		closeFn: func(handle ThreadHandle) error {
			closeCalls.Add(1)
			select {
			case <-inClose:
			default:
				close(inClose)
			}
			<-releaseClose
			return nil
		},
	}

	svc, hs, ws := setupTestService(t, fa)
	defer func() { _ = svc.Close(context.Background()) }()
	enable := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, AllowWorkspaceWrite: &enable}); err != nil {
		t.Fatal(err)
	}

	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_close_atomic_w", HarnessID: harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Run one completed turn so an idle resident is attached to w.
	t1, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_close_atomic_s1", WorkerID: w.ID, Prompt: "warmup",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.Wait(context.Background(), t1.ID, ws.ID, 3*time.Second); err != nil {
		t.Fatal(err)
	}

	closeDone := make(chan error, 1)
	go func() {
		_, cErr := svc.CloseWorker(context.Background(), w.ID, ws.ID)
		closeDone <- cErr
	}()
	<-inClose

	// While CloseWorker is blocked in CloseThread outside s.mu, WorkerClosed is
	// ALREADY committed so Send MUST be rejected immediately.
	if _, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_close_atomic_race_send", WorkerID: w.ID, Prompt: "must be rejected",
	}); err == nil || !strings.Contains(err.Error(), "closed") {
		close(releaseClose)
		t.Fatalf("expected Send rejected as closed while CloseWorker closes resident, got %v", err)
	}
	close(releaseClose)
	if cErr := <-closeDone; cErr != nil {
		t.Fatalf("CloseWorker: %v", cErr)
	}
	if closeCalls.Load() != 1 {
		t.Fatalf("expected resident closed once, got %d", closeCalls.Load())
	}
}

// sameHandle must never panic on structs with interface fields holding
// dynamically uncomparable values (e.g. slices), and service-managed handles
// must compare reliably by assigned instanceID even with uncomparable ProcessRef.
func TestSameHandleNeverPanicsOnUncomparableDynamicProcessRef(t *testing.T) {
	rawA := ThreadHandle{Key: "w:thr", ProcessRef: dynamicPayloadRef{Tag: "a", Payload: []byte{1, 2, 3}}}
	rawB := ThreadHandle{Key: "w:thr", ProcessRef: dynamicPayloadRef{Tag: "a", Payload: []byte{1, 2, 3}}}
	if sameHandle(rawA, rawB) {
		t.Fatal("uncomparable raw ProcessRef values without instanceID must safely return false")
	}

	var openSeq atomic.Int32
	fa := &fakeAdapter{
		openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
			n := openSeq.Add(1)
			return ThreadHandle{
				Key:             spec.WorkerID + ":thr_dyn",
				NativeSessionID: "thr_dyn",
				ProcessRef:      dynamicPayloadRef{Tag: "inst", Payload: []byte{byte(n)}},
			}, nil
		},
	}
	svc, _, ws := setupTestService(t, fa)
	defer func() { _ = svc.Close(context.Background()) }()
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_handle_id_w", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.workerTurn[w.ID] = "turn_fake_1"
	svc.mu.Unlock()

	h1, err := svc.acquireHandle(context.Background(), fa, w, "codex.exe", "turn_fake_1", false, 0)
	if err != nil {
		t.Fatalf("acquireHandle: %v", err)
	}
	if h1.instanceID == 0 {
		t.Fatal("expected non-zero service-assigned instanceID")
	}
	if !sameHandle(h1, h1) {
		t.Fatal("expected sameHandle true for identical service-managed handle instance")
	}
	other := h1
	other.instanceID = h1.instanceID + 1
	if sameHandle(h1, other) {
		t.Fatal("expected sameHandle false for distinct instanceID")
	}

	// Evicting with mismatched instanceID must NOT evict h1; evicting with h1 MUST evict it without panicking.
	svc.evictResidentByHandle(other)
	svc.mu.Lock()
	_, stillPresent := svc.residentPool.residents[w.ID]
	svc.mu.Unlock()
	if !stillPresent {
		t.Fatal("mismatched instanceID must not evict registered resident")
	}
	svc.evictResidentByHandle(h1)
	svc.mu.Lock()
	_, afterEvict := svc.residentPool.residents[w.ID]
	delete(svc.workerTurn, w.ID)
	svc.mu.Unlock()
	if afterEvict {
		t.Fatal("evictResidentByHandle(h1) failed to evict matching resident")
	}
}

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
	svc.contextDelivery.pendingLateAcks["turn_late_close_fail"] = pendingLateAckInfo{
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
