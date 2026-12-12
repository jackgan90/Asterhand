package workers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strconv"
)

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
