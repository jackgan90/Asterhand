package workers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// SaveNewTurnWithSnapshotCheck atomically verifies any pending context snapshot
// has not expired before admitting the new turn and worker update.
func (s *Store) SaveNewTurnWithSnapshotCheck(t Turn, w *Worker, prompt string, now time.Time) (bool, *ContextSnapshotRecord, error) {
	tb, err := json.Marshal(t)
	if err != nil {
		return false, nil, err
	}
	var wb []byte
	if w != nil {
		if wb, err = marshalWorkerBody(*w); err != nil {
			return false, nil, err
		}
	}
	raw := []byte(prompt)
	nowMS := now.UTC().UnixMilli()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return false, nil, ErrStoreClosed
	}
	curTotal, err := s.cachedDetailUsageLocked()
	if err != nil {
		return false, nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	pendingSnap, expired, err := checkPendingSnapshotBeforeTurnTx(tx, w, nowMS)
	if err != nil {
		return false, nil, err
	}
	if expired {
		if cErr := tx.Commit(); cErr != nil {
			return false, nil, cErr
		}
		return false, nil, automation.Fail("context_snapshot_expired", "Context snapshot expired before first turn was sent")
	}
	if err := upsertTurnExec(tx, t, tb); err != nil {
		return false, nil, err
	}
	if w != nil {
		if err := upsertWorkerExec(tx, *w, wb); err != nil {
			return false, nil, err
		}
	}
	stored, newTotal, err := storeTurnPromptTx(tx, t.ID, raw, curTotal, nowMS)
	if err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	s.detailBytes = newTotal
	s.detailBytesLoaded = true
	if w != nil {
		s.bumpWorkerRevLocked(w.WorkspaceID)
	}
	return stored, pendingSnap, nil
}

func checkPendingSnapshotBeforeTurnTx(tx *sql.Tx, w *Worker, nowMS int64) (*ContextSnapshotRecord, bool, error) {
	if w == nil {
		return nil, false, nil
	}
	rec, ok, err := getSnapshotTx(tx, w.ID)
	if err != nil || !ok {
		return nil, false, err
	}
	if rec.Status == SnapshotExpired {
		return nil, true, nil
	}
	if rec.Status != SnapshotPending {
		return nil, false, nil
	}
	if rec.BodyPurged || (rec.ExpiresAt > 0 && rec.ExpiresAt <= nowMS) {
		_, uErr := tx.Exec(
			`UPDATE worker_context_snapshots SET status=?, body=X'', byte_len=0, body_purged=1, updated_at=? WHERE snapshot_id=? AND status=?`,
			SnapshotExpired, nowMS, rec.SnapshotID, SnapshotPending,
		)
		return nil, true, uErr
	}
	cp := rec
	return &cp, false, nil
}

func storeTurnPromptTx(tx *sql.Tx, turnID string, raw []byte, curTotal, nowMS int64) (bool, int64, error) {
	size := int64(len(raw))
	if size == 0 {
		return false, curTotal, nil
	}
	newTotal := curTotal
	if curTotal+size > MaxTotalDetailBytes {
		var err error
		if newTotal, err = evictTerminalDetailsForCapTx(tx, turnID, MaxTotalDetailBytes-size); err != nil {
			return false, curTotal, err
		}
	}
	if newTotal+size > MaxTotalDetailBytes {
		return false, newTotal, nil
	}
	if _, err := tx.Exec(
		`INSERT INTO turn_prompts(turn_id, body, byte_len, updated_at) VALUES(?,?,?,?)
		 ON CONFLICT(turn_id) DO NOTHING`,
		turnID, raw, len(raw), nowMS,
	); err != nil {
		return false, curTotal, err
	}
	return true, newTotal + size, nil
}

// CommitSnapshotDispatched executes Breakpoint 1+2 atomically: records
// status='dispatched', attempt metadata, and candidate native session ID while
// deliberately keeping Worker.NativeSessionID empty until native acceptance.
func (s *Store) CommitSnapshotDispatched(workerID, snapshotID, turnID string, epoch int, candidateSID string, handle ThreadHandle, now time.Time) (Worker, Turn, error) {
	nowMS := now.UTC().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return Worker{}, Turn{}, ErrStoreClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Worker{}, Turn{}, err
	}
	defer func() { _ = tx.Rollback() }()

	w, err := getWorkerTx(tx, workerID)
	if err != nil {
		return Worker{}, Turn{}, err
	}
	if w.ActiveTurnID != turnID {
		return Worker{}, Turn{}, errTurnStateStale
	}
	t, err := getTurnTx(tx, turnID)
	if err != nil {
		return Worker{}, Turn{}, err
	}
	res, err := tx.Exec(
		`UPDATE worker_context_snapshots
		 SET status=?, attempt_turn_id=?, attempt_epoch=?, attempt_native_session_id=?, updated_at=?
		 WHERE snapshot_id=? AND worker_id=? AND status=?`,
		SnapshotDispatched, turnID, epoch, candidateSID, nowMS, snapshotID, workerID, SnapshotPending,
	)
	if err != nil {
		return Worker{}, Turn{}, err
	}
	if n, rErr := res.RowsAffected(); rErr != nil || n != 1 {
		return Worker{}, Turn{}, errTurnStateStale
	}
	t.NativeSessionID = candidateSID
	t.UpdatedAt = now.UTC()
	tb, err := json.Marshal(t)
	if err != nil {
		return Worker{}, Turn{}, err
	}
	if err := upsertTurnExec(tx, t, tb); err != nil {
		return Worker{}, Turn{}, err
	}
	if !w.NativeDefaultsCaptured && handle.NativeDefaultsCaptured {
		w.NativeDefaultsCaptured = true
		w.NativeDefaultModel = handle.NativeDefaultModel
		w.NativeDefaultReasoningEffort = handle.NativeDefaultReasoningEffort
		w.UpdatedAt = now.UTC()
		wb, err := marshalWorkerBody(w)
		if err != nil {
			return Worker{}, Turn{}, err
		}
		if err := upsertWorkerExec(tx, w, wb); err != nil {
			return Worker{}, Turn{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Worker{}, Turn{}, err
	}
	s.bumpWorkerRevLocked(w.WorkspaceID)
	return w, t, nil
}

// CommitSnapshotDeliveredAndPromoteSID atomically commits native acceptance
// proof: transitions the matching snapshot to delivered, promotes candidate
// NativeSessionID onto Worker, records nativeTurnID (if empty), and optionally
// advances TurnPrepared -> TurnRunning (never mutating terminal or reconcile states).
func (s *Store) CommitSnapshotDeliveredAndPromoteSID(
	workerID, turnID, nativeTurnID, candidateSID string,
	expectedEpoch int,
	advanceTurnRunning bool,
	now time.Time,
) (Turn, Worker, bool, error) {
	nowMS := now.UTC().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return Turn{}, Worker{}, false, ErrStoreClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	w, err := getWorkerTx(tx, workerID)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	t, err := getTurnTx(tx, turnID)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	if expectedEpoch > 0 && w.SessionEpoch != expectedEpoch {
		return t, w, false, nil
	}
	deliveredApplied, workerChanged, turnChanged, err := promoteSnapshotDeliveredTx(tx, &w, &t, turnID, candidateSID, now, nowMS)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	if nativeTurnID != "" && t.NativeTurnID == "" {
		t.NativeTurnID = nativeTurnID
		turnChanged = true
	}
	if advanceTurnRunning && t.State == TurnPrepared {
		t.State = TurnRunning
		turnChanged = true
	}
	if !deliveredApplied && !turnChanged && !workerChanged {
		return t, w, false, nil
	}
	if err := saveTurnWorkerTx(tx, t, turnChanged, w, workerChanged, now); err != nil {
		return Turn{}, Worker{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Turn{}, Worker{}, false, err
	}
	if workerChanged {
		s.bumpWorkerRevLocked(w.WorkspaceID)
	}
	return t, w, deliveredApplied, nil
}

func promoteSnapshotDeliveredTx(tx *sql.Tx, w *Worker, t *Turn, turnID, candidateSID string, now time.Time, nowMS int64) (bool, bool, bool, error) {
	snap, hasSnap, err := getSnapshotTx(tx, w.ID)
	if err != nil || !hasSnap || snap.AttemptTurnID != turnID {
		return false, false, false, err
	}
	if snap.Status != SnapshotDispatched && snap.Status != SnapshotDeliveryUncertain {
		return false, false, false, nil
	}
	if snap.AttemptEpoch > 0 && w.SessionEpoch != snap.AttemptEpoch {
		return false, false, false, nil
	}
	if _, err := tx.Exec(
		`UPDATE worker_context_snapshots
		 SET status=?, delivered_turn_id=?, delivered_at=?, updated_at=?
		 WHERE snapshot_id=? AND status IN (?,?)`,
		SnapshotDelivered, turnID, nowMS, nowMS, snap.SnapshotID, SnapshotDispatched, SnapshotDeliveryUncertain,
	); err != nil {
		return false, false, false, err
	}
	workerChanged := false
	turnChanged := false
	sid := firstNonEmptyStr(candidateSID, snap.AttemptNativeSessionID)
	if w.NativeSessionID == "" && sid != "" {
		w.NativeSessionID = sid
		w.UpdatedAt = now.UTC()
		workerChanged = true
	}
	if t.NativeSessionID == "" && sid != "" {
		t.NativeSessionID = sid
		turnChanged = true
	}
	return true, workerChanged, turnChanged, nil
}

func saveTurnWorkerTx(tx *sql.Tx, t Turn, saveTurn bool, w Worker, saveWorker bool, now time.Time) error {
	if saveTurn {
		t.UpdatedAt = now.UTC()
		tb, err := json.Marshal(t)
		if err != nil {
			return err
		}
		if err := upsertTurnExec(tx, t, tb); err != nil {
			return err
		}
	}
	if saveWorker {
		wb, err := marshalWorkerBody(w)
		if err != nil {
			return err
		}
		if err := upsertWorkerExec(tx, w, wb); err != nil {
			return err
		}
	}
	return nil
}

type breakpoint3Commit struct {
	workerID     string
	turnID       string
	zeroWrite    bool
	retainLock   bool
	lockRoot     string
	lockKey      string
	turnState    string // used only when zeroWrite && !retainLock
	errCode      string
	errMsg       string
	revoked      bool
	revokeReason string
	nativeTurnID string
	afterVCS     *VCSSnapshot
	latestSeq    int64
	now          time.Time
}

// CommitBreakpoint3 applies the 2x2 orthogonal post-dispatch adjudication rule
// in a single SQLite transaction covering worker_context_snapshots, turns, and workers.
func (s *Store) CommitBreakpoint3(in breakpoint3Commit) (Turn, Worker, bool, error) {
	now := in.now.UTC()
	nowMS := now.UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return Turn{}, Worker{}, false, ErrStoreClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := getTurnTx(tx, in.turnID)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	w, err := getWorkerTx(tx, in.workerID)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	if err := updateSnapshotForBreakpoint3Tx(tx, in, &t, w, nowMS); err != nil {
		return Turn{}, Worker{}, false, err
	}
	workerUpdated := applyBreakpoint3State(&t, &w, in, now)
	if err := saveTurnWorkerTx(tx, t, true, w, workerUpdated, now); err != nil {
		return Turn{}, Worker{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Turn{}, Worker{}, false, err
	}
	if workerUpdated {
		s.bumpWorkerRevLocked(w.WorkspaceID)
	}
	return t, w, workerUpdated, nil
}

func updateSnapshotForBreakpoint3Tx(tx *sql.Tx, in breakpoint3Commit, t *Turn, w Worker, nowMS int64) error {
	if in.zeroWrite {
		if _, err := tx.Exec(
			`UPDATE worker_context_snapshots
			 SET status=?, attempt_turn_id='', attempt_epoch=0, attempt_native_session_id='', updated_at=?
			 WHERE worker_id=? AND status=? AND attempt_turn_id=?`,
			SnapshotPending, nowMS, in.workerID, SnapshotDispatched, in.turnID,
		); err != nil {
			return err
		}
		if w.NativeSessionID == "" {
			t.NativeSessionID = ""
		}
		return nil
	}
	_, err := tx.Exec(
		`UPDATE worker_context_snapshots
		 SET status=?, updated_at=?
		 WHERE worker_id=? AND attempt_turn_id=? AND status IN (?,?)`,
		SnapshotDeliveryUncertain, nowMS, in.workerID, in.turnID, SnapshotDispatched, SnapshotDeliveryUncertain,
	)
	return err
}

func applyBreakpoint3State(t *Turn, w *Worker, in breakpoint3Commit, now time.Time) bool {
	t.PendingInteraction = nil
	t.AnswerAvailable = false
	t.AnswerSource = AnswerSourceNone
	t.ErrorCode = in.errCode
	t.ErrorMessage = in.errMsg
	if in.nativeTurnID != "" && t.NativeTurnID == "" {
		t.NativeTurnID = in.nativeTurnID
	}
	if in.latestSeq > t.LatestCommentarySeq {
		t.LatestCommentarySeq = in.latestSeq
	}
	if in.revoked {
		t.RevocationRequested = true
		t.RevocationReason = in.revokeReason
	}
	t.UpdatedAt = now

	if in.zeroWrite && !in.retainLock {
		t.State = firstNonEmptyStr(in.turnState, TurnFailed)
		t.WriteLockRetained = false
		t.WriteLockRoot = ""
		t.WriteLockKey = ""
		t.WriteLockReason = ""
		t.AfterVCS = in.afterVCS
		t.FinishedAt = &now
		if w.ActiveTurnID == in.turnID {
			w.State = WorkerIdle
			w.ActiveTurnID = ""
			w.UpdatedAt = now
			return true
		}
		return false
	}

	t.State = TurnReconcile
	if in.retainLock && t.AccessMode == harnesses.AccessWorkspaceWrite {
		t.WriteLockRetained = true
		t.WriteLockRoot = firstNonEmptyStr(t.WriteLockRoot, in.lockRoot)
		t.WriteLockKey = firstNonEmptyStr(t.WriteLockKey, in.lockKey)
		t.WriteLockReason = in.errCode
	} else {
		t.WriteLockRetained = false
		t.WriteLockRoot = ""
		t.WriteLockKey = ""
		t.WriteLockReason = ""
	}
	if w.ActiveTurnID == in.turnID || w.ActiveTurnID == "" {
		w.State = WorkerReconcile
		w.ActiveTurnID = in.turnID
		w.UpdatedAt = now
		return true
	}
	return false
}

// CommitPendingReconcileWithSnapshot flushes Breakpoint 5 in-memory fallback
// state (including any confirmed acceptance evidence) atomically once storage recovers.
func (s *Store) CommitPendingReconcileWithSnapshot(pr pendingReconcileInfo, now time.Time) (Turn, bool, error) {
	now = now.UTC()
	nowMS := now.UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return Turn{}, false, ErrStoreClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Turn{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := getTurnTx(tx, pr.turnID)
	if err != nil {
		return Turn{}, false, err
	}
	if IsTurnTerminal(t.State) {
		return t, false, errTurnStateStale
	}
	if t.State == TurnReconcile && (!pr.revoked || t.RevocationRequested) {
		return t, false, errTurnStateStale
	}
	w, err := getWorkerTx(tx, pr.workerID)
	if err != nil {
		return Turn{}, false, err
	}

	applyPendingReconcileTurn(&t, pr, now)
	workerChanged, err := applyPendingReconcileSnapshotTx(tx, &w, pr, nowMS)
	if err != nil {
		return Turn{}, false, err
	}
	if w.State != WorkerClosed && (w.ActiveTurnID == pr.turnID || w.ActiveTurnID == "") {
		w.State = WorkerReconcile
		w.ActiveTurnID = pr.turnID
		w.UpdatedAt = now
		workerChanged = true
	}
	if err := saveTurnWorkerTx(tx, t, true, w, workerChanged, now); err != nil {
		return Turn{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Turn{}, false, err
	}
	if workerChanged {
		s.bumpWorkerRevLocked(w.WorkspaceID)
	}
	return t, workerChanged, nil
}

func applyPendingReconcileTurn(t *Turn, pr pendingReconcileInfo, now time.Time) {
	if t.State == TurnReconcile {
		if pr.revoked {
			t.RevocationRequested = true
			t.RevocationReason = firstNonEmptyStr(t.RevocationReason, pr.revokeReason, "Authorization was revoked")
			t.UpdatedAt = now
		}
		return
	}
	t.State = TurnReconcile
	t.PendingInteraction = nil
	t.AnswerAvailable = false
	t.AnswerSource = AnswerSourceNone
	t.ErrorCode = pr.errCode
	t.ErrorMessage = pr.errMsg
	if pr.nativeTurnID != "" && t.NativeTurnID == "" {
		t.NativeTurnID = pr.nativeTurnID
	}
	if pr.revoked {
		t.RevocationRequested = true
		t.RevocationReason = pr.revokeReason
	}
	if pr.retainLock && t.AccessMode == harnesses.AccessWorkspaceWrite {
		t.WriteLockRetained = true
		t.WriteLockRoot = firstNonEmptyStr(t.WriteLockRoot, pr.lockRoot)
		t.WriteLockKey = firstNonEmptyStr(t.WriteLockKey, pr.lockKey)
		t.WriteLockReason = pr.errCode
	} else {
		t.WriteLockRetained = false
		t.WriteLockRoot = ""
		t.WriteLockKey = ""
		t.WriteLockReason = ""
	}
	t.UpdatedAt = now
}

func applyPendingReconcileSnapshotTx(tx *sql.Tx, w *Worker, pr pendingReconcileInfo, nowMS int64) (bool, error) {
	if !pr.contextAttempt {
		return false, nil
	}
	snap, hasSnap, err := getSnapshotTx(tx, pr.workerID)
	if err != nil || !hasSnap || snap.AttemptTurnID != pr.turnID {
		return false, err
	}
	if pr.contextAccepted && (snap.Status == SnapshotDispatched || snap.Status == SnapshotDeliveryUncertain) && (pr.attemptEpoch == 0 || w.SessionEpoch == pr.attemptEpoch) {
		delMS := nowMS
		if !pr.deliveredAt.IsZero() {
			delMS = pr.deliveredAt.UTC().UnixMilli()
		}
		if _, err := tx.Exec(
			`UPDATE worker_context_snapshots SET status=?, delivered_turn_id=?, delivered_at=?, updated_at=? WHERE snapshot_id=?`,
			SnapshotDelivered, pr.turnID, delMS, nowMS, snap.SnapshotID,
		); err != nil {
			return false, err
		}
		sid := firstNonEmptyStr(pr.attemptNativeSID, snap.AttemptNativeSessionID)
		if w.NativeSessionID == "" && sid != "" {
			w.NativeSessionID = sid
			return true, nil
		}
		return false, nil
	}
	if pr.contextZeroWrite && snap.Status == SnapshotDispatched {
		_, err := tx.Exec(
			`UPDATE worker_context_snapshots SET status=?, attempt_turn_id='', attempt_epoch=0, attempt_native_session_id='', updated_at=? WHERE snapshot_id=?`,
			SnapshotPending, nowMS, snap.SnapshotID,
		)
		return false, err
	}
	if snap.Status == SnapshotDispatched {
		_, err := tx.Exec(
			`UPDATE worker_context_snapshots SET status=?, updated_at=? WHERE snapshot_id=?`,
			SnapshotDeliveryUncertain, nowMS, snap.SnapshotID,
		)
		return false, err
	}
	return false, nil
}

// ResolveTurnWithSnapshotBranch implements Breakpoint 6 three-way snapshot
// resolution inside a single SQLite transaction.
func (s *Store) ResolveTurnWithSnapshotBranch(turnID, workerID, actor, reason string, now time.Time) (Turn, Worker, bool, error) {
	now = now.UTC()
	nowMS := now.UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return Turn{}, Worker{}, false, ErrStoreClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := getTurnTx(tx, turnID)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	if t.State != TurnReconcile {
		return Turn{}, Worker{}, false, automation.Fail("conflict", "Only reconciliation_required turns can be manually resolved")
	}
	w, err := getWorkerTx(tx, workerID)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}

	t.State = TurnFailed
	t.AnswerAvailable = false
	t.AnswerSource = AnswerSourceNone
	t.ErrorCode = "reconciled_manually_closed"
	t.ErrorMessage = "Resolved by " + actor + ": " + strings.TrimSpace(reason)
	t.WriteLockRetained = false
	t.WriteLockRoot = ""
	t.WriteLockKey = ""
	t.WriteLockReason = ""
	t.UpdatedAt = now
	t.FinishedAt = &now

	workerUpdated := false
	if w.ActiveTurnID == turnID && w.State == WorkerReconcile {
		w.State = WorkerIdle
		w.ActiveTurnID = ""
		w.UpdatedAt = now
		workerUpdated = true
	}

	evictResident, snapWorkerBump, err := resolveSnapshotBranchTx(tx, &w, turnID, now, nowMS)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	if snapWorkerBump {
		workerUpdated = true
	}
	if err := saveTurnWorkerTx(tx, t, true, w, workerUpdated, now); err != nil {
		return Turn{}, Worker{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Turn{}, Worker{}, false, err
	}
	if workerUpdated {
		s.bumpWorkerRevLocked(w.WorkspaceID)
	}
	return t, w, evictResident, nil
}

func resolveSnapshotBranchTx(tx *sql.Tx, w *Worker, turnID string, now time.Time, nowMS int64) (evictResident bool, workerChanged bool, err error) {
	snap, hasSnap, err := getSnapshotTx(tx, w.ID)
	if err != nil || !hasSnap {
		return false, false, err
	}
	switch snap.Status {
	case SnapshotPending:
		// Branch A: preserve pending snapshot & body; evict any stale resident.
		return true, false, nil
	case SnapshotDelivered:
		// Branch B: strictly preserve delivered audit facts and formal SID.
		return false, false, nil
	case SnapshotDispatched, SnapshotDeliveryUncertain:
		if snap.AttemptTurnID != turnID {
			return false, false, nil
		}
		// Branch C: keep/mark delivery_uncertain, purge body to free 16 MiB
		// quota immediately, keep NativeSessionID empty, evict stale resident,
		// and increment SessionEpoch to reject any late ACK from the old run.
		if _, err := tx.Exec(
			`UPDATE worker_context_snapshots
			 SET status=?, body=X'', byte_len=0, body_purged=1, updated_at=?
			 WHERE snapshot_id=?`,
			SnapshotDeliveryUncertain, nowMS, snap.SnapshotID,
		); err != nil {
			return false, false, err
		}
		w.SessionEpoch++
		w.UpdatedAt = now
		return true, true, nil
	default:
		return false, false, nil
	}
}

// RecoverStartupDispatchedSnapshots reverse-scans ALL residual dispatched
// snapshots on startup (even if the linked turn already reached terminal state)
// and transitions them conservatively to delivery_uncertain without trusting
// local NativeTurnID strings.
func (s *Store) RecoverStartupDispatchedSnapshots(now time.Time) error {
	nowMS := now.UTC().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return ErrStoreClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	type row struct {
		snapshotID    string
		attemptTurnID string
	}
	rows, err := tx.Query(`SELECT snapshot_id, attempt_turn_id FROM worker_context_snapshots WHERE status=?`, SnapshotDispatched)
	if err != nil {
		return err
	}
	var pending []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.snapshotID, &r.attemptTurnID); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, r := range pending {
		purgeBody := r.attemptTurnID == ""
		if !purgeBody {
			var turnState string
			err := tx.QueryRow(`SELECT state FROM turns WHERE turn_id=?`, r.attemptTurnID).Scan(&turnState)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && IsTurnTerminal(turnState)) {
				purgeBody = true
			} else if err != nil {
				return err
			}
		}
		var uErr error
		if purgeBody {
			_, uErr = tx.Exec(
				`UPDATE worker_context_snapshots SET status=?, body=X'', byte_len=0, body_purged=1, updated_at=? WHERE snapshot_id=? AND status=?`,
				SnapshotDeliveryUncertain, nowMS, r.snapshotID, SnapshotDispatched,
			)
		} else {
			_, uErr = tx.Exec(
				`UPDATE worker_context_snapshots SET status=?, updated_at=? WHERE snapshot_id=? AND status=?`,
				SnapshotDeliveryUncertain, nowMS, r.snapshotID, SnapshotDispatched,
			)
		}
		if uErr != nil {
			return uErr
		}
	}
	return tx.Commit()
}

// CommitReconcileTurnWorkerAndSnapshot atomically updates a reconciled Turn,
// its Worker (including promoting candidateSID when empty), and transitions any
// matching dispatched/delivery_uncertain snapshot to delivered in one SQLite tx.
func (s *Store) CommitReconcileTurnWorkerAndSnapshot(
	turnID, workerID, candidateSID string,
	expectedEpoch int,
	now time.Time,
	checkTurn func(Turn) error,
	mutateTurn func(*Turn),
	mutateWorker func(*Worker) bool,
) (Turn, Worker, bool, error) {
	now = now.UTC()
	nowMS := now.UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return Turn{}, Worker{}, false, ErrStoreClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	curTurn, err := getTurnTx(tx, turnID)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	if checkTurn != nil {
		if err := checkTurn(curTurn); err != nil {
			return curTurn, Worker{}, false, err
		}
	}
	curWorker, err := getWorkerTx(tx, workerID)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	if expectedEpoch > 0 && curWorker.SessionEpoch != expectedEpoch {
		return curTurn, curWorker, false, errTurnStateStale
	}

	_, workerUpdated, _, err := promoteSnapshotDeliveredTx(tx, &curWorker, &curTurn, turnID, candidateSID, now, nowMS)
	if err != nil {
		return Turn{}, Worker{}, false, err
	}
	mutateTurn(&curTurn)
	if mutateWorker != nil && mutateWorker(&curWorker) {
		workerUpdated = true
	}
	if err := saveTurnWorkerTx(tx, curTurn, true, curWorker, workerUpdated, now); err != nil {
		return Turn{}, Worker{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Turn{}, Worker{}, false, err
	}
	if workerUpdated {
		s.bumpWorkerRevLocked(curWorker.WorkspaceID)
	}
	return curTurn, curWorker, workerUpdated, nil
}

// MarkReconcileTurnRevoked persists revocation_requested=true onto an already
// persisted TurnReconcile row before the active runner leaves s.activeTurns.
func (s *Store) MarkReconcileTurnRevoked(turnID, reason string, now time.Time) error {
	now = now.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return ErrStoreClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := getTurnTx(tx, turnID)
	if err != nil {
		return err
	}
	if t.State != TurnReconcile {
		return errTurnStateStale
	}
	if t.RevocationRequested {
		return nil
	}
	t.RevocationRequested = true
	t.RevocationReason = firstNonEmptyStr(t.RevocationReason, reason, "Authorization was revoked")
	t.UpdatedAt = now
	if err := saveTurnWorkerTx(tx, t, true, Worker{}, false, now); err != nil {
		return err
	}
	return tx.Commit()
}
