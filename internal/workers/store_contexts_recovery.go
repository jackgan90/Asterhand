package workers

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
)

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
