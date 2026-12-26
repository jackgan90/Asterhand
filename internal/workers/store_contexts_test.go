package workers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	_ "modernc.org/sqlite"
)

func createV2Database(t *testing.T, home string, withDuplicates bool) string {
	t.Helper()
	dir := filepath.Join(home, "workers")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "workers.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE workers(
			worker_id TEXT PRIMARY KEY,
			workspace_id TEXT NOT NULL,
			alias TEXT NOT NULL,
			operation_id TEXT NOT NULL,
			state TEXT NOT NULL,
			body BLOB NOT NULL,
			updated_at INTEGER NOT NULL
		);
		CREATE TABLE turns(
			turn_id TEXT PRIMARY KEY,
			worker_id TEXT NOT NULL,
			workspace_id TEXT NOT NULL,
			operation_id TEXT NOT NULL,
			client_correlation_id TEXT NOT NULL,
			state TEXT NOT NULL,
			body BLOB NOT NULL,
			updated_at INTEGER NOT NULL,
			turn_seq INTEGER NOT NULL DEFAULT 0,
			started_at INTEGER NOT NULL DEFAULT 0,
			finished_at INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE turn_results(turn_id TEXT PRIMARY KEY, body BLOB NOT NULL, byte_len INTEGER NOT NULL, updated_at INTEGER NOT NULL);
		CREATE TABLE turn_result_chunks(turn_id TEXT NOT NULL, chunk_idx INTEGER NOT NULL, body BLOB NOT NULL, byte_len INTEGER NOT NULL, PRIMARY KEY(turn_id, chunk_idx));
		CREATE TABLE turn_logs(turn_id TEXT NOT NULL, seq INTEGER NOT NULL, body BLOB NOT NULL, byte_len INTEGER NOT NULL, PRIMARY KEY(turn_id, seq));
		CREATE TABLE turn_prompts(turn_id TEXT PRIMARY KEY, body BLOB NOT NULL, byte_len INTEGER NOT NULL, updated_at INTEGER NOT NULL);
		CREATE TABLE worker_history_pruned(worker_id TEXT PRIMARY KEY, pruned_turns INTEGER NOT NULL DEFAULT 0);
		PRAGMA user_version = 2;
	`)
	if err != nil {
		t.Fatal(err)
	}
	insertWorker := func(id, alias, opID string) {
		w := Worker{ID: id, WorkspaceID: "ws_1", Alias: alias, OperationID: opID, State: WorkerIdle, SessionEpoch: 1}
		b, _ := json.Marshal(w)
		if _, err := db.Exec(`INSERT INTO workers VALUES(?,?,?,?,?,?,?)`, id, "ws_1", alias, opID, WorkerIdle, b, time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	insertWorker("wkr_old_1", "alpha", "op_shared")
	if withDuplicates {
		insertWorker("wkr_old_2", "alpha", "op_shared")
	} else {
		insertWorker("wkr_old_2", "beta", "op_other")
	}
	return dbPath
}

func TestStoreSchemaV3Migrations(t *testing.T) {
	// 1. Fresh DB -> v3 with partial unique indexes.
	freshHome := t.TempDir()
	stFresh, err := OpenStore(freshHome)
	if err != nil {
		t.Fatalf("fresh OpenStore: %v", err)
	}
	var ver int
	_ = stFresh.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	if ver != 3 {
		t.Fatalf("expected fresh schema v3, got %d", ver)
	}
	var idxCount int
	_ = stFresh.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('uidx_workers_op','uidx_workers_ws_alias_active')`).Scan(&idxCount)
	if idxCount != 2 {
		t.Fatalf("expected 2 partial unique indexes on fresh DB, got %d", idxCount)
	}
	_ = stFresh.Close()

	// 2. Clean v2 -> v3 upgrade.
	cleanHome := t.TempDir()
	createV2Database(t, cleanHome, false)
	stClean, err := OpenStore(cleanHome)
	if err != nil {
		t.Fatalf("clean v2->v3 upgrade failed: %v", err)
	}
	_ = stClean.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('uidx_workers_op','uidx_workers_ws_alias_active')`).Scan(&idxCount)
	if idxCount != 2 {
		t.Fatalf("expected 2 partial unique indexes on clean v2 upgrade, got %d", idxCount)
	}
	_ = stClean.Close()

	// 3. Legacy v2 with duplicate operation_id and active alias -> upgrades without deleting/merging rows.
	dupHome := t.TempDir()
	createV2Database(t, dupHome, true)
	stDup, err := OpenStore(dupHome)
	if err != nil {
		t.Fatalf("duplicate v2->v3 upgrade failed: %v", err)
	}
	var rowCount int
	_ = stDup.db.QueryRow(`SELECT COUNT(*) FROM workers`).Scan(&rowCount)
	if rowCount != 2 {
		t.Fatalf("expected both legacy duplicate workers preserved, got %d", rowCount)
	}
	_ = stDup.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('uidx_workers_op','uidx_workers_ws_alias_active')`).Scan(&idxCount)
	if idxCount != 0 {
		t.Fatalf("expected conflicting unique indexes skipped, got %d", idxCount)
	}
	_ = stDup.Close()

	// 4. Mid-migration failure rolls back atomically leaving v2 openable and clean.
	rbHome := t.TempDir()
	dbPath := createV2Database(t, rbHome, false)
	if _, err := openStoreWithHook(rbHome, func(tx *sql.Tx) error { return errors.New("injected crash") }); err == nil {
		t.Fatal("expected injected migration error")
	}
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawDB.QueryRow(`PRAGMA user_version`).Scan(&ver)
	var snapTbl int
	_ = rawDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='worker_context_snapshots'`).Scan(&snapTbl)
	rawDB.Close()
	if ver != 2 || snapTbl != 0 {
		t.Fatalf("expected rollback to v2 with no snapshot table, got ver=%d snapTbl=%d", ver, snapTbl)
	}
	stRecovered, err := OpenStore(rbHome)
	if err != nil {
		t.Fatalf("reopen after rollback failed: %v", err)
	}
	_ = stRecovered.Close()

	// 5. Newer schema (v4) rejected clearly.
	newerHome := t.TempDir()
	newerPath := createV2Database(t, newerHome, false)
	dbNewer, _ := sql.Open("sqlite", newerPath)
	_, _ = dbNewer.Exec(`PRAGMA user_version = 4`)
	dbNewer.Close()
	if _, err := OpenStore(newerHome); err == nil {
		t.Fatal("expected schema v4 rejection")
	}
}

func TestContextSnapshotQuotaAndIndependentTTL(t *testing.T) {
	fa := &fakeAdapter{}
	svc, _, ws, _ := setupContextTestEnv(t, fa)
	curNow := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return curNow }

	// Seed a source worker with ~96 KiB payload.
	bigPrompt := "Architecture background: " + strings.Repeat("A", 48<<10)
	bigAns := "Detailed analysis: " + strings.Repeat("B", 48<<10)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, bigPrompt, bigAns)

	// Fill snapshot table via direct store rows close to 16 MiB cap.
	filler := strings.Repeat("x", 1<<20) // 1 MiB each
	for i := 0; i < 16; i++ {
		wid := fmt.Sprintf("wkr_fill_%02d", i)
		rec := newSnapshotRecord(fmt.Sprintf("snap_fill_%02d", i), wid, contexts.ModeWorker, contexts.FrozenSnapshot{
			XMLBody:       filler,
			ByteLen:       len(filler),
			SourceHarness: harnesses.HarnessCodex,
			FrozenAt:      curNow,
		}, curNow)
		w := Worker{ID: wid, WorkspaceID: ws.ID, WorkspaceRoot: ws.RootPath, HarnessID: harnesses.HarnessCodex, AccessMode: harnesses.AccessReadOnly, State: WorkerIdle, SessionEpoch: 1, CreatedAt: curNow, UpdatedAt: curNow}
		if _, _, _, _, err := svc.store.CreateWorkerWithSnapshot(context.Background(), w, &rec, curNow, nil); err != nil {
			t.Fatalf("insert filler %d: %v", i, err)
		}
	}

	// Attempting to create one more worker with context must fail storage_full with ZERO orphaned worker.
	beforeList, _ := svc.List("", ws.ID, true, 200)
	_, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 64 << 10},
	})
	if testErrCode(err) != "storage_full" {
		t.Fatalf("expected storage_full when 16 MiB quota exceeded, got %v", err)
	}
	afterList, _ := svc.List("", ws.ID, true, 200)
	if len(afterList) != len(beforeList) {
		t.Fatalf("expected zero orphaned worker on storage_full: before=%d after=%d", len(beforeList), len(afterList))
	}

	// Mark filler 0 delivered, advance 8 days -> independent TTL sweep (with zero expired turns!)
	// must expire pending fillers and purge delivered filler body while keeping delivered status.
	_, err = svc.store.db.Exec(`UPDATE worker_context_snapshots SET status=?, delivered_turn_id='turn_d0', delivered_at=? WHERE worker_id='wkr_fill_00'`, SnapshotDelivered, curNow.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	// Protect filler 1 via pendingReconcile.
	svc.mu.Lock()
	svc.contextDelivery.pendingReconcile["turn_prot"] = pendingReconcileInfo{turnID: "turn_prot", workerID: "wkr_fill_01"}
	svc.mu.Unlock()

	curNow = curNow.Add(8 * 24 * time.Hour)
	svc.PruneRetention(curNow)

	rec0, _ := svc.store.GetContextSnapshot("wkr_fill_00")
	if rec0.Status != SnapshotDelivered || !rec0.BodyPurged || rec0.ByteLen != 0 {
		t.Fatalf("delivered snapshot should purge body and keep delivered status: %+v", rec0)
	}
	rec1, _ := svc.store.GetContextSnapshot("wkr_fill_01")
	if rec1.Status != SnapshotPending || rec1.BodyPurged {
		t.Fatalf("protected pendingReconcile snapshot must not be purged: %+v", rec1)
	}
	rec2, _ := svc.store.GetContextSnapshot("wkr_fill_02")
	if rec2.Status != SnapshotExpired || !rec2.BodyPurged || rec2.ByteLen != 0 {
		t.Fatalf("expired pending snapshot should transition to expired and purge body: %+v", rec2)
	}

	// Now quota is freed: seed a fresh source turn at the new clock and create a context worker;
	// CloseWorker must atomically expire its pending snapshot.
	src2 := seedSourceWorkerTurn(t, svc, ws.RootPath, "Fresh architecture note", "Fresh design conclusion")
	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src2.ID, MaxBytes: 16 << 10},
	})
	if err != nil {
		t.Fatalf("create after TTL cleanup failed: %v", err)
	}
	if wk.ContextSnapshot == nil || wk.ContextSnapshot.Status != SnapshotPending {
		t.Fatalf("expected pending snapshot on created worker, got %+v", wk.ContextSnapshot)
	}
	closed, err := svc.CloseWorker(context.Background(), wk.ID, ws.ID)
	if err != nil {
		t.Fatalf("CloseWorker failed: %v", err)
	}
	if closed.ContextSnapshot == nil || closed.ContextSnapshot.Status != SnapshotExpired || !closed.ContextSnapshot.BodyPurged {
		t.Fatalf("expected CloseWorker to expire pending snapshot and purge body, got %+v", closed.ContextSnapshot)
	}

	// Expired pending snapshot on send returns context_snapshot_expired.
	wkExp, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src2.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	curNow = curNow.Add(8 * 24 * time.Hour)
	_, err = svc.Send(context.Background(), SendInput{WorkerID: wkExp.ID, Prompt: "Too late"})
	if testErrCode(err) != "context_snapshot_expired" {
		t.Fatalf("expected context_snapshot_expired, got %v", err)
	}
}

func TestContextWireFrameBudgets(t *testing.T) {
	codexA := &multiHarnessAdapter{id: harnesses.HarnessCodex}
	dshA := &multiHarnessAdapter{id: harnesses.HarnessDeepSeek}
	svc, _, ws, _ := setupContextTestEnv(t, codexA, dshA)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "Short question about auth", "Short answer about auth")

	// 1. 48 KiB all-'&' DeepSeek role_hint + 4 KiB snapshot -> json.Marshal expands '&' 6x (>288 KiB) -> rejected at workers_create.
	before, _ := svc.List("", ws.ID, true, 100)
	_, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessDeepSeek,
		WorkspaceRoot: ws.RootPath,
		RoleHint:      strings.Repeat("&", 48<<10),
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 4 << 10},
	})
	if testErrCode(err) != "prompt_too_large" {
		t.Fatalf("expected prompt_too_large at DSH create with 48 KiB '&' role_hint, got %v", err)
	}
	after, _ := svc.List("", ws.ID, true, 100)
	if len(after) != len(before) {
		t.Fatalf("expected zero worker created when wire budget rejected at create")
	}

	// 2. Codex worker created normally, then workers_send passes 50 KiB all-'&' model override -> rejected BEFORE SaveNewTurn, snapshot remains pending.
	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatalf("create codex worker: %v", err)
	}
	_, err = svc.Send(context.Background(), SendInput{
		WorkerID: wk.ID,
		Prompt:   "Short follow-up",
		Model:    strings.Repeat("&", 50<<10),
	})
	if testErrCode(err) != "prompt_too_large" {
		t.Fatalf("expected prompt_too_large at send with 50 KiB '&' model, got %v", err)
	}
	_, turns, _ := svc.Get(wk.ID, ws.ID)
	if len(turns) != 0 {
		t.Fatalf("expected zero turns persisted when wire budget rejected at send, got %d", len(turns))
	}
	snap, _ := svc.store.GetContextSnapshot(wk.ID)
	if snap.Status != SnapshotPending {
		t.Fatalf("expected snapshot to remain pending after send wire-budget rejection, got %s", snap.Status)
	}

	// 3. Verify bounded dynamic runtime envelopes for all 3 harnesses fit well inside WireEnvelopeReserveBytes (4 KiB).
	for _, hid := range []string{harnesses.HarnessCodex, harnesses.HarnessClaudeCode, harnesses.HarnessDeepSeek} {
		est, err := measureEncodedTurnPayloadBytes(TurnWireEstimateInput{
			HarnessID: hid, AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
			WorkspaceRoot: ws.RootPath, FirstTurn: true, Prompt: "hello",
		})
		if err != nil {
			t.Fatalf("measure %s: %v", hid, err)
		}
		// Actual worst-case dynamic IDs (128B session/thread ID + 20B rpc ID + 64B corr ID) add < 300B, far below 4 KiB.
		if est+300 > est+WireEnvelopeReserveBytes {
			t.Fatalf("%s envelope exceeded 4 KiB reserve", hid)
		}
	}
}

func TestWorkerReaderErrorsAndExpiredFlag(t *testing.T) {
	fa := &fakeAdapter{}
	svc, hs, ws, _ := setupContextTestEnv(t, fa)

	// Empty source worker -> context_source_empty.
	emptyW, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: emptyW.ID, MaxBytes: 8 << 10},
	})
	if testErrCode(err) != "context_source_empty" {
		t.Fatalf("expected context_source_empty for worker with zero completed turns, got %v", err)
	}

	// Cross-workspace source worker -> workspace_mismatch.
	otherDir := t.TempDir()
	otherWS, _, err := hs.ResolveWorkspace(otherDir, harnesses.AccessReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "Prompt in ws1", "Answer in ws1")
	_, err = svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: otherWS.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if testErrCode(err) != "workspace_mismatch" {
		t.Fatalf("expected workspace_mismatch for cross-workspace source worker, got %v", err)
	}

	// Evicted source prompt/history sets source_turns_expired=true while preserving available answer.
	_, _ = svc.store.db.Exec(`INSERT INTO worker_history_pruned(worker_id, pruned_turns) VALUES(?, 2)`, src.ID)
	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatalf("create from partially pruned worker failed: %v", err)
	}
	if wk.ContextSnapshot == nil || !wk.ContextSnapshot.SourceTurnsExpired {
		t.Fatalf("expected SourceTurnsExpired=true, got %+v", wk.ContextSnapshot)
	}
}

func TestContextExtractionDoesNotBlockOtherWorkerCancel(t *testing.T) {
	started := make(chan struct{})
	fa := &multiHarnessAdapter{
		id: harnesses.HarnessCodex,
		fakeAdapter: fakeAdapter{
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				close(started)
				return "nt_running", make(chan TurnOutcome, 1), nil
			},
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, fa)
	svc.SetBudgets(Budgets{InterruptGrace: 40 * time.Millisecond})
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "Long context", "Long reply")

	// Start a running turn on Worker 1.
	w1, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{WorkerID: w1.ID, Prompt: "keep running"})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	// Saturate both context extraction slots to force Create to wait lock-free on ctxExtractSlots.
	svc.contextDelivery.ctxExtractSlots <- struct{}{}
	svc.contextDelivery.ctxExtractSlots <- struct{}{}
	createDone := make(chan error, 1)
	go func() {
		_, cErr := svc.Create(context.Background(), CreateInput{
			HarnessID:     harnesses.HarnessCodex,
			WorkspaceRoot: ws.RootPath,
			ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
		})
		createDone <- cErr
	}()
	time.Sleep(40 * time.Millisecond)

	// Cancelling Worker 1's turn MUST succeed quickly without blocking on Service.mu!
	cancelStart := time.Now()
	cancelled, err := svc.Cancel(context.Background(), t1.ID, ws.ID)
	if err != nil {
		t.Fatalf("cancel blocked or failed during extraction wait: %v", err)
	}
	if time.Since(cancelStart) > 2*time.Second || cancelled.State != TurnCancelled {
		t.Fatalf("expected fast cancel during extraction wait, got state=%s elapsed=%v", cancelled.State, time.Since(cancelStart))
	}

	// Release slots so blocked Create finishes cleanly.
	<-svc.contextDelivery.ctxExtractSlots
	<-svc.contextDelivery.ctxExtractSlots
	if err := <-createDone; err != nil {
		t.Fatalf("create failed after slots released: %v", err)
	}
}
