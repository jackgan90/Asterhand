package workers

import (
	"database/sql"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type breakpoint3Commit struct {
	workerID        string
	turnID          string
	zeroWrite       bool
	stopUnconfirmed bool
	lockRoot        string
	lockKey         string
	turnState       string // used only when zeroWrite && !stopUnconfirmed
	errCode         string
	errMsg          string
	revoked         bool
	revokeReason    string
	nativeTurnID    string
	afterVCS        *VCSSnapshot
	latestSeq       int64
	now             time.Time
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

	if in.zeroWrite && !in.stopUnconfirmed {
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
	if in.stopUnconfirmed && t.AccessMode == harnesses.AccessWorkspaceWrite {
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
