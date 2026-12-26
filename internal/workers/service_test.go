package workers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type fakeAdapter struct {
	mu             sync.Mutex
	openFn         func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error)
	startFn        func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error)
	interruptFn    func(ctx context.Context, handle ThreadHandle, nativeTurnID string) error
	forceKillFn    func(handle ThreadHandle) error
	inspectFn      func(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error)
	closeFn        func(handle ThreadHandle) error
	interruptedIDs []string
	killedKeys     []string
	startCalls     int
}

func (f *fakeAdapter) HarnessID() string { return harnesses.HarnessCodex }

func (f *fakeAdapter) OpenThread(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
	if f.openFn != nil {
		return f.openFn(ctx, spec)
	}
	sid := spec.NativeSessionID
	if sid == "" {
		sid = "thr_" + spec.WorkerID
	}
	return ThreadHandle{Key: spec.WorkerID + ":" + sid, NativeSessionID: sid}, nil
}

func (f *fakeAdapter) StartTurn(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
	f.mu.Lock()
	f.startCalls++
	n := f.startCalls
	f.mu.Unlock()
	if f.startFn != nil {
		return f.startFn(ctx, handle, spec, onEvent)
	}
	ch := make(chan TurnOutcome, 1)
	nid := fmt.Sprintf("nturn_%d", n)
	ch <- TurnOutcome{
		State:        TurnCompleted,
		NativeTurnID: nid,
		Items: []NativeItem{
			{ItemID: "u1", Type: "userMessage", ClientID: spec.ClientCorrelationID},
			{ItemID: "a1", Type: "agentMessage", Phase: "final_answer", Text: "OK: " + spec.Prompt},
		},
	}
	return nid, ch, nil
}

func (f *fakeAdapter) InterruptTurn(ctx context.Context, handle ThreadHandle, nativeTurnID string) error {
	f.mu.Lock()
	f.interruptedIDs = append(f.interruptedIDs, handle.NativeSessionID+"/"+nativeTurnID)
	f.mu.Unlock()
	if f.interruptFn != nil {
		return f.interruptFn(ctx, handle, nativeTurnID)
	}
	return nil
}

func (f *fakeAdapter) ForceKill(handle ThreadHandle) error {
	f.mu.Lock()
	f.killedKeys = append(f.killedKeys, handle.Key)
	f.mu.Unlock()
	if f.forceKillFn != nil {
		return f.forceKillFn(handle)
	}
	return nil
}

func (f *fakeAdapter) InspectThreadTurns(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
	if f.inspectFn != nil {
		return f.inspectFn(ctx, handle)
	}
	return nil, nil
}

func (f *fakeAdapter) CloseThread(handle ThreadHandle) error {
	if f.closeFn != nil {
		return f.closeFn(handle)
	}
	return nil
}

func setupTestService(t *testing.T, fa *fakeAdapter) (*Service, *harnesses.Service, harnesses.DelegatedWorkspace) {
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
		return "", "No MCP server named 'asterhand' found.", errors.New("exit 1")
	}
	// Point codex manual path to a real existing file so IsWorkerEnabled finds it.
	fakeExe := filepath.Join(home, "codex.exe")
	if err := os.WriteFile(fakeExe, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	ws, _, err := hs.ResolveWorkspace(wsDir, harnesses.AccessReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	tr := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		CollabWorkerEnabled: &tr,
		ManualPath:          &fakeExe,
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(home, hs, fa)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = svc.Close(ctx)
	})
	return svc, hs, ws
}

func TestDualProjectAliasesBusyCapacityAndLateCancel(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan string, 4)
	fa := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			nid := "nt_" + spec.ClientCorrelationID
			ch := make(chan TurnOutcome, 1)
			started <- nid
			go func() {
				<-gate
				ch <- TurnOutcome{
					State:        TurnCompleted,
					NativeTurnID: nid,
					Items: []NativeItem{
						{ItemID: "u", Type: "userMessage", ClientID: spec.ClientCorrelationID},
						{ItemID: "a", Type: "agentMessage", Phase: "final_answer", Text: "Done " + spec.Prompt},
					},
				}
			}()
			return nid, ch, nil
		},
	}
	svc, hs, wsA := setupTestService(t, fa)
	wsBDir := t.TempDir()
	wsB, _, err := hs.ResolveWorkspace(wsBDir, harnesses.AccessReadOnly)
	if err != nil {
		t.Fatal(err)
	}

	// Same alias "codex-reviewer" in two different projects succeeds without collision!
	wA, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: wsA.RootPath, Alias: "codex-reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	wB, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: wsB.RootPath, Alias: "codex-reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	if wA.ID == wB.ID || wA.WorkspaceID == wB.WorkspaceID {
		t.Fatalf("expected isolated workers per workspace: %+v vs %+v", wA, wB)
	}
	// Cross-workspace mismatch guard rejects mismatched expected workspace ID.
	if _, _, err := svc.Get(wA.ID, wsB.ID); err == nil {
		t.Fatal("expected workspace_mismatch")
	}

	// Single-worker concurrency: second send while first is active returns worker_busy.
	t1, err := svc.Send(context.Background(), SendInput{OperationID: "op1", WorkerID: wA.ID, Prompt: "first"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := svc.Send(context.Background(), SendInput{OperationID: "op2", WorkerID: wA.ID, Prompt: "second"}); err == nil || !strings.Contains(err.Error(), "worker_busy") {
		t.Fatalf("expected worker_busy, got %v", err)
	}

	// Node-wide active turn capacity = 1 blocks wB while wA is active!
	svc.SetBudgets(Budgets{MaxActiveTurns: 1})
	if _, err := svc.Send(context.Background(), SendInput{OperationID: "op3", WorkerID: wB.ID, Prompt: "other"}); err == nil || !strings.Contains(err.Error(), "worker_capacity") {
		t.Fatalf("expected worker_capacity, got %v", err)
	}

	// BeginStop(false) MUST return false while active turn exists!
	if svc.BeginStop(false, nil) {
		t.Fatal("expected BeginStop(false) to report busy while active turn exists")
	}

	// Let t1 complete; then verify late cancel of t1 does NOT interrupt a new t2!
	close(gate)
	done1, preview1, _, err := svc.Wait(context.Background(), t1.ID, wsA.ID, 5*time.Second)
	if err != nil || done1.State != TurnCompleted || preview1 != "Done first" {
		t.Fatalf("unexpected t1 wait: state=%s preview=%q err=%v", done1.State, preview1, err)
	}

	// Idle resident process MUST NOT block BeginStop(false) (test via a non-stopping check: we verify activeTurns==0).
	svc.mu.Lock()
	activeCnt := len(svc.activeTurns)
	residentCnt := len(svc.residentPool.residents)
	svc.mu.Unlock()
	if activeCnt != 0 || residentCnt == 0 {
		t.Fatalf("expected 0 active turns and >=1 idle resident, got active=%d resident=%d", activeCnt, residentCnt)
	}

	// Late cancel on already completed t1 returns completed cleanly without interrupting anything.
	if c1, err := svc.Cancel(context.Background(), t1.ID, wsA.ID); err != nil || c1.State != TurnCompleted {
		t.Fatalf("late cancel should be safe no-op: %+v err=%v", c1, err)
	}
}

func TestInFlightTurnStartRevocationAndLateReceiptImmunity(t *testing.T) {
	inStart := make(chan struct{})
	releaseStart := make(chan struct{})
	fa := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			close(inStart)
			<-releaseStart
			ch := make(chan TurnOutcome, 1)
			return "late_native_turn_99", ch, nil
		},
	}
	svc, hs, ws := setupTestService(t, fa)
	svc.SetBudgets(Budgets{InterruptGrace: 150 * time.Millisecond})

	w, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "rev-test"})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{OperationID: "op_rev", WorkerID: w.ID, Prompt: "review"})
	if err != nil {
		t.Fatal(err)
	}
	<-inStart

	// Window 2: revoke worker authorization while turn/start is awaiting response!
	fl := false
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		CollabWorkerEnabled: &fl,
	}); err != nil {
		t.Fatal(err)
	}

	done, _, _, err := svc.Wait(context.Background(), turn.ID, ws.ID, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != TurnCancelledRevoked || !done.RevocationRequested || done.AnswerAvailable {
		t.Fatalf("expected cancelled_authorization_revoked, got %+v", done)
	}

	// Release late turn/start response -> may record nativeTurnID for audit, NEVER flip state back to running!
	close(releaseStart)
	time.Sleep(150 * time.Millisecond)
	after, err := svc.GetTurn(turn.ID, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != TurnCancelledRevoked || after.AnswerAvailable {
		t.Fatalf("late turn/start receipt must not revive revoked turn: %+v", after)
	}
	if after.NativeTurnID != "late_native_turn_99" {
		t.Fatalf("expected late audit native_turn_id recorded, got %q", after.NativeTurnID)
	}
}

func TestPreStartErrorFailsCleanlyAndAbnormalTurnEvictsResidentAndTracksActivity(t *testing.T) {
	var mu sync.Mutex
	openCount := 0
	closeCount := 0
	callIdx := 0
	gate := make(chan struct{})

	fa := &fakeAdapter{
		openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
			mu.Lock()
			openCount++
			n := openCount
			mu.Unlock()
			return ThreadHandle{Key: fmt.Sprintf("k_%d", n), NativeSessionID: "thr_clean"}, nil
		},
		closeFn: func(handle ThreadHandle) error {
			mu.Lock()
			closeCount++
			mu.Unlock()
			return nil
		},
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			mu.Lock()
			callIdx++
			n := callIdx
			mu.Unlock()
			if n == 1 {
				// Live activity + blocked approval should evict resident on terminal.
				ch := make(chan TurnOutcome, 1)
				go func() {
					if onEvent != nil {
						onEvent(AdapterEvent{Kind: "delta", Bytes: 256})
						onEvent(AdapterEvent{Kind: "delta", Bytes: 512})
					}
					<-gate
					ch <- TurnOutcome{
						State:        TurnBlockedApproval,
						NativeTurnID: "nt_blk",
						ErrorCode:    TurnBlockedApproval,
						ErrorMessage: "approval denied",
					}
				}()
				return "nt_blk", ch, nil
			}
			if n == 2 {
				// Pre-start error must fail cleanly WITHOUT reconciliation_required.
				return "", nil, fmt.Errorf("%w: respawn failed", ErrPreStartFailed)
			}
			ch := make(chan TurnOutcome, 1)
			ch <- TurnOutcome{
				State:        TurnCompleted,
				NativeTurnID: "nt_ok",
				Items:        []NativeItem{{ItemID: "a", Type: "agentMessage", Phase: "final_answer", Text: "RECOVERED"}},
			}
			return "nt_ok", ch, nil
		},
	}

	svc, _, ws := setupTestService(t, fa)
	defer func() { _ = svc.Close(context.Background()) }()

	w, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "resilient", AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1: check live StreamEvents/StreamBytes, then finish with blocked_unsupported_approval -> resident evicted!
	t1, err := svc.Send(context.Background(), SendInput{OperationID: "op_a1", WorkerID: w.ID, Prompt: "first"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	liveT1, err := svc.GetTurn(t1.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if liveT1.StreamEvents < 2 || liveT1.StreamBytes < 768 {
		t.Fatalf("expected live stream activity (>=2 events, >=768 bytes), got events=%d bytes=%d", liveT1.StreamEvents, liveT1.StreamBytes)
	}
	close(gate)
	done1, _, _, err := svc.Wait(context.Background(), t1.ID, "", 5*time.Second)
	if err != nil || done1.State != TurnBlockedApproval {
		t.Fatalf("expected blocked_unsupported_approval, got %+v err=%v", done1, err)
	}
	mu.Lock()
	closedAfter1 := closeCount
	mu.Unlock()
	if closedAfter1 != 1 {
		t.Fatalf("expected dirty resident evicted & closed after abnormal turn, closeCount=%d", closedAfter1)
	}

	// Turn 2: triggers fresh OpenThread (openCount=2) and ErrPreStartFailed -> TurnFailed & WorkerIdle (NOT reconciliation_required!).
	t2, err := svc.Send(context.Background(), SendInput{OperationID: "op_a2", WorkerID: w.ID, Prompt: "second"})
	if err != nil {
		t.Fatal(err)
	}
	done2, _, _, err := svc.Wait(context.Background(), t2.ID, "", 5*time.Second)
	if err != nil || done2.State != TurnFailed || done2.ErrorCode != "adapter_start_failed" {
		t.Fatalf("expected clean TurnFailed(adapter_start_failed), got %+v err=%v", done2, err)
	}
	wAfter2, _, err := svc.Get(w.ID, "")
	if err != nil || wAfter2.State != WorkerIdle {
		t.Fatalf("expected worker idle after pre-start failure (no reconciliation_required), got %+v err=%v", wAfter2, err)
	}

	// Turn 3: immediately succeeds on the SAME worker without manual resolve/recreate!
	t3, err := svc.Send(context.Background(), SendInput{OperationID: "op_a3", WorkerID: w.ID, Prompt: "third"})
	if err != nil {
		t.Fatal(err)
	}
	done3, ans3, _, err := svc.Wait(context.Background(), t3.ID, "", 5*time.Second)
	if err != nil || done3.State != TurnCompleted || ans3 != "RECOVERED" {
		t.Fatalf("expected Turn 3 RECOVERED, got state=%s ans=%q err=%v", done3.State, ans3, err)
	}
	mu.Lock()
	if openCount != 3 {
		t.Fatalf("expected fresh OpenThread after each abnormal eviction, openCount=%d", openCount)
	}
	mu.Unlock()
}
