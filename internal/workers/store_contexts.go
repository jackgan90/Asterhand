package workers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/contexts"
)

const (
	MaxTotalSnapshotBytes    = 16 << 20           // 16 MiB independent snapshot quota
	SnapshotTTL              = 7 * 24 * time.Hour // 7 days independent snapshot TTL
	maxWorkerContextTurns    = 64
	maxWorkerContextPerTurnB = 256 << 10
)

const uncertainContinueHint = "Original context snapshot delivery was unconfirmed; subsequent turns continue in a fresh session without shared context (create a new worker for reliable context sharing)."

type snapshotMeta struct {
	SourceMode         string    `json:"source_mode,omitempty"`
	SourceHarness      string    `json:"source_harness"`
	SourceRef          string    `json:"source_ref,omitempty"`
	SourceWindows      int       `json:"source_windows,omitempty"`
	CompactionMode     string    `json:"compaction_mode,omitempty"`
	TurnsIncluded      int       `json:"turns_included,omitempty"`
	TurnsOmitted       int       `json:"turns_omitted,omitempty"`
	SourceTurnsExpired bool      `json:"source_turns_expired,omitempty"`
	FrozenByteLen      int       `json:"frozen_byte_len"`
	Truncated          bool      `json:"truncated,omitempty"`
	BudgetVersion      int       `json:"budget_version,omitempty"`
	Warnings           []string  `json:"warnings,omitempty"`
	FrozenAt           time.Time `json:"frozen_at"`
}

// ContextSnapshotRecord is the full internal SQLite row for a worker context snapshot.
type ContextSnapshotRecord struct {
	SnapshotID             string
	WorkerID               string
	Status                 string
	Body                   string
	ByteLen                int
	BodyPurged             bool
	Meta                   snapshotMeta
	AttemptTurnID          string
	AttemptEpoch           int
	AttemptNativeSessionID string
	DeliveredTurnID        string
	DeliveredAt            int64
	FrozenAt               int64
	ExpiresAt              int64
	UpdatedAt              int64
}

func newSnapshotRecord(snapshotID, workerID, sourceMode string, fs contexts.FrozenSnapshot, now time.Time) ContextSnapshotRecord {
	frozen := fs.FrozenAt.UTC()
	if frozen.IsZero() {
		frozen = now.UTC()
	}
	expires := frozen.Add(SnapshotTTL)
	if sourceMode == "" {
		if strings.HasPrefix(fs.SourceRef, "worker:") {
			sourceMode = contexts.ModeWorker
		} else {
			sourceMode = contexts.ModeCallerSession
		}
	}
	return ContextSnapshotRecord{
		SnapshotID: snapshotID,
		WorkerID:   workerID,
		Status:     SnapshotPending,
		Body:       fs.XMLBody,
		ByteLen:    fs.ByteLen,
		BodyPurged: false,
		Meta: snapshotMeta{
			SourceMode:         sourceMode,
			SourceHarness:      fs.SourceHarness,
			SourceRef:          fs.SourceRef,
			SourceWindows:      fs.SourceWindows,
			CompactionMode:     fs.CompactionMode,
			TurnsIncluded:      fs.TurnsIncluded,
			TurnsOmitted:       fs.TurnsOmitted,
			SourceTurnsExpired: fs.SourceTurnsExpired,
			FrozenByteLen:      fs.ByteLen,
			Truncated:          fs.Truncated,
			BudgetVersion:      fs.BudgetVersion,
			Warnings:           append([]string(nil), fs.Warnings...),
			FrozenAt:           frozen,
		},
		FrozenAt:  frozen.UnixMilli(),
		ExpiresAt: expires.UnixMilli(),
		UpdatedAt: now.UTC().UnixMilli(),
	}
}

func (r ContextSnapshotRecord) View() *ContextSnapshotView {
	v := &ContextSnapshotView{
		SnapshotID:         r.SnapshotID,
		Status:             r.Status,
		SourceHarness:      r.Meta.SourceHarness,
		SourceRef:          r.Meta.SourceRef,
		SourceWindows:      r.Meta.SourceWindows,
		CompactionMode:     r.Meta.CompactionMode,
		TurnsIncluded:      r.Meta.TurnsIncluded,
		TurnsOmitted:       r.Meta.TurnsOmitted,
		SourceTurnsExpired: r.Meta.SourceTurnsExpired,
		ByteLen:            r.ByteLen,
		BodyPurged:         r.BodyPurged,
		Truncated:          r.Meta.Truncated,
		BudgetVersion:      r.Meta.BudgetVersion,
		Warnings:           append([]string(nil), r.Meta.Warnings...),
		AttemptTurnID:      r.AttemptTurnID,
		DeliveredTurnID:    r.DeliveredTurnID,
		FrozenAt:           time.UnixMilli(r.FrozenAt).UTC(),
	}
	if r.DeliveredAt > 0 {
		ts := time.UnixMilli(r.DeliveredAt).UTC()
		v.DeliveredAt = &ts
	}
	if r.ExpiresAt > 0 {
		ts := time.UnixMilli(r.ExpiresAt).UTC()
		v.ExpiresAt = &ts
	}
	if r.Status == SnapshotDeliveryUncertain && r.BodyPurged {
		v.Hint = uncertainContinueHint
	}
	return v
}

func (r ContextSnapshotRecord) CreateSummary() CreateContextSummary {
	byteLen := r.Meta.FrozenByteLen
	if byteLen <= 0 {
		byteLen = r.ByteLen
	}
	sourceMode := r.Meta.SourceMode
	if sourceMode == "" {
		if strings.HasPrefix(r.Meta.SourceRef, "worker:") {
			sourceMode = contexts.ModeWorker
		} else {
			sourceMode = contexts.ModeCallerSession
		}
	}
	return CreateContextSummary{
		SnapshotID:     r.SnapshotID,
		SourceMode:     sourceMode,
		SourceHarness:  r.Meta.SourceHarness,
		FrozenBytes:    byteLen,
		SourceWindows:  r.Meta.SourceWindows,
		CompactionMode: r.Meta.CompactionMode,
		Truncated:      r.Meta.Truncated,
	}
}

func marshalWorkerBody(w Worker) ([]byte, error) {
	w.ContextSnapshot = nil
	return json.Marshal(w)
}

func (s *Store) migrateSchemaToV3Locked() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS worker_context_snapshots(
			snapshot_id TEXT PRIMARY KEY,
			worker_id TEXT NOT NULL UNIQUE,
			status TEXT NOT NULL,
			body BLOB NOT NULL,
			byte_len INTEGER NOT NULL,
			body_purged INTEGER NOT NULL DEFAULT 0,
			meta_json BLOB NOT NULL,
			attempt_turn_id TEXT NOT NULL DEFAULT '',
			attempt_epoch INTEGER NOT NULL DEFAULT 0,
			attempt_native_session_id TEXT NOT NULL DEFAULT '',
			delivered_turn_id TEXT NOT NULL DEFAULT '',
			delivered_at INTEGER NOT NULL DEFAULT 0,
			frozen_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_wcs_status_expires ON worker_context_snapshots(status, expires_at);
	`); err != nil {
		return err
	}
	if err := createSafeWorkerUniqueIndexesTx(tx); err != nil {
		return err
	}
	if s.onBeforeV3Commit != nil {
		if err := s.onBeforeV3Commit(tx); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`PRAGMA user_version = ` + strconv.Itoa(DBSchemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

func createSafeWorkerUniqueIndexesTx(tx *sql.Tx) error {
	var dupOpCount int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM (SELECT operation_id FROM workers WHERE operation_id <> '' GROUP BY operation_id HAVING COUNT(*) > 1)`).Scan(&dupOpCount); err != nil {
		return err
	}
	if dupOpCount == 0 {
		if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uidx_workers_op ON workers(operation_id) WHERE operation_id <> ''`); err != nil {
			return err
		}
	} else {
		log.Printf("workers store v3 migration: skipped uidx_workers_op due to %d legacy duplicate operation_id groups; retaining transactional checks", dupOpCount)
	}

	var dupAliasCount int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM (SELECT workspace_id, alias FROM workers WHERE alias <> '' AND state <> ? GROUP BY workspace_id, alias HAVING COUNT(*) > 1)`, WorkerClosed).Scan(&dupAliasCount); err != nil {
		return err
	}
	if dupAliasCount == 0 {
		if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uidx_workers_ws_alias_active ON workers(workspace_id, alias) WHERE alias <> '' AND state <> 'closed'`); err != nil {
			return err
		}
	} else {
		log.Printf("workers store v3 migration: skipped uidx_workers_ws_alias_active due to %d legacy duplicate active alias groups; retaining transactional checks", dupAliasCount)
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

const snapshotSelectCols = `snapshot_id, worker_id, status, body, byte_len, body_purged, meta_json,
	attempt_turn_id, attempt_epoch, attempt_native_session_id,
	delivered_turn_id, delivered_at, frozen_at, expires_at, updated_at`

const snapshotMetaCols = `snapshot_id, worker_id, status, byte_len, body_purged, meta_json,
	attempt_turn_id, attempt_epoch, attempt_native_session_id,
	delivered_turn_id, delivered_at, frozen_at, expires_at, updated_at`

func scanSnapshotRow(sc rowScanner) (ContextSnapshotRecord, error) {
	var (
		rec        ContextSnapshotRecord
		body       []byte
		metaRaw    []byte
		bodyPurged int
	)
	err := sc.Scan(
		&rec.SnapshotID, &rec.WorkerID, &rec.Status, &body, &rec.ByteLen, &bodyPurged, &metaRaw,
		&rec.AttemptTurnID, &rec.AttemptEpoch, &rec.AttemptNativeSessionID,
		&rec.DeliveredTurnID, &rec.DeliveredAt, &rec.FrozenAt, &rec.ExpiresAt, &rec.UpdatedAt,
	)
	if err != nil {
		return ContextSnapshotRecord{}, err
	}
	rec.Body = string(body)
	rec.BodyPurged = bodyPurged != 0
	if len(metaRaw) > 0 {
		if err := json.Unmarshal(metaRaw, &rec.Meta); err != nil {
			return ContextSnapshotRecord{}, err
		}
	}
	return rec, nil
}

func scanSnapshotMetaRow(sc rowScanner) (ContextSnapshotRecord, error) {
	var (
		rec        ContextSnapshotRecord
		metaRaw    []byte
		bodyPurged int
	)
	err := sc.Scan(
		&rec.SnapshotID, &rec.WorkerID, &rec.Status, &rec.ByteLen, &bodyPurged, &metaRaw,
		&rec.AttemptTurnID, &rec.AttemptEpoch, &rec.AttemptNativeSessionID,
		&rec.DeliveredTurnID, &rec.DeliveredAt, &rec.FrozenAt, &rec.ExpiresAt, &rec.UpdatedAt,
	)
	if err != nil {
		return ContextSnapshotRecord{}, err
	}
	rec.BodyPurged = bodyPurged != 0
	if len(metaRaw) > 0 {
		if err := json.Unmarshal(metaRaw, &rec.Meta); err != nil {
			return ContextSnapshotRecord{}, err
		}
	}
	return rec, nil
}

func getSnapshotMetaTx(tx *sql.Tx, workerID string) (ContextSnapshotRecord, bool, error) {
	rec, err := scanSnapshotMetaRow(tx.QueryRow(`SELECT `+snapshotMetaCols+` FROM worker_context_snapshots WHERE worker_id=?`, workerID))
	if errors.Is(err, sql.ErrNoRows) {
		return ContextSnapshotRecord{}, false, nil
	}
	if err != nil {
		return ContextSnapshotRecord{}, false, err
	}
	return rec, true, nil
}

func getSnapshotTx(tx *sql.Tx, workerID string) (ContextSnapshotRecord, bool, error) {
	rec, err := scanSnapshotRow(tx.QueryRow(`SELECT `+snapshotSelectCols+` FROM worker_context_snapshots WHERE worker_id=?`, workerID))
	if errors.Is(err, sql.ErrNoRows) {
		return ContextSnapshotRecord{}, false, nil
	}
	if err != nil {
		return ContextSnapshotRecord{}, false, err
	}
	return rec, true, nil
}

func getWorkerTx(tx *sql.Tx, workerID string) (Worker, error) {
	var b []byte
	err := tx.QueryRow(`SELECT body FROM workers WHERE worker_id=?`, workerID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return Worker{}, ErrNotFound
	}
	if err != nil {
		return Worker{}, err
	}
	var w Worker
	return w, json.Unmarshal(b, &w)
}

func getTurnTx(tx *sql.Tx, turnID string) (Turn, error) {
	var (
		seq int
		b   []byte
	)
	err := tx.QueryRow(`SELECT turn_seq, body FROM turns WHERE turn_id=?`, turnID).Scan(&seq, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return Turn{}, ErrNotFound
	}
	if err != nil {
		return Turn{}, err
	}
	return decodeTurnRow(seq, b)
}

func (s *Store) GetContextSnapshot(workerID string) (ContextSnapshotRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return ContextSnapshotRecord{}, ErrStoreClosed
	}
	rec, err := scanSnapshotRow(s.db.QueryRow(`SELECT `+snapshotSelectCols+` FROM worker_context_snapshots WHERE worker_id=?`, workerID))
	if errors.Is(err, sql.ErrNoRows) {
		return ContextSnapshotRecord{}, ErrNotFound
	}
	return rec, err
}

func (s *Store) GetContextSnapshotMeta(workerID string) (ContextSnapshotRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return ContextSnapshotRecord{}, ErrStoreClosed
	}
	rec, err := scanSnapshotMetaRow(s.db.QueryRow(`SELECT `+snapshotMetaCols+` FROM worker_context_snapshots WHERE worker_id=?`, workerID))
	if errors.Is(err, sql.ErrNoRows) {
		return ContextSnapshotRecord{}, ErrNotFound
	}
	return rec, err
}

func (s *Store) GetContextSnapshotView(workerID string) (*ContextSnapshotView, error) {
	rec, err := s.GetContextSnapshotMeta(workerID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return rec.View(), nil
}

func (s *Store) GetCreateContextSummary(workerID string) (*CreateContextSummary, error) {
	rec, err := s.GetContextSnapshotMeta(workerID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sum := rec.CreateSummary()
	return &sum, nil
}

func (s *Store) ListContextSnapshotViews(workerIDs []string) (map[string]*ContextSnapshotView, error) {
	if len(workerIDs) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, ErrStoreClosed
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(workerIDs)), ",")
	args := make([]any, len(workerIDs))
	for i, id := range workerIDs {
		args[i] = id
	}
	rows, err := s.db.Query(`SELECT `+snapshotMetaCols+` FROM worker_context_snapshots WHERE worker_id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]*ContextSnapshotView, len(workerIDs))
	for rows.Next() {
		rec, err := scanSnapshotMetaRow(rows)
		if err != nil {
			return nil, err
		}
		out[rec.WorkerID] = rec.View()
	}
	return out, rows.Err()
}

// GetWorkerContext loads a worker from the dedicated read-only WAL connection
// without waiting on the write mutex, honoring ctx cancellation throughout.
func (s *Store) GetWorkerContext(ctx context.Context, workerID string) (Worker, error) {
	if err := ctx.Err(); err != nil {
		return Worker{}, err
	}
	s.readMu.RLock()
	defer s.readMu.RUnlock()
	if err := ctx.Err(); err != nil {
		return Worker{}, err
	}
	if s.readDB == nil {
		return Worker{}, ErrStoreClosed
	}
	var b []byte
	err := s.readDB.QueryRowContext(ctx, `SELECT body FROM workers WHERE worker_id=?`, workerID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return Worker{}, ErrNotFound
	}
	if err != nil {
		return Worker{}, err
	}
	var w Worker
	return w, json.Unmarshal(b, &w)
}

// CreateWorkerWithSnapshot atomically verifies idempotency, active alias
// uniqueness, and the independent 16 MiB snapshot quota before inserting the
// worker and optional snapshot in a single context-bounded SQLite transaction.
func (s *Store) CreateWorkerWithSnapshot(ctx context.Context, w Worker, snap *ContextSnapshotRecord, now time.Time, protectedWorkers []string) (Worker, *ContextSnapshotView, *CreateContextSummary, bool, error) {
	if err := ctx.Err(); err != nil {
		return Worker{}, nil, nil, false, err
	}
	wb, err := marshalWorkerBody(w)
	if err != nil {
		return Worker{}, nil, nil, false, err
	}
	var metaRaw []byte
	if snap != nil {
		metaRaw, err = json.Marshal(snap.Meta)
		if err != nil {
			return Worker{}, nil, nil, false, err
		}
	}
	if err := s.mu.LockContext(ctx); err != nil {
		return Worker{}, nil, nil, false, err
	}
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Worker{}, nil, nil, false, err
	}
	if s.db == nil {
		return Worker{}, nil, nil, false, ErrStoreClosed
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Worker{}, nil, nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	if existing, view, sum, found, err := findExistingWorkerByOpTx(tx, dedupKey(w.OperationKey, w.OperationID)); err != nil || found {
		return existing, view, sum, found, err
	}
	if err := checkActiveAliasConflictTx(tx, w.WorkspaceID, w.Alias); err != nil {
		return Worker{}, nil, nil, false, err
	}
	if snap != nil {
		if err := checkSnapshotQuotaTx(tx, snap.ByteLen, now, protectedWorkers); err != nil {
			return Worker{}, nil, nil, false, err
		}
	}
	if err := upsertWorkerExec(tx, w, wb); err != nil {
		return Worker{}, nil, nil, false, err
	}
	var (
		view *ContextSnapshotView
		sum  *CreateContextSummary
	)
	if snap != nil {
		if err := insertSnapshotTx(tx, *snap, metaRaw); err != nil {
			return Worker{}, nil, nil, false, err
		}
		view = snap.View()
		cs := snap.CreateSummary()
		sum = &cs
	}
	if err := ctx.Err(); err != nil {
		return Worker{}, nil, nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return Worker{}, nil, nil, false, err
	}
	s.bumpWorkerRevLocked(w.WorkspaceID)
	return w, view, sum, false, nil
}

func findExistingWorkerByOpTx(tx *sql.Tx, opKey string) (Worker, *ContextSnapshotView, *CreateContextSummary, bool, error) {
	if opKey == "" {
		return Worker{}, nil, nil, false, nil
	}
	var existingBody []byte
	err := tx.QueryRow(`SELECT body FROM workers WHERE operation_id=? LIMIT 1`, opKey).Scan(&existingBody)
	if errors.Is(err, sql.ErrNoRows) {
		return Worker{}, nil, nil, false, nil
	}
	if err != nil {
		return Worker{}, nil, nil, false, err
	}
	var existing Worker
	if uErr := json.Unmarshal(existingBody, &existing); uErr != nil {
		return Worker{}, nil, nil, false, uErr
	}
	var (
		view *ContextSnapshotView
		sum  *CreateContextSummary
	)
	if rec, ok, sErr := getSnapshotMetaTx(tx, existing.ID); sErr != nil {
		return Worker{}, nil, nil, false, sErr
	} else if ok {
		view = rec.View()
		cs := rec.CreateSummary()
		sum = &cs
	}
	return existing, view, sum, true, nil
}

func checkActiveAliasConflictTx(tx *sql.Tx, workspaceID, alias string) error {
	if alias == "" {
		return nil
	}
	var exists int
	err := tx.QueryRow(`SELECT 1 FROM workers WHERE workspace_id=? AND alias=? AND state<>? LIMIT 1`, workspaceID, alias, WorkerClosed).Scan(&exists)
	if err == nil {
		return automation.Fail("conflict", "An active worker with this alias already exists in this workspace")
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func checkSnapshotQuotaTx(tx *sql.Tx, addBytes int, now time.Time, protectedWorkers []string) error {
	if err := pruneContextSnapshotsTx(tx, now, protectedWorkers); err != nil {
		return err
	}
	var curBytes int64
	if err := tx.QueryRow(`SELECT COALESCE(SUM(byte_len), 0) FROM worker_context_snapshots WHERE body_purged = 0`).Scan(&curBytes); err != nil {
		return err
	}
	if curBytes+int64(addBytes) > MaxTotalSnapshotBytes {
		return automation.Fail("storage_full", "Context snapshot storage quota (16 MiB) exceeded")
	}
	return nil
}

func insertSnapshotTx(tx *sql.Tx, snap ContextSnapshotRecord, metaRaw []byte) error {
	_, err := tx.Exec(
		`INSERT INTO worker_context_snapshots(
			snapshot_id, worker_id, status, body, byte_len, body_purged, meta_json,
			attempt_turn_id, attempt_epoch, attempt_native_session_id,
			delivered_turn_id, delivered_at, frozen_at, expires_at, updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		snap.SnapshotID, snap.WorkerID, snap.Status, []byte(snap.Body), snap.ByteLen, 0, metaRaw,
		snap.AttemptTurnID, snap.AttemptEpoch, snap.AttemptNativeSessionID,
		snap.DeliveredTurnID, snap.DeliveredAt, snap.FrozenAt, snap.ExpiresAt, snap.UpdatedAt,
	)
	return err
}

// CloseWorkerWithSnapshotExpire atomically persists a closed Worker and expires
// any pending context snapshot (purging its body to return 16 MiB quota).
func (s *Store) CloseWorkerWithSnapshotExpire(w Worker, now time.Time) (*ContextSnapshotView, error) {
	wb, err := marshalWorkerBody(w)
	if err != nil {
		return nil, err
	}
	nowMS := now.UTC().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, ErrStoreClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertWorkerExec(tx, w, wb); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(
		`UPDATE worker_context_snapshots SET status=?, body=X'', byte_len=0, body_purged=1, updated_at=? WHERE worker_id=? AND status=?`,
		SnapshotExpired, nowMS, w.ID, SnapshotPending,
	); err != nil {
		return nil, err
	}
	var view *ContextSnapshotView
	if rec, ok, sErr := getSnapshotMetaTx(tx, w.ID); sErr != nil {
		return nil, sErr
	} else if ok {
		view = rec.View()
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.bumpWorkerRevLocked(w.WorkspaceID)
	return view, nil
}

// PruneContextSnapshots runs the independent 7-day TTL maintenance pass,
// protecting active/reconciling turns and pendingReconcile workers.
func (s *Store) PruneContextSnapshots(now time.Time, protectedWorkerIDs []string) error {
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
	if err := pruneContextSnapshotsTx(tx, now, protectedWorkerIDs); err != nil {
		return err
	}
	return tx.Commit()
}

func pruneContextSnapshotsTx(tx *sql.Tx, now time.Time, protectedWorkerIDs []string) error {
	nowMS := now.UTC().UnixMilli()
	protectClause := ` AND NOT EXISTS (
		SELECT 1 FROM turns t
		WHERE t.worker_id = worker_context_snapshots.worker_id
		  AND t.state IN (?,?,?,?,?)
	)`
	baseArgs := []any{TurnPrepared, TurnRunning, TurnWaitingApproval, TurnWaitingInput, TurnReconcile}
	if len(protectedWorkerIDs) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(protectedWorkerIDs)), ",")
		protectClause += ` AND worker_id NOT IN (` + ph + `)`
		for _, wid := range protectedWorkerIDs {
			baseArgs = append(baseArgs, wid)
		}
	}

	argsPending := append([]any{SnapshotExpired, nowMS, SnapshotPending, nowMS}, baseArgs...)
	if _, err := tx.Exec(
		`UPDATE worker_context_snapshots
		 SET status=?, body=X'', byte_len=0, body_purged=1, updated_at=?
		 WHERE status=? AND expires_at<=?`+protectClause,
		argsPending...,
	); err != nil {
		return err
	}

	argsDelivered := append([]any{nowMS, SnapshotDelivered, SnapshotDeliveryUncertain, nowMS}, baseArgs...)
	if _, err := tx.Exec(
		`UPDATE worker_context_snapshots
		 SET body=X'', byte_len=0, body_purged=1, updated_at=?
		 WHERE status IN (?,?) AND body_purged=0 AND expires_at<=?`+protectClause,
		argsDelivered...,
	); err != nil {
		return err
	}
	return nil
}

type workerContextTurnRow struct {
	Turn       Turn
	PromptText string
	AnswerText string
}

type workerContextReadResult struct {
	Rows             []workerContextTurnRow
	HasExpired       bool
	HasSecretSkipped bool
	OmittedTurns     int
}

type rawSelectedContextTurn struct {
	turn       Turn
	promptRaw  []byte
	inlineRaw  []byte
	chunkRaw   []byte
	useFinal   bool
}

// ReadCompletedTurnsForContext reads a source worker's completed turns and
// retained prompt/final_answer bodies inside a single point-in-time read-only
// SQLite WAL snapshot (zero Store.mu contention with concurrent writers/Cancel,
// zero mixed-time pruning skew). It excludes secret-input turns, exports ONLY
// final_answer (never fallback_last_candidate_assistant_message), preserves the
// earliest usable prompt anchor plus newest completed turns up to limit, and
// runs secret redaction + clamping completely outside the DB transaction.
func (s *Store) ReadCompletedTurnsForContext(ctx context.Context, sourceWorkerID string, limit int) (workerContextReadResult, error) {
	if err := ctx.Err(); err != nil {
		return workerContextReadResult{}, err
	}
	if limit <= 0 || limit > maxWorkerContextTurns {
		limit = maxWorkerContextTurns
	}
	res, selected, err := s.readCompletedTurnsSnapshot(ctx, sourceWorkerID, limit)
	if err != nil {
		return workerContextReadResult{}, err
	}

	out := make([]workerContextTurnRow, 0, len(selected))
	for _, item := range selected {
		if err := ctx.Err(); err != nil {
			return workerContextReadResult{}, err
		}
		answerText := ""
		if item.useFinal {
			if len(item.inlineRaw) > 0 {
				answerText = string(item.inlineRaw)
			} else if len(item.chunkRaw) > 0 {
				// Run full secret redaction OUTSIDE SQLite transaction BEFORE
				// truncating to maxWorkerContextPerTurnB so PEM/secret closing markers stay intact.
				redacted := contexts.RedactText(string(item.chunkRaw))
				if len(redacted) > maxWorkerContextPerTurnB {
					redacted = redacted[:clampUTF8String(redacted, maxWorkerContextPerTurnB)]
				}
				answerText = redacted
			}
		}
		out = append(out, workerContextTurnRow{
			Turn:       item.turn,
			PromptText: string(item.promptRaw),
			AnswerText: answerText,
		})
	}
	res.Rows = out
	return res, nil
}

func (s *Store) readCompletedTurnsSnapshot(ctx context.Context, sourceWorkerID string, limit int) (workerContextReadResult, []rawSelectedContextTurn, error) {
	s.readMu.RLock()
	defer s.readMu.RUnlock()
	if err := ctx.Err(); err != nil {
		return workerContextReadResult{}, nil, err
	}
	if s.readDB == nil {
		return workerContextReadResult{}, nil, ErrStoreClosed
	}
	tx, err := s.readDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return workerContextReadResult{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var prunedCount int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(pruned_turns, 0) FROM worker_history_pruned WHERE worker_id=?`, sourceWorkerID).Scan(&prunedCount); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return workerContextReadResult{}, nil, err
	}
	res := workerContextReadResult{HasExpired: prunedCount > 0}

	type metaRow struct {
		turnID   string
		turn     Turn
		useFinal bool
	}
	recentCap := max(1, limit-1)
	if limit == 1 {
		recentCap = 1
	}
	recentDesc := make([]metaRow, 0, limit)
	var earliestAnchor *metaRow

	rows, err := tx.QueryContext(ctx, `
		SELECT t.turn_id, t.turn_seq, t.body,
		       COALESCE(LENGTH(p.body), 0),
		       CASE WHEN TRIM(CAST(COALESCE(p.body, X'') AS TEXT), ' ' || char(9, 10, 13)) <> '' THEN 1 ELSE 0 END,
		       COALESCE(r.byte_len, 0),
		       COALESCE(LENGTH(r.body), 0)
		FROM turns t
		LEFT JOIN turn_prompts p ON p.turn_id = t.turn_id
		LEFT JOIN turn_results r ON r.turn_id = t.turn_id
		WHERE t.worker_id=? AND t.state=?
		ORDER BY CASE WHEN t.turn_seq > 0 THEN 0 ELSE 1 END ASC, t.turn_seq DESC, t.started_at DESC, t.turn_id DESC`,
		sourceWorkerID, TurnCompleted,
	)
	if err != nil {
		return workerContextReadResult{}, nil, err
	}
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			rows.Close()
			return workerContextReadResult{}, nil, err
		}
		var (
			id             string
			seq            int
			turnBody       []byte
			promptLen      int
			hasPromptTrim  int
			resTotal       int
			resInlineBytes int
		)
		if err := rows.Scan(&id, &seq, &turnBody, &promptLen, &hasPromptTrim, &resTotal, &resInlineBytes); err != nil {
			rows.Close()
			return workerContextReadResult{}, nil, err
		}
		t, err := decodeTurnRow(seq, turnBody)
		if err != nil {
			rows.Close()
			return workerContextReadResult{}, nil, err
		}
		if t.HasSecretInput {
			res.HasSecretSkipped = true
			continue
		}
		if t.PromptBytes > 0 && promptLen == 0 {
			res.HasExpired = true
		}
		isFinal := t.AnswerAvailable && t.AnswerSource == AnswerSourceFinal
		if isFinal && resInlineBytes == 0 && resTotal == 0 && t.ResultBytes > 0 {
			res.HasExpired = true
		}
		hasPrompt := hasPromptTrim != 0
		hasAnswer := isFinal && (resInlineBytes > 0 || resTotal > 0)
		if !hasPrompt && !hasAnswer {
			continue
		}
		mr := metaRow{turnID: id, turn: t, useFinal: hasAnswer}
		if len(recentDesc) < limit {
			recentDesc = append(recentDesc, mr)
		} else {
			res.OmittedTurns++
			if hasPrompt {
				cp := mr
				earliestAnchor = &cp
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return workerContextReadResult{}, nil, err
	}
	rows.Close()

	selectedDesc := recentDesc
	if earliestAnchor != nil && len(selectedDesc) >= limit && limit > 1 {
		selectedDesc = append(selectedDesc[:recentCap], *earliestAnchor)
	}
	for l, r := 0, len(selectedDesc)-1; l < r; l, r = l+1, r-1 {
		selectedDesc[l], selectedDesc[r] = selectedDesc[r], selectedDesc[l]
	}

	selected := make([]rawSelectedContextTurn, 0, len(selectedDesc))
	for _, m := range selectedDesc {
		if err := ctx.Err(); err != nil {
			return workerContextReadResult{}, nil, err
		}
		promptRaw, inlineRaw, chunkRaw, err := readSingleTurnContextBodiesTx(ctx, tx, m.turnID, m.useFinal)
		if err != nil {
			return workerContextReadResult{}, nil, err
		}
		selected = append(selected, rawSelectedContextTurn{
			turn:      m.turn,
			promptRaw: promptRaw,
			inlineRaw: inlineRaw,
			chunkRaw:  chunkRaw,
			useFinal:  m.useFinal,
		})
	}
	return res, selected, nil
}

func readSingleTurnContextBodiesTx(ctx context.Context, tx *sql.Tx, turnID string, wantAnswer bool) (promptRaw, inlineRaw, chunkRaw []byte, err error) {
	if qErr := tx.QueryRowContext(ctx, `SELECT body FROM turn_prompts WHERE turn_id=?`, turnID).Scan(&promptRaw); qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
		return nil, nil, nil, qErr
	}
	promptRaw = append([]byte(nil), promptRaw...)
	if !wantAnswer {
		return promptRaw, nil, nil, nil
	}
	var resTotal int
	if qErr := tx.QueryRowContext(ctx, `SELECT byte_len, body FROM turn_results WHERE turn_id=?`, turnID).Scan(&resTotal, &inlineRaw); qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
		return nil, nil, nil, qErr
	}
	if len(inlineRaw) > 0 {
		return promptRaw, append([]byte(nil), inlineRaw...), nil, nil
	}
	if resTotal <= 0 {
		return promptRaw, nil, nil, nil
	}
	rows, qErr := tx.QueryContext(ctx, `SELECT body FROM turn_result_chunks WHERE turn_id=? ORDER BY chunk_idx ASC`, turnID)
	if qErr != nil {
		return nil, nil, nil, qErr
	}
	defer rows.Close()
	buf := make([]byte, 0, min(resTotal, 32<<10))
	const hardCap = MaxResultBytes + (64 << 10)
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		var chunk []byte
		if err := rows.Scan(&chunk); err != nil {
			return nil, nil, nil, err
		}
		if len(buf)+len(chunk) > hardCap {
			rem := hardCap - len(buf)
			if rem > 0 {
				buf = append(buf, chunk[:clampUTF8Bytes(chunk, rem)]...)
			}
			break
		}
		buf = append(buf, chunk...)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	return promptRaw, nil, buf, nil
}
