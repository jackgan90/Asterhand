package workers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type turnStartResult struct {
	nativeID string
	doneCh   <-chan TurnOutcome
	err      error
}

func (s *Service) awaitTurnStart(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, prompt string) (turnStartResult, bool) {
	// Capture immutable snapshots for callbacks executed on adapter goroutines
	// so adapter event/interaction callbacks never race with runTurn mutations.
	workerSnap, turnSnap := *w, *t
	onEvent := func(ev AdapterEvent) {
		if ev.Kind == "turn_accepted" {
			s.handleContextTurnAccepted(rt, workerSnap.ID, turnSnap.ID, handle, ev)
			return
		}
		s.handleTurnAdapterEvent(rt, &workerSnap, &turnSnap, ev)
	}

	onInteraction := func(ictx context.Context, req InteractionRequest) (InteractionDecision, error) {
		return s.handleTurnInteraction(ictx, rt, &workerSnap, &turnSnap, req)
	}

	// Final synchronous arbitration before launching StartTurn: if cancel or
	// revocation already happened, never dispatch to the adapter.
	if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
		if s.isContextDispatched(rt) {
			s.finalizePreStartContextCancel(rt, w, t, adapter, handle, revoked, reason)
			return turnStartResult{}, false
		}
		if revoked {
			s.finalizeRevoked(rt, w, t, reason, "")
		} else {
			s.finalizeTurn(rt, w, t, TurnCancelled, nil, "cancelled", "Turn cancelled before dispatch")
		}
		return turnStartResult{}, false
	}

	maxWire := 0
	if s.isContextDispatched(rt) {
		maxWire = MaxWireFrameBytes
	}
	beforeWrite := s.makeBeforeWriteFrameGuard(rt, *w)

	// Window 2: turn/start is in-flight before nativeTurnID returns.
	startTimeout := 30 * time.Second
	if w.HarnessID == harnesses.HarnessAntigravity {
		startTimeout = 90 * time.Second
	}
	startCtx, cancelStart := context.WithTimeout(rt.turnCtx, startTimeout)
	startCh := make(chan turnStartResult, 1)
	go func() {
		nid, dch, sErr := adapter.StartTurn(startCtx, handle, TurnStartSpec{
			ThreadID:            handle.NativeSessionID,
			WorkspaceRoot:       w.WorkspaceRoot,
			AccessMode:          w.AccessMode,
			ApprovalMode:        w.EffectiveApprovalMode,
			SessionAutoApprove:  w.SessionAutoApprove,
			Prompt:              prompt,
			ClientCorrelationID: t.ClientCorrelationID,
			AttemptTurnID:       t.ID,
			Model:               t.Model,
			ReasoningEffort:     t.ReasoningEffort,
			MaxWireFrameBytes:   maxWire,
			BeforeWriteFrame:    beforeWrite,
			OnInteraction:       onInteraction,
			OnConfigResolved: func(model, effort string) error {
				return s.updateTurnState(turnSnap.ID, func(cur *Turn) {
					cur.Model, cur.ReasoningEffort = model, effort
				})
			},
		}, onEvent)
		startCh <- turnStartResult{nativeID: nid, doneCh: dch, err: sErr}
	}()

	var sr turnStartResult
	select {
	case sr = <-startCh:
		cancelStart()
	case <-rt.cancelCh:
		s.handleCancelDuringStart(rt, w, t, adapter, handle, startCh, cancelStart)
		return turnStartResult{}, false
	}
	if sr.err != nil {
		s.handleTurnStartError(rt, w, t, adapter, handle, sr.err)
		return turnStartResult{}, false
	}
	if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
		s.cancelAcknowledgedStart(rt, w, t, adapter, handle, sr, revoked, reason)
		return turnStartResult{}, false
	}
	return sr, true
}

func (s *Service) handleTurnStartError(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, startErr error) {
	if s.isContextDispatched(rt) {
		s.handleContextStartError(rt, w, t, adapter, handle, startErr)
		return
	}
	s.evictResidentByHandle(handle)
	killErr := adapter.ForceKill(handle)
	if killErr != nil {
		s.recordTurnStopErr(rt, killErr)
		_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Turn start failed (%v) and process termination could not be confirmed: %v", startErr, killErr))
		return
	}
	if errors.Is(startErr, ErrPreStartFailed) {
		if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
			if revoked {
				_, _ = s.finalizeRevoked(rt, w, t, reason, "")
			} else {
				_, _ = s.finalizeTurn(rt, w, t, TurnCancelled, nil, "cancelled", "Turn cancelled before dispatch")
			}
			return
		}
		code := "adapter_start_failed"
		if errors.Is(startErr, errAgyLoginRequired) {
			code = "login_required"
		} else if strings.Contains(startErr.Error(), "native_session_unrecoverable") {
			code = "native_session_unrecoverable"
		}
		_, _ = s.finalizeTurn(rt, w, t, TurnFailed, nil, code, startErr.Error())
		return
	}
	_ = s.enterReconciliation(rt, w, t, "turn_start_unacknowledged", startErr.Error())
}

func (s *Service) cancelAcknowledgedStart(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, sr turnStartResult, revoked bool, reason string) {
	if s.isContextDispatched(rt) {
		s.handleContextCancelAfterStart(rt, w, t, adapter, handle, sr, revoked, reason)
		return
	}
	t.NativeTurnID = sr.nativeID
	if revoked {
		t.RevocationRequested = true
		t.RevocationReason = reason
	}
	_ = s.updateTurnState(t.ID, func(cur *Turn) {
		cur.NativeTurnID = sr.nativeID
		if revoked {
			cur.RevocationRequested = true
			cur.RevocationReason = reason
		}
	})
	_ = adapter.InterruptTurn(rt.forceKillCtx, handle, sr.nativeID)
	_, _, killErr := s.waitStopOrKill(rt, adapter, handle, sr.doneCh)
	if killErr != nil {
		s.recordTurnStopErr(rt, killErr)
		_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Unable to confirm worker process stopped after cancellation: %v", killErr))
		return
	}
	if revoked {
		_, _ = s.finalizeRevoked(rt, w, t, reason, sr.nativeID)
	} else {
		_, _ = s.finalizeTurn(rt, w, t, TurnCancelled, nil, "cancelled", "Cancelled by caller or node shutdown")
	}
}

func (s *Service) handleCancelDuringStart(
	rt *runningTurn,
	w *Worker,
	t *Turn,
	adapter Adapter,
	handle ThreadHandle,
	startCh <-chan turnStartResult,
	cancelStart context.CancelFunc,
) {
	revoked, reason := s.checkRevoked(rt)
	if revoked {
		t.RevocationRequested = true
		t.RevocationReason = reason
		now := s.now().UTC()
		_ = s.updateTurnState(t.ID, func(cur *Turn) {
			cur.RevocationRequested = true
			cur.RevocationReason = reason
			cur.UpdatedAt = now
		})
	}
	var killErr error
	var alreadyKilled bool
	var gotSR *turnStartResult
	isCtx := s.isContextDispatched(rt)
	grace := time.NewTimer(minDuration(s.budgets.InterruptGrace, 2*time.Second))
	select {
	case sr := <-startCh:
		grace.Stop()
		cancelStart()
		gotSR = &sr
		if sr.err == nil && sr.nativeID != "" {
			t.NativeTurnID = sr.nativeID
			if isCtx && w.HarnessID == harnesses.HarnessCodex {
				s.commitCodexContextAccepted(rt, w, t, sr.nativeID, false)
			}
			_ = s.updateTurnState(t.ID, func(cur *Turn) {
				if cur.NativeTurnID == "" {
					cur.NativeTurnID = sr.nativeID
				}
			})
			_ = adapter.InterruptTurn(rt.forceKillCtx, handle, sr.nativeID)
			var out TurnOutcome
			var ok bool
			out, ok, killErr = s.waitStopOrKill(rt, adapter, handle, sr.doneCh)
			alreadyKilled = !ok || out.LocalClose
		} else {
			killErr = adapter.ForceKill(handle)
			alreadyKilled = true
			s.evictResidentByHandle(handle)
		}
	case <-rt.forceKillCh:
		grace.Stop()
		cancelStart()
		killErr = adapter.ForceKill(handle)
		alreadyKilled = true
		s.evictResidentByHandle(handle)
		s.watchLateStartResult(t.ID, w.ID, w.HarnessID, w.SessionEpoch, isCtx, startCh)
	case <-grace.C:
		cancelStart()
		killErr = adapter.ForceKill(handle)
		alreadyKilled = true
		s.evictResidentByHandle(handle)
		s.watchLateStartResult(t.ID, w.ID, w.HarnessID, w.SessionEpoch, isCtx, startCh)
	}
	if isCtx {
		s.finishContextCancelDuringStart(rt, w, t, adapter, handle, gotSR, killErr, alreadyKilled, revoked, reason)
		return
	}
	if killErr != nil {
		s.recordTurnStopErr(rt, killErr)
		_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Unable to confirm worker process stopped during start cancellation: %v", killErr))
		return
	}
	if revoked {
		_, _ = s.finalizeRevoked(rt, w, t, reason, t.NativeTurnID)
	} else {
		_, _ = s.finalizeTurn(rt, w, t, TurnCancelled, nil, "cancelled", "Turn cancelled before native acknowledgment")
	}
}

func (s *Service) watchLateStartResult(turnID, workerID, harnessID string, attemptEpoch int, isCtx bool, startCh <-chan turnStartResult) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		late := <-startCh
		s.handleLateStartResultWithContext(turnID, workerID, harnessID, attemptEpoch, isCtx, late)
	}()
}
