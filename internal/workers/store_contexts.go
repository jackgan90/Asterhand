package workers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
