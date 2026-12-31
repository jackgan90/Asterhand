package workers

import (
	"context"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// residentPool manages idle/active resident adapter handles for workers.
// All state-accessing *Locked methods require the caller to hold Service.mu
// so resident evictions stay atomic with worker/turn/store transitions.
type residentPool struct {
	residents      map[string]*residentProc
	nextResidentID uint64
}

func newResidentPool() residentPool {
	return residentPool{
		residents: map[string]*residentProc{},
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

func (p *residentPool) ensureInitLocked() {
	if p.residents == nil {
		p.residents = map[string]*residentProc{}
	}
}

func (p *residentPool) lookupReusableLocked(workerID, nativeSessionID, exe string, policyEpoch uint64, forReconcile bool, now time.Time) (ThreadHandle, bool, *residentProc) {
	rp, ok := p.residents[workerID]
	if !ok {
		return ThreadHandle{}, false, nil
	}
	if (!forReconcile || nativeSessionID == "" || rp.handle.NativeSessionID == nativeSessionID) &&
		residentMatchesPolicy(rp, exe, policyEpoch, forReconcile) {
		rp.lastUsedAt = now
		return rp.handle, true, nil
	}
	if !forReconcile {
		delete(p.residents, workerID)
		return ThreadHandle{}, false, rp
	}
	return ThreadHandle{}, false, nil
}

func (p *residentPool) evictOldestIdleIfFullLocked(maxResidents int, activeWorkers map[string]string) *residentProc {
	if len(p.residents) < maxResidents {
		return nil
	}
	var oldestKey string
	var oldestTime time.Time
	for k, rp := range p.residents {
		if _, active := activeWorkers[k]; active {
			continue
		}
		if oldestKey == "" || rp.lastUsedAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = rp.lastUsedAt
		}
	}
	if oldestKey == "" {
		return nil
	}
	evicted := p.residents[oldestKey]
	delete(p.residents, oldestKey)
	return evicted
}

func (p *residentPool) registerLocked(w Worker, h ThreadHandle, exe string, policyEpoch uint64, forReconcile bool, now time.Time) (ThreadHandle, *ThreadHandle, error) {
	p.ensureInitLocked()
	var replaced *ThreadHandle
	if existing, exists := p.residents[w.ID]; exists {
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
		delete(p.residents, w.ID)
	}
	p.nextResidentID++
	h.instanceID = p.nextResidentID
	p.residents[w.ID] = &residentProc{
		workerID:    w.ID,
		harnessID:   w.HarnessID,
		executable:  exe,
		policyEpoch: policyEpoch,
		handle:      h,
		lastUsedAt:  now,
	}
	return h, replaced, nil
}

func (p *residentPool) detachLocked(workerID string) *residentProc {
	rp, ok := p.residents[workerID]
	if !ok {
		return nil
	}
	delete(p.residents, workerID)
	return rp
}

func (p *residentPool) detachAllLocked() []*residentProc {
	out := make([]*residentProc, 0, len(p.residents))
	for k, rp := range p.residents {
		out = append(out, rp)
		delete(p.residents, k)
	}
	return out
}

func (p *residentPool) applyCommitActionLocked(workerID string, action residentCommitAction, updatedAt time.Time) *residentProc {
	rp, ok := p.residents[workerID]
	if !ok {
		return nil
	}
	switch action {
	case residentActionTouch:
		rp.lastUsedAt = updatedAt
	case residentActionEvict:
		delete(p.residents, workerID)
		return rp
	}
	return nil
}

func (p *residentPool) evictByHandleLocked(h ThreadHandle) {
	for k, rp := range p.residents {
		if sameHandle(rp.handle, h) {
			delete(p.residents, k)
		}
	}
}

func (p *residentPool) reapIdleLocked(activeWorkers map[string]string, idleTimeout time.Duration, now time.Time) []*residentProc {
	var toClose []*residentProc
	for k, rp := range p.residents {
		if _, active := activeWorkers[k]; active {
			continue
		}
		if now.Sub(rp.lastUsedAt) >= idleTimeout {
			toClose = append(toClose, rp)
			delete(p.residents, k)
		}
	}
	return toClose
}

func (s *Service) acquireHandle(ctx context.Context, adapter Adapter, w Worker, exe, ownerTurnID string, forReconcile bool, policyEpoch uint64) (ThreadHandle, error) {
	if err := ctx.Err(); err != nil {
		return ThreadHandle{}, err
	}
	var staleEvicted, oldestEvicted *residentProc
	s.mu.Lock()
	if forReconcile {
		if err := s.validateReconcileTargetLocked(w, ownerTurnID); err != nil {
			s.mu.Unlock()
			return ThreadHandle{}, err
		}
	}
	h, hit, stale := s.residentPool.lookupReusableLocked(w.ID, w.NativeSessionID, exe, policyEpoch, forReconcile, s.now().UTC())
	if hit {
		s.mu.Unlock()
		return h, nil
	}
	staleEvicted = stale
	oldestEvicted = s.residentPool.evictOldestIdleIfFullLocked(s.budgets.MaxResidentProcs, s.workerTurn)
	s.mu.Unlock()

	s.closeDetachedResident(staleEvicted)
	s.closeDetachedResident(oldestEvicted)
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

	var roMCP *ReadOnlyMCPEndpoint
	if !forReconcile && s.readOnlyMCP != nil && harnessNeedsReadOnlyMCP(w.HarnessID, w.AccessMode) {
		var bindErr error
		roMCP, bindErr = s.readOnlyMCP.Bind(readOnlyMCPBindSpec{
			WorkerID:      w.ID,
			HarnessID:     w.HarnessID,
			WorkspaceRoot: w.WorkspaceRoot,
			NodeHome:      s.home,
			CheckPolicy:   checkPolicy,
		})
		if bindErr != nil {
			return ThreadHandle{}, bindErr
		}
	}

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
		ServiceTier:                  w.ServiceTier,
		NativeDefaultsCaptured:       w.NativeDefaultsCaptured,
		NativeDefaultModel:           w.NativeDefaultModel,
		NativeDefaultReasoningEffort: w.NativeDefaultReasoningEffort,
		RoleHint:                     w.RoleHint,
		NativeSessionID:              w.NativeSessionID,
		ReadOnlyMCP:                  roMCP,
		AdmitResume:                  admitResume,
		CheckPolicy:                  checkPolicy,
	})
	if err != nil {
		roMCP.release()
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
	return s.residentPool.registerLocked(w, h, exe, policyEpoch, forReconcile, now)
}

func (s *Service) closeDetachedResident(rp *residentProc) {
	if rp == nil {
		return
	}
	if ad := s.adapters[rp.harnessID]; ad != nil {
		_ = ad.CloseThread(rp.handle)
	}
}

func (s *Service) closeDetachedResidents(rps []*residentProc) {
	for _, rp := range rps {
		s.closeDetachedResident(rp)
	}
}

func (s *Service) evictResidentByHandle(h ThreadHandle) {
	s.mu.Lock()
	s.residentPool.evictByHandleLocked(h)
	s.mu.Unlock()
}

func (s *Service) reapIdleResidents() {
	now := s.now().UTC()
	s.mu.Lock()
	s.retryDevWriteLocksLocked()
	toClose := s.residentPool.reapIdleLocked(s.workerTurn, s.budgets.IdleRecycleTimeout, now)
	s.mu.Unlock()
	s.closeDetachedResidents(toClose)
	_ = s.flushAllPendingLateAcks()
	s.pruneHistory(now)
}
