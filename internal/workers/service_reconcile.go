package workers

import (
	"context"
	"errors"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// ReconcileTurn attempts exact correlation recovery via client_correlation_id.
// Never guesses by prompt equality; if revocation_requested was persisted, late
// native completion only appends audit facts and never promotes to completed.
func (s *Service) ReconcileTurn(ctx context.Context, turnID string) (Turn, error) {
	turn, err := s.reconcileTurn(ctx, turnID)
	if err == nil {
		s.notifyActiveTurnsChanged()
	}
	return turn, err
}

func (s *Service) reconcileTurn(ctx context.Context, turnID string) (Turn, error) {
	s.mu.Lock()
	activeRT, stillActive := s.activeTurns[turnID]
	var waitDoneCh <-chan struct{}
	if stillActive && activeRT != nil {
		waitDoneCh = activeRT.doneCh
	}
	s.mu.Unlock()
	if stillActive {
		if waitDoneCh == nil {
			t, err := s.store.GetTurn(turnID)
			if errors.Is(err, ErrNotFound) {
				return Turn{}, core.Fail("not_found", "Turn not found")
			}
			return t, err
		}
		select {
		case <-waitDoneCh:
		case <-ctx.Done():
			t, err := s.store.GetTurn(turnID)
			if errors.Is(err, ErrNotFound) {
				return Turn{}, core.Fail("not_found", "Turn not found")
			}
			return t, err
		}
	}
	if _, _, fErr := s.flushPendingReconcile(turnID); fErr != nil {
		return Turn{}, fErr
	}
	if lErr := s.flushPendingLateAck(turnID); lErr != nil {
		return Turn{}, lErr
	}
	t, err := s.store.GetTurn(turnID)
	if errors.Is(err, ErrNotFound) {
		return Turn{}, core.Fail("not_found", "Turn not found")
	}
	if err != nil {
		return Turn{}, err
	}
	if t.State != TurnReconcile {
		return t, nil
	}
	w, err := s.store.GetWorker(t.WorkerID)
	if err != nil {
		return Turn{}, err
	}
	candidateSID := ""
	probeWorker := w
	if w.NativeSessionID == "" {
		if snap, sErr := s.store.GetContextSnapshotMeta(w.ID); sErr == nil &&
			snap.AttemptTurnID == t.ID &&
			snap.AttemptNativeSessionID != "" &&
			(snap.AttemptEpoch == 0 || snap.AttemptEpoch == w.SessionEpoch) {
			candidateSID = snap.AttemptNativeSessionID
			probeWorker.NativeSessionID = candidateSID
		} else {
			return t, nil
		}
	}
	adapter := s.adapters[w.HarnessID]
	if adapter == nil {
		return t, nil
	}
	if !s.descriptorFor(w.HarnessID).SupportsTurnHistoryInspect {
		return t, nil
	}
	_, exe := s.harnesses.IsWorkerEnabled(w.HarnessID)

	probeCtx, handle, cleanup, stale, ok := s.openReconcileProbeHandle(ctx, adapter, w, probeWorker, t.ID, candidateSID, exe)
	if stale {
		if latest, gErr := s.store.GetTurn(turnID); gErr == nil {
			return latest, nil
		}
		return t, nil
	}
	if !ok {
		return t, nil
	}
	defer cleanup()
	nativeTurns, err := adapter.InspectThreadTurns(probeCtx, handle)
	if err != nil {
		return t, nil
	}
	var matches []NativeTurnRecord
	for _, nt := range nativeTurns {
		for _, it := range nt.Items {
			if it.Type == "userMessage" && it.ClientID != "" && it.ClientID == t.ClientCorrelationID {
				matches = append(matches, nt)
				break
			}
		}
	}
	if len(matches) != 1 {
		return t, nil
	}
	return s.commitReconciledMatch(&w, &t, matches[0], candidateSID)
}

func (s *Service) openReconcileProbeHandle(
	ctx context.Context, adapter Adapter, w, probeWorker Worker, turnID, candidateSID, exe string,
) (context.Context, ThreadHandle, func(), bool, bool) {
	if candidateSID == "" {
		handle, err := s.acquireHandle(ctx, adapter, probeWorker, exe, turnID, true, 0)
		if errors.Is(err, errTurnStateStale) {
			return ctx, ThreadHandle{}, nil, true, false
		}
		if err != nil {
			return ctx, ThreadHandle{}, nil, false, false
		}
		return ctx, handle, func() {}, false, true
	}
	// Candidate-SID reconciliation uses an isolated, capacity-bounded,
	// shutdown-tracked ephemeral probe handle so it can NEVER reuse or
	// evict a live resident owned by another session epoch and never
	// outlives Service.Close.
	s.mu.Lock()
	if s.stopping || s.closed {
		s.mu.Unlock()
		return ctx, ThreadHandle{}, nil, false, false
	}
	if s.validateReconcileTargetLocked(w, turnID) != nil {
		s.mu.Unlock()
		return ctx, ThreadHandle{}, nil, true, false
	}
	baseCtx := s.contextDelivery.extractCtx
	s.wg.Add(1)
	s.mu.Unlock()

	probeCtx, cancelProbe := context.WithCancel(ctx)
	var stopWatch func() bool
	if baseCtx != nil {
		stopWatch = context.AfterFunc(baseCtx, cancelProbe)
	}
	releaseBase := func() {
		if stopWatch != nil {
			stopWatch()
		}
		cancelProbe()
		s.wg.Done()
	}
	select {
	case s.contextDelivery.reconcileProbeSlots <- struct{}{}:
	case <-probeCtx.Done():
		releaseBase()
		return ctx, ThreadHandle{}, nil, false, false
	}
	handle, err := adapter.OpenThread(probeCtx, ThreadOpenSpec{
		WorkerID:                     probeWorker.ID,
		Executable:                   exe,
		WorkspaceRoot:                probeWorker.WorkspaceRoot,
		AccessMode:                   probeWorker.AccessMode,
		ApprovalMode:                 probeWorker.EffectiveApprovalMode,
		MemoryMode:                   probeWorker.MemoryMode,
		SessionAutoApprove:           probeWorker.SessionAutoApprove,
		Model:                        probeWorker.Model,
		ReasoningEffort:              probeWorker.ReasoningEffort,
		ServiceTier:                  probeWorker.ServiceTier,
		NativeDefaultsCaptured:       probeWorker.NativeDefaultsCaptured,
		NativeDefaultModel:           probeWorker.NativeDefaultModel,
		NativeDefaultReasoningEffort: probeWorker.NativeDefaultReasoningEffort,
		RoleHint:                     probeWorker.RoleHint,
		NativeSessionID:              candidateSID,
	})
	if err != nil {
		<-s.contextDelivery.reconcileProbeSlots
		releaseBase()
		return ctx, ThreadHandle{}, nil, false, false
	}
	stopProbeKill := context.AfterFunc(probeCtx, func() { _ = adapter.ForceKill(handle) })
	cleanup := func() {
		_ = adapter.CloseThread(handle)
		stopProbeKill()
		<-s.contextDelivery.reconcileProbeSlots
		releaseBase()
	}
	return probeCtx, handle, cleanup, false, true
}

// ResolveTurn lets an operator explicitly close a reconciliation_required turn
// with an audit reason without faking success, unblocking the worker.
func (s *Service) ResolveTurn(turnID, actor, reason string) (Turn, error) {
	if strings.TrimSpace(reason) == "" {
		return Turn{}, core.Fail("invalid_parameters", "Resolution reason is required")
	}
	if _, _, fErr := s.flushPendingReconcile(turnID); fErr != nil {
		return Turn{}, fErr
	}
	if lErr := s.flushPendingLateAck(turnID); lErr != nil {
		return Turn{}, lErr
	}
	t, err := s.store.GetTurn(turnID)
	if errors.Is(err, ErrNotFound) {
		return Turn{}, core.Fail("not_found", "Turn not found")
	}
	if err != nil {
		return Turn{}, err
	}
	if t.State != TurnReconcile {
		return Turn{}, core.Fail("conflict", "Only reconciliation_required turns can be manually resolved")
	}
	turn, err := s.resolveTurnWithContext(turnID, t.WorkerID, actor, reason)
	if err == nil {
		s.notifyActiveTurnsChanged()
	}
	return turn, err
}

// OperationLookup supports reconcileAutomationOperation when a crash occurred
// after a worker/turn record was persisted and before the public receipt finished.
func (s *Service) OperationLookup(opName, opID string) (any, bool, error) {
	if opID == "" {
		return nil, false, nil
	}
	switch opName {
	case "workers_create":
		ws, err := s.store.ListWorkersByOperationID(opID, 2)
		if err != nil || len(ws) != 1 {
			return nil, false, err
		}
		sum, sErr := s.workerOpSummaryWithContext(ws[0])
		if sErr != nil {
			return nil, false, sErr
		}
		return sum, true, nil
	case "workers_send":
		ts, err := s.store.ListTurnsByOperationID(opID, 2)
		if err != nil || len(ts) != 1 {
			return nil, false, err
		}
		return turnOpSummary(ts[0]), true, nil
	default:
		return nil, false, nil
	}
}

// LegacyOperationLookup reconciles a pre-migration worker/turn row keyed by
// bare operation_id ONLY when the domain record itself carries durable
// ownership proof matching actor and target.
func (s *Service) LegacyOperationLookup(opName, rawOpID, actor, target string) (any, bool, error) {
	if rawOpID == "" {
		return nil, false, nil
	}
	switch opName {
	case "workers_create":
		ws, err := s.store.ListWorkersByOperationID(rawOpID, 2)
		if err != nil || len(ws) != 1 || !legacyWorkerMatchesActor(ws[0], actor, target) {
			return nil, false, err
		}
		sum, sErr := s.workerOpSummaryWithContext(ws[0])
		if sErr != nil {
			return nil, false, sErr
		}
		return sum, true, nil
	case "workers_send":
		ts, err := s.store.ListTurnsByOperationID(rawOpID, 2)
		if err != nil || len(ts) != 1 || !legacyTurnMatchesActor(ts[0], actor, target) {
			return nil, false, err
		}
		return turnOpSummary(ts[0]), true, nil
	default:
		return nil, false, nil
	}
}

func (s *Service) recordPersistFailure(rt *runningTurn, w *Worker, t *Turn, errCode, errMsg string, retainLock bool, lockRoot, lockKey, nativeTurnID string, revoked bool, revokeReason string, persistErr error) {
	s.recordPersistFailureWithContext(rt, w, t, errCode, errMsg, retainLock, lockRoot, lockKey, nativeTurnID, revoked, revokeReason, false, false, persistErr)
}

func (s *Service) hasPendingOrRetainedForWorkerLocked(workerID string) bool {
	if s.contextDelivery.hasPendingReconcileForWorkerLocked(workerID) {
		return true
	}
	for _, lk := range s.writeLocks {
		if lk.workerID == workerID && lk.retained {
			return true
		}
	}
	return false
}

func (s *Service) flushPendingReconcile(turnID string) (Turn, bool, error) {
	now := s.now().UTC()
	s.mu.Lock()
	if _, active := s.activeTurns[turnID]; active {
		s.mu.Unlock()
		return Turn{}, false, nil
	}
	pr, ok := s.contextDelivery.getPendingReconcileLocked(turnID)
	if !ok {
		s.mu.Unlock()
		return Turn{}, false, nil
	}
	var (
		curTurn Turn
		err     error
	)
	if pr.contextAttempt {
		curTurn, _, err = s.store.CommitPendingReconcileWithSnapshot(pr, now)
	} else {
		curTurn, _, _, err = s.commitTurnAndWorkerLocked(pr.turnID, pr.workerID, residentActionNone, func(cur Turn) error {
			if IsTurnTerminal(cur.State) {
				return errTurnStateStale
			}
			if cur.State == TurnReconcile && (!pr.revoked || cur.RevocationRequested) {
				return errTurnStateStale
			}
			return nil
		}, func(cur *Turn) {
			if cur.State == TurnReconcile {
				cur.RevocationRequested = true
				cur.RevocationReason = firstNonEmpty(cur.RevocationReason, pr.revokeReason, "Authorization was revoked")
				cur.UpdatedAt = now
				return
			}
			cur.State = TurnReconcile
			cur.PendingInteraction = nil
			cur.AnswerAvailable = false
			cur.AnswerSource = AnswerSourceNone
			cur.ErrorCode = pr.errCode
			cur.ErrorMessage = pr.errMsg
			if pr.nativeTurnID != "" && cur.NativeTurnID == "" {
				cur.NativeTurnID = pr.nativeTurnID
			}
			if pr.revoked {
				cur.RevocationRequested = true
				cur.RevocationReason = pr.revokeReason
			}
			if pr.retainLock && cur.AccessMode == harnesses.AccessWorkspaceWrite {
				cur.WriteLockRetained = true
				if cur.WriteLockRoot == "" {
					cur.WriteLockRoot = pr.lockRoot
				}
				if cur.WriteLockKey == "" {
					cur.WriteLockKey = pr.lockKey
				}
				cur.WriteLockReason = pr.errCode
			} else {
				cur.WriteLockRetained = false
				cur.WriteLockRoot = ""
				cur.WriteLockKey = ""
				cur.WriteLockReason = ""
			}
			cur.UpdatedAt = now
		}, func(cur *Worker) bool {
			if cur.State == WorkerClosed || (cur.ActiveTurnID != pr.turnID && cur.ActiveTurnID != "") {
				return false
			}
			cur.State = WorkerReconcile
			cur.ActiveTurnID = pr.turnID
			cur.UpdatedAt = now
			return true
		})
	}
	if errors.Is(err, errTurnStateStale) {
		s.contextDelivery.deletePendingReconcileLocked(turnID)
		s.mu.Unlock()
		return curTurn, true, nil
	}
	if err != nil {
		s.mu.Unlock()
		return Turn{}, true, err
	}
	s.contextDelivery.deletePendingReconcileLocked(turnID)
	s.mu.Unlock()
	s.notifyWaiters(turnID)
	return curTurn, true, nil
}

func requireReconcileState(cur Turn) error {
	if cur.State != TurnReconcile {
		return errTurnStateStale
	}
	return nil
}

func (s *Service) recordTurnPersistErr(rt *runningTurn, err error) {
	if rt == nil || err == nil {
		return
	}
	s.mu.Lock()
	if rt.persistErr == nil {
		rt.persistErr = err
	}
	s.mu.Unlock()
}

func (s *Service) commitTurnAndWorker(
	turnID, workerID string,
	resAction residentCommitAction,
	checkTurn func(Turn) error,
	mutateTurn func(*Turn),
	mutateWorker func(*Worker) bool,
) (Turn, bool, *residentProc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commitTurnAndWorkerLocked(turnID, workerID, resAction, checkTurn, mutateTurn, mutateWorker)
}

func (s *Service) commitTurnAndWorkerLocked(
	turnID, workerID string,
	resAction residentCommitAction,
	checkTurn func(Turn) error,
	mutateTurn func(*Turn),
	mutateWorker func(*Worker) bool,
) (Turn, bool, *residentProc, error) {
	curTurn, err := s.store.GetTurn(turnID)
	if err != nil {
		return Turn{}, false, nil, err
	}
	if checkTurn != nil {
		if err := checkTurn(curTurn); err != nil {
			return curTurn, false, nil, err
		}
	}
	mutateTurn(&curTurn)
	var workerPtr *Worker
	workerUpdated := false
	if workerID != "" && mutateWorker != nil {
		curWorker, wErr := s.store.GetWorker(workerID)
		if wErr != nil {
			return Turn{}, false, nil, wErr
		}
		if mutateWorker(&curWorker) {
			workerPtr = &curWorker
			workerUpdated = true
		}
	}
	if err := s.store.SaveTurnAndWorker(curTurn, workerPtr); err != nil {
		return Turn{}, false, nil, err
	}
	if IsTurnTerminal(curTurn.State) && !curTurn.WriteLockRetained {
		s.releaseRetainedWriteLockLocked(turnID)
	}
	var evicted *residentProc
	if workerUpdated && resAction != residentActionNone {
		active, hasActive := s.workerTurn[workerID]
		if !hasActive || active == "" || active == turnID {
			evicted = s.residentPool.applyCommitActionLocked(workerID, resAction, curTurn.UpdatedAt)
		}
	}
	return curTurn, workerUpdated, evicted, nil
}

func (s *Service) retainWriteLock(turnID string) {
	s.mu.Lock()
	if lk, ok := s.writeLocks[turnID]; ok {
		lk.retained = true
		s.writeLocks[turnID] = lk
	}
	s.mu.Unlock()
}

func (s *Service) releaseRetainedWriteLockLocked(turnID string) {
	if lk, ok := s.writeLocks[turnID]; ok && lk.retained {
		s.removeWriteLockLocked(turnID)
	}
}

func (s *Service) updateTurnState(turnID string, mutate func(*Turn)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.store.GetTurn(turnID)
	if err != nil {
		return err
	}
	mutate(&cur)
	return s.store.SaveTurn(cur)
}

// updateWorkerState reloads the latest persisted Worker row before applying
// narrow lifecycle mutations so concurrent human changes (e.g. revoking
// session_auto_approve via Web UI) are never clobbered by a stale turn snapshot.
func (s *Service) updateWorkerState(workerID string, mutate func(*Worker)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.store.GetWorker(workerID)
	if err != nil {
		return err
	}
	mutate(&cur)
	return s.store.SaveWorker(cur)
}
