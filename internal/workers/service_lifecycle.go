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
	toCancel := s.detachAllActiveProbesLocked()
	probeCancel := s.probeCancel
	extractCancel := s.extractCancel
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
	toCancel := s.detachAllActiveProbesLocked()
	probeCancel := s.probeCancel
	extractCancel := s.extractCancel
	s.mu.Unlock()

	if extractCancel != nil {
		extractCancel()
	}
	cancelDetachedModelProbes(probeCancel, toCancel)
	s.reaperOnce.Do(func() { close(s.reaperStop) })

	for _, rt := range turns {
		rt.signalCancel()
	}

	waitDone := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(waitDone)
	}()
	drained := false
	var closeTimeoutErr error
	select {
	case <-waitDone:
		drained = true
	case <-ctx.Done():
		closeTimeoutErr = ctx.Err()
		for _, rt := range turns {
			rt.signalForceKill()
		}
		// Prefer letting the turn runner arbitrate ForceKill and persist
		// reconciliation_required / retained write locks; fall back to direct
		// ForceKill if an adapter ignores InterruptTurn cancellation.
		select {
		case <-waitDone:
			drained = true
		case <-time.After(300 * time.Millisecond):
			s.forceKillActiveTurnsOnClose()
			select {
			case <-waitDone:
				drained = true
			case <-time.After(2 * time.Second):
			}
		}
	}

	s.mu.Lock()
	retryLocks := drained && s.devWriteLocksDirty
	residents := make([]*residentProc, 0, len(s.residents))
	for k, rp := range s.residents {
		residents = append(residents, rp)
		delete(s.residents, k)
	}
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
	for _, rp := range residents {
		if ad := s.adapters[rp.harnessID]; ad != nil {
			_ = ad.CloseThread(rp.handle)
		}
	}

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
	stoppingProbes := append([]*activeModelProbe(nil), s.stoppingProbes...)
	s.stoppingProbes = nil
	s.mu.Unlock()

	for _, ap := range stoppingProbes {
		if ap == nil {
			continue
		}
		if kErr := ap.awaitKill(ctx); kErr != nil {
			errs = append(errs, kErr)
		}
	}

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

func residentMatchesPolicy(rp *residentProc, exe string, policyEpoch uint64, forReconcile bool) bool {
	if forReconcile {
		return true
	}
	if exe != "" && rp.executable != "" && !harnesses.SamePath(rp.executable, exe) {
		return false
	}
	if exe != "" && rp.executable == "" {
		return false
	}
	if policyEpoch > 0 && rp.policyEpoch > 0 && rp.policyEpoch != policyEpoch {
		return false
	}
	return true
}

func (s *Service) acquireHandle(ctx context.Context, adapter Adapter, w Worker, exe, ownerTurnID string, forReconcile bool, policyEpoch uint64) (ThreadHandle, error) {
	if err := ctx.Err(); err != nil {
		return ThreadHandle{}, err
	}
	var staleEvicted *residentProc
	s.mu.Lock()
	if forReconcile {
		if err := s.validateReconcileTargetLocked(w, ownerTurnID); err != nil {
			s.mu.Unlock()
			return ThreadHandle{}, err
		}
	}
	if rp, ok := s.residents[w.ID]; ok {
		if (!forReconcile || w.NativeSessionID == "" || rp.handle.NativeSessionID == w.NativeSessionID) &&
			residentMatchesPolicy(rp, exe, policyEpoch, forReconcile) {
			rp.lastUsedAt = s.now().UTC()
			h := rp.handle
			s.mu.Unlock()
			return h, nil
		}
		if !forReconcile {
			staleEvicted = rp
			delete(s.residents, w.ID)
		}
	}
	var oldestEvicted *residentProc
	if len(s.residents) >= s.budgets.MaxResidentProcs {
		var oldestKey string
		var oldestTime time.Time
		for k, rp := range s.residents {
			if _, active := s.workerTurn[k]; active {
				continue
			}
			if oldestKey == "" || rp.lastUsedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = rp.lastUsedAt
			}
		}
		if oldestKey != "" {
			oldestEvicted = s.residents[oldestKey]
			delete(s.residents, oldestKey)
		}
	}
	s.mu.Unlock()
	if staleEvicted != nil {
		if ad := s.adapters[staleEvicted.harnessID]; ad != nil {
			_ = ad.CloseThread(staleEvicted.handle)
		}
	}
	if oldestEvicted != nil {
		if ad := s.adapters[oldestEvicted.harnessID]; ad != nil {
			_ = ad.CloseThread(oldestEvicted.handle)
		}
	}
	if err := ctx.Err(); err != nil {
		return ThreadHandle{}, err
	}

	openApproval := w.EffectiveApprovalMode
	if w.ApprovalMode == ApprovalModeAuto {
		if caps, ok := harnesses.StaticCapabilities(w.HarnessID); ok && caps.SupportsAutoApproval {
			openApproval = w.ApprovalMode
		}
	}
	checkPolicy, admitResume := s.buildOpenPolicyGuards(w, policyEpoch, forReconcile)

	h, err := adapter.OpenThread(ctx, ThreadOpenSpec{
		WorkerID:                     w.ID,
		Executable:                   exe,
		WorkspaceRoot:                w.WorkspaceRoot,
		NodeHome:                     s.home,
		AccessMode:                   w.AccessMode,
		ApprovalMode:                 openApproval,
		MemoryMode:                   w.MemoryMode,
		SessionAutoApprove:           w.SessionAutoApprove,
		Model:                        w.Model,
		ReasoningEffort:              w.ReasoningEffort,
		NativeDefaultsCaptured:       w.NativeDefaultsCaptured,
		NativeDefaultModel:           w.NativeDefaultModel,
		NativeDefaultReasoningEffort: w.NativeDefaultReasoningEffort,
		RoleHint:                     w.RoleHint,
		NativeSessionID:              w.NativeSessionID,
		AdmitResume:                  admitResume,
		CheckPolicy:                  checkPolicy,
	})
	if err != nil {
		return ThreadHandle{}, err
	}
	s.mu.Lock()
	chosen, redundant, regErr := s.registerResidentLocked(ctx, w, h, exe, policyEpoch, ownerTurnID, forReconcile)
	s.mu.Unlock()
	if redundant != nil {
		_ = adapter.CloseThread(*redundant)
	}
	if regErr != nil {
		return ThreadHandle{}, regErr
	}
	return chosen, nil
}

func (s *Service) buildOpenPolicyGuards(w Worker, policyEpoch uint64, forReconcile bool) (func() error, func(ctx context.Context, proc workerProcess, resume func() error) error) {
	validate := func(snap harnesses.WorkerPolicySnapshot) error {
		if !snap.Enabled {
			return errors.New("forbidden: target harness worker authorization was revoked")
		}
		if w.AccessMode == harnesses.AccessWorkspaceWrite && !snap.AllowWorkspaceWrite {
			return errors.New("forbidden: workspace_write authorization was revoked")
		}
		if policyEpoch > 0 && snap.Epoch != policyEpoch {
			return errors.New("forbidden: target harness policy changed")
		}
		return nil
	}
	checkPolicy := func() error {
		if s.harnesses == nil {
			return nil
		}
		return s.harnesses.WithWorkerPolicySnapshot(w.HarnessID, validate)
	}
	if forReconcile || s.harnesses == nil {
		return checkPolicy, nil
	}
	admitResume := func(curCtx context.Context, _ workerProcess, resume func() error) error {
		s.mu.Lock()
		stopping := s.stopping || s.closed
		s.mu.Unlock()
		if stopping {
			return errors.New("service stopping")
		}
		if curCtx != nil {
			if err := curCtx.Err(); err != nil {
				return err
			}
		}
		return s.harnesses.WithWorkerPolicySnapshot(w.HarnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			if err := validate(snap); err != nil {
				return err
			}
			return resume()
		})
	}
	return checkPolicy, admitResume
}

func (s *Service) registerResidentLocked(ctx context.Context, w Worker, h ThreadHandle, exe string, policyEpoch uint64, ownerTurnID string, forReconcile bool) (ThreadHandle, *ThreadHandle, error) {
	if ctx.Err() != nil {
		return ThreadHandle{}, &h, ctx.Err()
	}
	if s.stopping || s.closed {
		return ThreadHandle{}, &h, errors.New("service stopping")
	}
	now := s.now().UTC()
	if curW, err := s.store.GetWorker(w.ID); err != nil || curW.State == WorkerClosed {
		return ThreadHandle{}, &h, errTurnStateStale
	}
	if forReconcile {
		if err := s.validateReconcileTargetLocked(w, ownerTurnID); err != nil {
			return ThreadHandle{}, &h, err
		}
	} else if activeTID, ok := s.workerTurn[w.ID]; !ok || activeTID != ownerTurnID {
		return ThreadHandle{}, &h, errTurnStateStale
	}
	var replaced *ThreadHandle
	if existing, exists := s.residents[w.ID]; exists {
		if (!forReconcile || w.NativeSessionID == "" || existing.handle.NativeSessionID == w.NativeSessionID) &&
			residentMatchesPolicy(existing, exe, policyEpoch, forReconcile) {
			existing.lastUsedAt = now
			return existing.handle, &h, nil
		}
		if forReconcile {
			return ThreadHandle{}, &h, errTurnStateStale
		}
		prev := existing.handle
		replaced = &prev
		delete(s.residents, w.ID)
	}
	s.nextResidentID++
	h.instanceID = s.nextResidentID
	s.residents[w.ID] = &residentProc{
		workerID:    w.ID,
		harnessID:   w.HarnessID,
		executable:  exe,
		policyEpoch: policyEpoch,
		handle:      h,
		lastUsedAt:  now,
	}
	return h, replaced, nil
}

func (s *Service) closeDetachedResident(rp *residentProc) {
	if rp == nil {
		return
	}
	if ad := s.adapters[rp.harnessID]; ad != nil {
		_ = ad.CloseThread(rp.handle)
	}
}

func (s *Service) evictResidentByHandle(h ThreadHandle) {
	s.mu.Lock()
	for k, rp := range s.residents {
		if sameHandle(rp.handle, h) {
			delete(s.residents, k)
		}
	}
	s.mu.Unlock()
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

func (s *Service) reapIdleResidents() {
	now := s.now().UTC()
	var toClose []*residentProc
	s.mu.Lock()
	s.retryDevWriteLocksLocked()
	for k, rp := range s.residents {
		if _, active := s.workerTurn[k]; active {
			continue
		}
		if now.Sub(rp.lastUsedAt) >= s.budgets.IdleRecycleTimeout {
			toClose = append(toClose, rp)
			delete(s.residents, k)
		}
	}
	s.mu.Unlock()
	for _, rp := range toClose {
		if ad := s.adapters[rp.harnessID]; ad != nil {
			_ = ad.CloseThread(rp.handle)
		}
	}
	_ = s.flushAllPendingLateAcks()
	s.pruneHistory(now)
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
	staleProbes := s.revokeModelCatalogLocked(harnessID, hasPolicy, latestEnabled, latestEpoch)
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
