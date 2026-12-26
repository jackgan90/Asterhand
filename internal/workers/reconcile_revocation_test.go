package workers

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// ReconcileTurn on a revoked turn whose native turn is STILL running must
// NOT mark it cancelled_authorization_revoked or release the retained write lock.
func TestReconcileRevokedTurnWhileNativeStillRunningKeepsLock(t *testing.T) {
	started := make(chan struct{})
	var nativeStatus atomic.Value
	nativeStatus.Store(TurnRunning)
	var corrID atomic.Value

	fa := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			corrID.Store(spec.ClientCorrelationID)
			close(started)
			return "nt_rev_run", make(chan TurnOutcome, 1), nil
		},
		forceKillFn: func(handle ThreadHandle) error {
			return ErrProcessStopUnconfirmed
		},
		inspectFn: func(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
			cid, _ := corrID.Load().(string)
			st, _ := nativeStatus.Load().(string)
			return []NativeTurnRecord{{
				NativeTurnID: "nt_rev_run",
				Status:       st,
				Items:        []NativeItem{{ItemID: "u1", Type: "userMessage", ClientID: cid}},
			}}, nil
		},
	}

	svc, hs, ws := setupTestService(t, fa)
	tr := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, AllowWorkspaceWrite: &tr}); err != nil {
		t.Fatal(err)
	}
	svc.SetBudgets(Budgets{InterruptGrace: 30 * time.Millisecond})

	w1, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_rev_run_w1", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
		AccessMode: harnesses.AccessWorkspaceWrite, Alias: "rev-w1",
	})
	if err != nil {
		t.Fatal(err)
	}
	w2, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_rev_run_w2", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
		AccessMode: harnesses.AccessWorkspaceWrite, Alias: "rev-w2",
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_rev_run_s1", WorkerID: w1.ID, Prompt: "write",
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	// Revoke write authorization -> ForceKill fails -> enters reconciliation_required + retained lock.
	svc.RevokeWorkerWriteHarness(harnesses.HarnessCodex, 0)
	mid, _, _, err := svc.Wait(context.Background(), t1.ID, ws.ID, 3*time.Second)
	if err != nil || mid.State != TurnReconcile || !mid.RevocationRequested {
		t.Fatalf("expected reconciliation_required with revocation_requested=true, got %+v err=%v", mid, err)
	}

	// Reconcile while native status is still "running": MUST stay reconciliation_required and KEEP lock!
	rec1, err := svc.ReconcileTurn(context.Background(), t1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec1.State != TurnReconcile {
		t.Fatalf("ReconcileTurn finalized still-running revoked turn as %s!", rec1.State)
	}
	if _, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_rev_run_s2_blocked", WorkerID: w2.ID, Prompt: "conflicting write",
	}); err == nil || !strings.Contains(err.Error(), "worktree_busy") {
		t.Fatalf("expected worktree_busy while native revoked turn is still running, got %v", err)
	}

	// Once native turn actually reaches terminal state, ReconcileTurn marks cancelled_authorization_revoked and unlocks.
	nativeStatus.Store(TurnCompleted)
	rec2, err := svc.ReconcileTurn(context.Background(), t1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec2.State != TurnCancelledRevoked || rec2.AnswerAvailable || rec2.WriteLockRetained {
		t.Fatalf("expected cancelled_authorization_revoked without answer/lock, got %+v", rec2)
	}
}

// A late ReconcileTurn completing after a human already resolved the old
// turn and a new turn started on the same worker must never overwrite the
// manual resolution, mark the worker idle, or evict the new turn's resident.
func TestLateReconcileDoesNotOverwriteManualResolveOrNewTurn(t *testing.T) {
	inspectEntered := make(chan struct{})
	releaseInspect := make(chan struct{})
	t2Started := make(chan struct{})
	releaseT2 := make(chan struct{})
	var closeCalls atomic.Int32
	var startCount atomic.Int32
	var corrT1 string
	var corrMu sync.Mutex

	fa := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			n := startCount.Add(1)
			if n == 1 {
				corrMu.Lock()
				corrT1 = spec.ClientCorrelationID
				corrMu.Unlock()
				return "", nil, errors.New("network disconnect during turn/start")
			}
			ch := make(chan TurnOutcome, 1)
			close(t2Started)
			go func() {
				<-releaseT2
				ch <- TurnOutcome{
					State:        TurnCompleted,
					NativeTurnID: "nt_new_2",
					Items:        []NativeItem{{ItemID: "f2", Type: "agentMessage", Phase: "final_answer", Text: "turn 2 ok"}},
				}
			}()
			return "nt_new_2", ch, nil
		},
		inspectFn: func(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
			close(inspectEntered)
			<-releaseInspect
			corrMu.Lock()
			c1 := corrT1
			corrMu.Unlock()
			return []NativeTurnRecord{{
				NativeTurnID: "nt_old_1",
				Status:       TurnCompleted,
				Items: []NativeItem{
					{ItemID: "u1", Type: "userMessage", ClientID: c1},
					{ItemID: "f1", Type: "agentMessage", Phase: "final_answer", Text: "stale old answer"},
				},
			}}, nil
		},
		closeFn: func(handle ThreadHandle) error {
			closeCalls.Add(1)
			return nil
		},
	}

	svc, _, ws := setupTestService(t, fa)
	defer func() { _ = svc.Close(context.Background()) }()

	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_late_w", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_late_t1", WorkerID: w.ID, Prompt: "old turn",
	})
	if err != nil {
		t.Fatal(err)
	}
	wt1, _, _, err := svc.Wait(context.Background(), t1.ID, ws.ID, 3*time.Second)
	if err != nil || wt1.State != TurnReconcile {
		t.Fatalf("expected T1 in reconciliation_required, got %+v err=%v", wt1, err)
	}

	// Start ReconcileTurn for T1 and block inside native InspectThreadTurns.
	reconcileDone := make(chan struct {
		turn Turn
		err  error
	}, 1)
	go func() {
		rt, rErr := svc.ReconcileTurn(context.Background(), t1.ID)
		reconcileDone <- struct {
			turn Turn
			err  error
		}{turn: rt, err: rErr}
	}()
	<-inspectEntered

	// Human manually resolves T1 while native inspection is blocked.
	resolved, err := svc.ResolveTurn(t1.ID, "operator", "verified manually")
	if err != nil || resolved.State != TurnFailed || resolved.ErrorCode != "reconciled_manually_closed" {
		t.Fatalf("expected manual resolve, got %+v err=%v", resolved, err)
	}

	// Start a new turn T2 on the same worker.
	t2, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_late_t2", WorkerID: w.ID, Prompt: "new turn",
	})
	if err != nil {
		t.Fatalf("Send T2 failed: %v", err)
	}
	<-t2Started

	// Release stale InspectThreadTurns for T1.
	close(releaseInspect)
	res := <-reconcileDone
	if res.err != nil {
		t.Fatalf("late ReconcileTurn returned unexpected error: %v", res.err)
	}

	// T1 must retain the human manual resolution and audit reason.
	t1After, err := svc.GetTurn(t1.ID, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if t1After.State != TurnFailed || t1After.ErrorCode != "reconciled_manually_closed" || !strings.Contains(t1After.ErrorMessage, "verified manually") {
		t.Fatalf("late ReconcileTurn overwrote manual resolution: %+v", t1After)
	}

	// Worker must still be running T2 (not idle, not cleared active_turn_id).
	wAfter, _, err := svc.Get(w.ID, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if wAfter.State != WorkerRunning || wAfter.ActiveTurnID != t2.ID {
		t.Fatalf("late ReconcileTurn corrupted active worker state: %+v (want running %s)", wAfter, t2.ID)
	}

	// T2 finishes cleanly.
	close(releaseT2)
	wt2, _, _, err := svc.Wait(context.Background(), t2.ID, ws.ID, 3*time.Second)
	if err != nil || wt2.State != TurnCompleted {
		t.Fatalf("expected T2 to complete cleanly, got %+v err=%v", wt2, err)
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
	pr, ok := svc.contextDelivery.pendingReconcile[t2.ID]
	svc.mu.Unlock()
	if !ok || !pr.revoked {
		t.Fatalf("expected pendingReconcile to record revoked=true on SaveResultText failure, got ok=%v pr=%+v", ok, pr)
	}
}

func authAntigravityCallerForTest(t *testing.T, hs *harnesses.Service, step int) core.Principal {
	t.Helper()
	tok, err := hs.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	p, ok, err := hs.AuthenticateCaller(tok)
	if err != nil || !ok {
		t.Fatalf("AuthenticateCaller %d: ok=%v err=%v", step, ok, err)
	}
	return p
}

func seedRunningReconcileTurn(t *testing.T, svc *Service, ws harnesses.DelegatedWorkspace, sid, turnID, corrID string, now time.Time) (Worker, Turn, time.Time) {
	t.Helper()
	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	wk.NativeSessionID = sid
	tr := Turn{
		ID: turnID, WorkerID: wk.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		State: TurnRunning, ClientCorrelationID: corrID, StartedAt: now, UpdatedAt: now,
	}
	wk.State = WorkerRunning
	wk.ActiveTurnID = tr.ID
	if err := svc.store.SaveTurnAndWorker(tr, &wk); err != nil {
		t.Fatal(err)
	}
	return wk, tr, now
}

func registerActiveRunningTurn(svc *Service, wk Worker, tr Turn, p core.Principal, withDoneCh bool) *runningTurn {
	rt := &runningTurn{
		turnID:      tr.ID,
		workerID:    wk.ID,
		workspaceID: tr.WorkspaceID,
		harnessID:   harnesses.HarnessCodex,
		accessMode:  harnesses.AccessReadOnly,
		callerID:    p.CallerID,
		callerEpoch: p.CollabCallerEpoch,
		cancelCh:    make(chan struct{}),
	}
	if withDoneCh {
		rt.doneCh = make(chan struct{})
	}
	svc.mu.Lock()
	svc.activeTurns[tr.ID] = rt
	svc.workerTurn[wk.ID] = tr.ID
	svc.mu.Unlock()
	return rt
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
	p1 := authAntigravityCallerForTest(t, hs, 1)
	p2, now := verifyReconcileAtomicMergeDBCommit(t, svc, hs, ws, p1)
	verifyReconcileAtomicMergePersistFail(t, svc, hs, ws, p2, now)
	verifyReconcileAtomicMergePostCommitRevoke(t, svc, hs, ws, now)
}

func verifyReconcileAtomicMergeDBCommit(t *testing.T, svc *Service, hs *harnesses.Service, ws harnesses.DelegatedWorkspace, p1 core.Principal) (core.Principal, time.Time) {
	t.Helper()
	// Subtest A: normal DB commit path in enterReconciliationInternal merges live policy revocation.
	wkA, tA, now := seedRunningReconcileTurn(t, svc, ws, "sid_reconcile_a", "turn_reconcile_rev_a", "corr_rev_a", time.Time{})
	rtA := registerActiveRunningTurn(svc, wkA, tA, p1, false)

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
	err := svc.enterReconciliationInternal(rtA, &wkA, &tA, "stream_lost", "stream disconnected", false)
	svc.now = origNow
	if rotErr != nil {
		t.Fatalf("IssueCallerCredential A: %v", rotErr)
	}
	if err != nil {
		t.Fatalf("enterReconciliationInternal A: %v", err)
	}
	p2 := authAntigravityCallerForTest(t, hs, 2)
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
	return p2, now
}

func verifyReconcileAtomicMergePersistFail(t *testing.T, svc *Service, hs *harnesses.Service, ws harnesses.DelegatedWorkspace, p2 core.Principal, now time.Time) {
	t.Helper()
	// Subtest B: DB persist failure path records revoked=true atomically in pendingReconcile
	// even when policy rotated without rtB.revoked being pre-set, and preserves it through ReconcileTurn.
	wkB, tB, _ := seedRunningReconcileTurn(t, svc, ws, "sid_reconcile_b", "turn_reconcile_rev_b", "corr_rev_b", now)
	// Rotate policy BEFORE inserting rtB into activeTurns so rtB.revoked stays false and
	// WithCollabPolicyAdmit inside commitReconciliationWithEffectiveRevocation must detect the stale epoch.
	if _, err := hs.IssueCallerCredential(harnesses.HarnessAntigravity); err != nil {
		t.Fatal(err)
	}
	rtB := registerActiveRunningTurn(svc, wkB, tB, p2, false)

	if _, err := svc.store.db.Exec(`CREATE TRIGGER fail_turns_upd_rev_b BEFORE UPDATE ON turns WHEN NEW.turn_id='turn_reconcile_rev_b' BEGIN SELECT RAISE(ABORT, 'inject persist fail'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := svc.enterReconciliationInternal(rtB, &wkB, &tB, "stream_lost", "stream disconnected", false); err == nil {
		t.Fatal("expected injected DB failure in enterReconciliationInternal B")
	}
	svc.mu.Lock()
	prB, ok := svc.contextDelivery.pendingReconcile[tB.ID]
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
}

func verifyReconcileAtomicMergePostCommitRevoke(t *testing.T, svc *Service, hs *harnesses.Service, ws harnesses.DelegatedWorkspace, now time.Time) {
	t.Helper()
	// Subtest C: TurnReconcile commits cleanly with RevocationRequested=false, THEN
	// caller collaboration is revoked while rtC is still in activeTurns before runner exits.
	// Concurrent ReconcileTurn must wait for runner exit and observe synced RevocationRequested=true.
	p3 := authAntigravityCallerForTest(t, hs, 3)
	wkC, tC, _ := seedRunningReconcileTurn(t, svc, ws, "sid_reconcile_c", "turn_reconcile_rev_c", "corr_rev_c", now)
	rtC := registerActiveRunningTurn(svc, wkC, tC, p3, true)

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
