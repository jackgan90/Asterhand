package workers

import (
	"fmt"
	"time"
)

func (s *Service) awaitTurnExecution(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, sr turnStartResult) {
	now := s.now().UTC()
	s.mu.Lock()
	rt.nativeTurnID = sr.nativeID
	rt.execStarted = now
	rt.lastEventAt = now
	s.mu.Unlock()
	t.NativeTurnID = sr.nativeID
	if !s.commitCodexContextAccepted(rt, w, t, sr.nativeID, true) {
		s.updateTurnState(t.ID, func(cur *Turn) {
			cur.NativeTurnID = sr.nativeID
			if cur.State != TurnWaitingApproval && cur.State != TurnWaitingInput && !IsTurnTerminal(cur.State) && cur.State != TurnReconcile {
				cur.State = TurnRunning
			}
			cur.UpdatedAt = now
		})
	}
	s.notifyWaiters(t.ID)
	s.notifyActiveTurnsChanged()

	wallDur := rt.wallClock
	if wallDur <= 0 {
		wallDur = s.budgets.WallClockTimeout
	}
	tickInterval := minDuration(minDuration(s.budgets.StallTimeout/4+20*time.Millisecond, wallDur/4+20*time.Millisecond), 1*time.Second)
	if tickInterval < 20*time.Millisecond {
		tickInterval = 20 * time.Millisecond
	}
	stallTick := time.NewTicker(tickInterval)
	defer stallTick.Stop()

	for {
		select {
		case outcome := <-sr.doneCh:
			s.handleTurnOutcome(rt, w, t, adapter, handle, outcome)
			return
		case <-rt.cancelCh:
			s.cancelExecutingTurn(rt, w, t, adapter, handle, sr)
			return
		case <-stallTick.C:
			if code := s.turnTimeout(rt, wallDur); code != "" {
				s.interruptTimedOutTurn(rt, w, t, adapter, handle, sr, code)
				return
			}
		}
	}
}

func (s *Service) handleTurnOutcome(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, outcome TurnOutcome) {
	stopErr := outcome.StopErr
	if stopErr == nil {
		s.mu.Lock()
		stopErr = rt.forceKillErr
		s.mu.Unlock()
	}
	if outcome.LocalClose && stopErr == nil {
		stopErr = adapter.ForceKill(handle)
	}
	if outcome.LocalClose || stopErr != nil {
		s.evictResidentByHandle(handle)
	}
	if s.isContextDispatched(rt) && !s.isContextAccepted(rt) {
		revoked, reason := s.checkRevoked(rt)
		code := firstNonEmpty(outcome.ErrorCode, "context_delivery_unconfirmed")
		msg := firstNonEmpty(outcome.ErrorMessage, "Turn ended before native context acceptance was confirmed")
		if revoked {
			code, msg = "authorization_revoked", reason
		}
		s.handleUnacceptedExecutionExit(rt, w, t, adapter, handle, stopErr, outcome.LocalClose, code, msg, revoked, reason)
		return
	}
	if stopErr != nil {
		s.recordTurnStopErr(rt, stopErr)
		_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Unable to confirm worker process stopped: %v", stopErr))
		return
	}
	if revoked, reason := s.checkRevoked(rt); revoked {
		_, _ = s.finalizeRevoked(rt, w, t, reason, outcome.NativeTurnID)
		return
	}
	_, _ = s.finalizeTurn(rt, w, t, outcome.State, outcome.Items, outcome.ErrorCode, outcome.ErrorMessage)
}

func (s *Service) cancelExecutingTurn(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, sr turnStartResult) {
	revoked, reason := s.checkRevoked(rt)
	if revoked {
		t.RevocationRequested = true
		t.RevocationReason = reason
		_ = s.updateTurnState(t.ID, func(cur *Turn) {
			cur.RevocationRequested = true
			cur.RevocationReason = reason
		})
	}
	_ = adapter.InterruptTurn(rt.forceKillCtx, handle, sr.nativeID)
	outcome, ok, killErr := s.waitStopOrKill(rt, adapter, handle, sr.doneCh)
	if s.isContextDispatched(rt) && !s.isContextAccepted(rt) {
		code, msg := "cancelled", "Cancelled before native context acceptance was confirmed"
		if revoked {
			code, msg = "authorization_revoked", reason
		}
		s.handleUnacceptedExecutionExit(rt, w, t, adapter, handle, killErr, !ok || outcome.LocalClose, code, msg, revoked, reason)
		return
	}
	if killErr != nil {
		s.recordTurnStopErr(rt, killErr)
		_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Unable to confirm worker process stopped after cancellation: %v", killErr))
		return
	}
	if revoked {
		_, _ = s.finalizeRevoked(rt, w, t, reason, sr.nativeID)
	} else if ok && outcome.State != TurnCompleted {
		_, _ = s.finalizeTurn(rt, w, t, TurnCancelled, outcome.Items, "cancelled", "Cancelled by caller or node shutdown")
	} else {
		_, _ = s.finalizeTurn(rt, w, t, TurnCancelled, nil, "cancelled", "Cancelled by caller or node shutdown")
	}
}

func (s *Service) turnTimeout(rt *runningTurn, wallDur time.Duration) string {
	curNow := s.now().UTC()
	s.mu.Lock()
	paused := !rt.waitingSince.IsZero()
	activeElapsed := curNow.Sub(rt.execStarted) - rt.pausedTotal
	idleFor := curNow.Sub(rt.lastEventAt)
	s.mu.Unlock()
	if paused {
		return ""
	}
	if activeElapsed >= wallDur {
		return "wall_clock_timeout"
	}
	if idleFor >= s.budgets.StallTimeout {
		return "stall_timeout"
	}
	return ""
}

func (s *Service) interruptTimedOutTurn(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, sr turnStartResult, code string) {
	msg := "Worker stopped emitting events before completion"
	beforeAccepted := "Worker stopped emitting events before context acceptance was confirmed"
	stopFailure := "Stall timeout reached and worker termination could not be confirmed: %v"
	if code == "wall_clock_timeout" {
		msg = "Turn exceeded wall-clock execution budget"
		beforeAccepted = "Turn exceeded wall-clock budget before context acceptance was confirmed"
		stopFailure = "Wall-clock timeout reached and worker termination could not be confirmed: %v"
	}
	_ = adapter.InterruptTurn(rt.forceKillCtx, handle, sr.nativeID)
	outcome, ok, killErr := s.waitStopOrKill(rt, adapter, handle, sr.doneCh)
	if s.isContextDispatched(rt) && !s.isContextAccepted(rt) {
		s.handleUnacceptedExecutionExit(rt, w, t, adapter, handle, killErr, !ok || outcome.LocalClose, code, beforeAccepted, false, "")
		return
	}
	if killErr != nil {
		s.recordTurnStopErr(rt, killErr)
		_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf(stopFailure, killErr))
		return
	}
	_, _ = s.finalizeTurn(rt, w, t, TurnInterrupted, outcome.Items, code, msg)
}
