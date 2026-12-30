package workers

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (s *Service) markInterruptedOnStartup() error {
	pending, err := s.store.ListNonTerminalTurns()
	if err != nil {
		return err
	}
	now := s.now().UTC()
	for _, t := range pending {
		if t.State == TurnReconcile {
			if err := s.restoreRetainedWriteLockOnStartup(t, now); err != nil {
				return err
			}
			continue
		}
		t.State = TurnReconcile
		t.PendingInteraction = nil
		t.UpdatedAt = now
		if t.ErrorCode == "" {
			t.ErrorCode = "node_restarted"
			t.ErrorMessage = "Node restarted while turn was in progress; reconcile or manually resolve before sending new turns"
		}
		if t.AccessMode == harnesses.AccessWorkspaceWrite {
			t.WriteLockRetained = true
			if t.WriteLockReason == "" {
				t.WriteLockReason = t.ErrorCode
			}
		}
		var workerToSave *Worker
		if w, err := s.store.GetWorker(t.WorkerID); err == nil && w.State != WorkerClosed {
			w.State = WorkerReconcile
			w.ActiveTurnID = t.ID
			w.UpdatedAt = now
			workerToSave = &w
		}
		if err := s.store.SaveTurnAndWorker(t, workerToSave); err != nil {
			return err
		}
		if err := s.restoreRetainedWriteLockOnStartup(t, now); err != nil {
			return err
		}
	}
	if err := s.startupContextRecovery(now); err != nil {
		return err
	}
	s.pruneHistory(now)
	return s.syncDevWriteLocks(context.Background())
}

func (s *Service) pruneHistory(now time.Time) {
	s.pruneContextSnapshots(now)
	s.store.PruneDetailsAndCap(now)
	expired, err := s.store.ListExpiredTerminalTurns(now)
	if err != nil || len(expired) == 0 {
		return
	}
	s.mu.Lock()
	hook := s.beforePruneTerminalTurns
	s.mu.Unlock()
	var keepIDs []string
	if hook != nil {
		var hErr error
		keepIDs, hErr = hook(s, expired, now)
		if hErr != nil {
			return
		}
	}
	_ = s.store.DeleteExpiredTerminalTurns(now, keepIDs)
}

func (s *Service) restoreRetainedWriteLockOnStartup(t Turn, now time.Time) error {
	if t.AccessMode != harnesses.AccessWorkspaceWrite {
		return nil
	}
	if !t.WriteLockRetained && t.ErrorCode != "process_stop_unconfirmed" {
		return nil
	}
	root := strings.TrimSpace(t.WriteLockRoot)
	key := strings.TrimSpace(t.WriteLockKey)
	if root == "" || key == "" {
		if w, err := s.store.GetWorker(t.WorkerID); err == nil {
			if root == "" {
				root = w.WorkspaceRoot
			}
			if key == "" {
				key = w.WorktreeKey
			}
		}
	}
	// Preserve the dispatch-time WriteLockKey as an immutable fact of this turn;
	// only backfill from live git topology when legacy records have no key.
	if key == "" && root != "" {
		if liveKey, _ := harnesses.WorktreeKey(root); liveKey != "" {
			key = liveKey
		}
	}
	// Legacy turns may outlive the Worker. Its saved absolute key is at
	// least as broad as the original directory, so it remains a safe lock.
	if root == "" && filepath.IsAbs(key) {
		root = filepath.Clean(key)
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(key) {
		return fmt.Errorf("cannot recover workspace write lock for turn %s", t.ID)
	}
	s.mu.Lock()
	s.writeLocks[t.ID] = worktreeLock{
		turnID:        t.ID,
		workerID:      t.WorkerID,
		workspaceRoot: root,
		worktreeKey:   key,
		retained:      true,
	}
	s.mu.Unlock()
	if !t.WriteLockRetained || t.WriteLockRoot != root || t.WriteLockKey != key || t.WriteLockReason == "" {
		t.WriteLockRetained = true
		t.WriteLockRoot = root
		t.WriteLockKey = key
		if t.WriteLockReason == "" {
			t.WriteLockReason = t.ErrorCode
		}
		t.UpdatedAt = now
		if err := s.store.SaveTurn(t); err != nil {
			return err
		}
	}
	return nil
}

// BeginStop integrates into App.RequestStop(confirmed). Active worker turns
// block unconfirmed stop; idle resident adapter processes and read-only probes
// do not (and probes are cancelled immediately once stop is committed).
func (s *Service) BeginStop(confirmed bool, next func() bool) bool {
	s.mu.Lock()
	if !confirmed && len(s.activeTurns) > 0 {
		s.mu.Unlock()
		return false
	}
	if next != nil && !next() {
		s.mu.Unlock()
		return false
	}
	s.stopping = true
	probeCancel, toCancel := s.modelCatalog.detachAllActiveProbesLocked()
	extractCancel := s.contextDelivery.extractCancel
	s.mu.Unlock()

	if extractCancel != nil {
		extractCancel()
	}
	cancelDetachedModelProbes(probeCancel, toCancel)
	return true
}

func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.stopping = true
	turns := make([]*runningTurn, 0, len(s.activeTurns))
	for _, rt := range s.activeTurns {
		rt.cancelled = true
		turns = append(turns, rt)
	}
	probeCancel, toCancel := s.modelCatalog.detachAllActiveProbesLocked()
	extractCancel := s.contextDelivery.extractCancel
	s.mu.Unlock()

	if extractCancel != nil {
		extractCancel()
	}
	cancelDetachedModelProbes(probeCancel, toCancel)
	s.reaperOnce.Do(func() { close(s.reaperStop) })
	for _, rt := range turns {
		rt.signalCancel()
	}

	waitDone, drained, closeTimeoutErr := s.waitForDrainOnClose(ctx, turns)

	s.mu.Lock()
	retryLocks := drained && s.devWriteLocksDirty
	residents := s.residentPool.detachAllLocked()
	s.closed = true
	s.mu.Unlock()

	var errs []error
	if retryLocks {
		// A cancelled caller may still drain during the force-stop grace period.
		// Give the final snapshot its own bounded chance to acquire the group lock.
		syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
		err := s.syncDevWriteLocks(syncCtx)
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("publish development write locks on close: %w", err))
		}
	}
	s.closeDetachedResidents(residents)
	s.readOnlyMCP.Close()
	errs = append(errs, s.collectCloseTurnAndProbeErrors(ctx, turns)...)

	if !drained {
		// Never close the database while background goroutines may still touch it.
		go func() {
			<-waitDone
			_ = s.flushAllPendingLateAcks()
			_ = s.store.Close()
		}()
		if closeTimeoutErr == nil {
			closeTimeoutErr = context.DeadlineExceeded
		}
		errs = append(errs, fmt.Errorf("workers service close timed out waiting for active goroutines: %w", closeTimeoutErr))
		return errors.Join(errs...)
	}
	if flushErr := s.flushAllPendingLateAcks(); flushErr != nil {
		errs = append(errs, flushErr)
	}
	if storeErr := s.store.Close(); storeErr != nil {
		errs = append(errs, storeErr)
	}
	return errors.Join(errs...)
}

func (s *Service) waitForDrainOnClose(ctx context.Context, turns []*runningTurn) (<-chan struct{}, bool, error) {
	waitDone := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		return waitDone, true, nil
	case <-ctx.Done():
		closeTimeoutErr := ctx.Err()
		for _, rt := range turns {
			rt.signalForceKill()
		}
		// Prefer letting the turn runner arbitrate ForceKill and persist
		// reconciliation_required / retained write locks; fall back to direct
		// ForceKill if an adapter ignores InterruptTurn cancellation.
		select {
		case <-waitDone:
			return waitDone, true, closeTimeoutErr
		case <-time.After(300 * time.Millisecond):
			s.forceKillActiveTurnsOnClose()
			select {
			case <-waitDone:
				return waitDone, true, closeTimeoutErr
			case <-time.After(2 * time.Second):
				return waitDone, false, closeTimeoutErr
			}
		}
	}
}

func (s *Service) collectCloseTurnAndProbeErrors(ctx context.Context, turns []*runningTurn) []error {
	var errs []error
	s.mu.Lock()
	for _, rt := range turns {
		if rt.stopErr != nil {
			errs = append(errs, rt.stopErr)
		} else if rt.forceKillErr != nil {
			errs = append(errs, rt.forceKillErr)
		}
		if rt.persistErr != nil {
			errs = append(errs, rt.persistErr)
		}
	}
	stoppingProbes := s.modelCatalog.takeStoppingProbesLocked()
	s.mu.Unlock()

	for _, ap := range stoppingProbes {
		if ap == nil {
			continue
		}
		if kErr := ap.awaitKill(ctx); kErr != nil {
			errs = append(errs, kErr)
		}
	}
	return errs
}

func (s *Service) forceKillActiveTurnsOnClose() {
	type killTarget struct {
		rt     *runningTurn
		ad     Adapter
		handle ThreadHandle
	}
	var targets []killTarget
	s.mu.Lock()
	for _, rt := range s.activeTurns {
		if rt.handle != nil {
			if ad := s.adapters[rt.harnessID]; ad != nil {
				targets = append(targets, killTarget{rt: rt, ad: ad, handle: *rt.handle})
			}
		}
	}
	s.mu.Unlock()
	for _, kt := range targets {
		if kErr := kt.ad.ForceKill(kt.handle); kErr != nil {
			s.mu.Lock()
			if kt.rt.forceKillErr == nil {
				kt.rt.forceKillErr = kErr
			}
			s.mu.Unlock()
		}
	}
}

func (s *Service) idleReaperLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var retry <-chan time.Time
	for {
		select {
		case <-s.reaperStop:
			return
		case <-s.devWriteLocksWake:
			if retry == nil {
				retry = time.After(100 * time.Millisecond)
			}
		case <-retry:
			retry = nil
			s.mu.Lock()
			busy := s.retryDevWriteLocksLocked()
			s.mu.Unlock()
			if busy {
				retry = time.After(500 * time.Millisecond)
			}
		case <-ticker.C:
			s.reapIdleResidents()
		}
	}
}

// RevokeWorkspace aborts pending or in-flight turns whose workspace was removed
// or whose access_mode now exceeds newMaxAccess.
func (s *Service) RevokeWorkspace(workspaceID, newMaxAccess string) {
	newRank := harnesses.AccessModeRank(newMaxAccess)
	reason := "Workspace authorization was revoked"
	if newRank > 0 {
		reason = "Workspace access mode was downgraded below turn requirement"
	}
	s.mu.Lock()
	targets := []*runningTurn{}
	for _, rt := range s.activeTurns {
		if rt.workspaceID == workspaceID && (newRank == 0 || harnesses.AccessModeRank(rt.accessMode) > newRank) {
			rt.revoked = true
			rt.cancelled = true
			rt.revokeReason = reason
			targets = append(targets, rt)
		}
	}
	s.mu.Unlock()
	for _, rt := range targets {
		rt.signalCancel()
	}
}

// RevokeWorkerHarness aborts pending or in-flight turns running on harnessID,
// and revokes stale model-catalog probes and cached entries for that harness.
func (s *Service) RevokeWorkerHarness(harnessID string) {
	reason := "Worker harness collaboration authorization was disabled"
	s.mu.Lock()
	// Read live harness policy & epoch while holding s.mu so re-enables and new
	// turns/probes cannot interleave between reading the snapshot and revoking state.
	latestEnabled, latestEpoch := false, uint64(0)
	hasPolicy := false
	if s.harnesses != nil {
		hasPolicy = true
		_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			latestEnabled = snap.Enabled
			latestEpoch = snap.Epoch
			return nil
		})
	}
	targets := []*runningTurn{}
	for _, rt := range s.activeTurns {
		if rt.harnessID == harnessID && (!hasPolicy || !latestEnabled || rt.targetWorkerEpoch == 0 || rt.targetWorkerEpoch < latestEpoch) {
			rt.revoked = true
			rt.cancelled = true
			rt.revokeReason = reason
			targets = append(targets, rt)
		}
	}
	staleProbes := s.modelCatalog.revokeHarnessLocked(harnessID, hasPolicy, latestEnabled, latestEpoch)
	s.mu.Unlock()
	for _, rt := range targets {
		rt.signalCancel()
	}
	cancelDetachedModelProbes(nil, staleProbes)
}

// RevokeWorkerWriteHarness aborts only workspace_write turns on harnessID admitted
// before newWriteEpoch when write permission is disabled while read_only remains on.
func (s *Service) RevokeWorkerWriteHarness(harnessID string, newWriteEpoch uint64) {
	reason := "Worker harness workspace_write authorization was disabled"
	s.mu.Lock()
	targets := []*runningTurn{}
	for _, rt := range s.activeTurns {
		if rt.harnessID == harnessID && rt.accessMode == harnesses.AccessWorkspaceWrite && (newWriteEpoch == 0 || rt.targetWriteEpoch < newWriteEpoch) {
			rt.revoked = true
			rt.cancelled = true
			rt.revokeReason = reason
			targets = append(targets, rt)
		}
	}
	s.mu.Unlock()
	for _, rt := range targets {
		rt.signalCancel()
	}
}

// RevokeCaller aborts active collaboration turns started by callerID under an
// older collaboration epoch when caller collaboration is disabled or its
// credential is revoked/rotated. General operations and turns authenticated
// with a newer credential epoch are untouched.
func (s *Service) RevokeCaller(callerID string, newEpoch uint64) {
	if callerID == "" {
		return
	}
	reason := "Caller collaboration authorization or credential was revoked or rotated"
	s.mu.Lock()
	targets := []*runningTurn{}
	for _, rt := range s.activeTurns {
		if rt.callerID == callerID && (newEpoch == 0 || rt.callerEpoch < newEpoch) {
			rt.revoked = true
			rt.cancelled = true
			rt.revokeReason = reason
			targets = append(targets, rt)
		}
	}
	s.mu.Unlock()
	for _, rt := range targets {
		rt.signalCancel()
	}
}

func (s *Service) validateReconcileTargetLocked(w Worker, ownerTurnID string) error {
	if curW, err := s.store.GetWorker(w.ID); err != nil || curW.State == WorkerClosed || (w.SessionEpoch > 0 && curW.SessionEpoch != w.SessionEpoch) {
		return errTurnStateStale
	}
	if activeTID, busy := s.workerTurn[w.ID]; busy && activeTID != ownerTurnID {
		return errTurnStateStale
	}
	if curTurn, err := s.store.GetTurn(ownerTurnID); err != nil || curTurn.State != TurnReconcile {
		return errTurnStateStale
	}
	return nil
}
