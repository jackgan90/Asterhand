package workers

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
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
		return false, nil, core.Fail("context_snapshot_expired", "Context snapshot expired before first turn was sent")
	}
	if err := upsertTurnExec(tx, t, tb); err != nil {
		return false, nil, err
	}
	var firstPanel bool
	if t.panel != nil {
		if _, err := tx.Exec("INSERT INTO turn_panel_threads(turn_id, thread_key) VALUES(?,?)", t.ID, t.panel.thread); err != nil {
			return false, nil, err
		}
		if firstPanel, err = recordPanelOpen(tx, t.panel.thread); err != nil {
			return false, nil, err
		}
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
	if t.panel != nil {
		t.panel.first = firstPanel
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
	sid := firstNonEmpty(candidateSID, snap.AttemptNativeSessionID)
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
