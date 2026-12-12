package workers

import (
	"errors"
	"strings"
	"time"
)

func (s *Service) runTurn(rt *runningTurn, w Worker, t Turn, exe, prompt string) {
	defer s.wg.Done()
	defer close(rt.doneCh)
	defer func() {
		if rt.forceKillCancel != nil {
			rt.forceKillCancel()
		}
	}()
	defer rt.signalCancel()
	defer s.releaseTurnLocks(rt)

	adapter := s.adapters[w.HarnessID]
	if adapter == nil {
		s.finalizeTurn(rt, &w, &t, TurnFailed, nil, "unsupported_worker", "No adapter available")
		return
	}

	if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
		if revoked {
			s.finalizeRevoked(rt, &w, &t, reason, "")
		} else {
			s.finalizeTurn(rt, &w, &t, TurnCancelled, nil, "cancelled", "Turn cancelled before start")
		}
		return
	}

	t.BaselineVCS = CaptureVCSSnapshot(rt.turnCtx, w.WorkspaceRoot)
	s.updateTurnState(t.ID, func(cur *Turn) {
		cur.BaselineVCS = t.BaselineVCS
	})

	// Window 1 check: authorization revoked or turn cancelled before OpenThread.
	if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
		if revoked {
			s.finalizeRevoked(rt, &w, &t, reason, "")
		} else {
			s.finalizeTurn(rt, &w, &t, TurnCancelled, nil, "cancelled", "Turn cancelled before start")
		}
		return
	}

	handle, err := s.acquireHandle(rt.turnCtx, adapter, w, exe, t.ID, false, rt.targetWorkerEpoch)
	if err != nil {
		if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
			if revoked {
				s.finalizeRevoked(rt, &w, &t, reason, "")
			} else {
				s.finalizeTurn(rt, &w, &t, TurnCancelled, nil, "cancelled", "Turn cancelled during startup")
			}
			return
		}
		code := "adapter_start_failed"
		if errors.Is(err, errAgyLoginRequired) {
			code = "login_required"
		} else if strings.Contains(err.Error(), "native_session_unrecoverable") {
			code = "native_session_unrecoverable"
		}
		s.finalizeTurn(rt, &w, &t, TurnFailed, nil, code, err.Error())
		return
	}
	s.mu.Lock()
	rt.handle = &handle
	s.mu.Unlock()

	sendPrompt, isContextAttempt, handled := s.prepareContextDeliveryForTurn(rt, &w, &t, adapter, handle, prompt)
	if handled {
		return
	}

	// Re-check Window 1 immediately before issuing native turn/start.
	if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
		if isContextAttempt {
			s.finalizePreStartContextCancel(rt, &w, &t, adapter, handle, revoked, reason)
			return
		}
		if revoked {
			s.finalizeRevoked(rt, &w, &t, reason, "")
		} else {
			s.finalizeTurn(rt, &w, &t, TurnCancelled, nil, "cancelled", "Turn cancelled before dispatch")
		}
		return
	}

	sr, ok := s.awaitTurnStart(rt, &w, &t, adapter, handle, sendPrompt)
	if !ok {
		return
	}
	s.awaitTurnExecution(rt, &w, &t, adapter, handle, sr)
}

func (s *Service) waitStopOrKill(rt *runningTurn, adapter Adapter, handle ThreadHandle, doneCh <-chan TurnOutcome) (TurnOutcome, bool, error) {
	var forceCh <-chan struct{}
	if rt != nil {
		forceCh = rt.forceKillCh
	}
	if doneCh != nil {
		timer := time.NewTimer(s.budgets.InterruptGrace)
		defer timer.Stop()
		select {
		case out := <-doneCh:
			var fkErr error
			if rt != nil {
				s.mu.Lock()
				fkErr = rt.forceKillErr
				s.mu.Unlock()
			}
			if fkErr != nil {
				s.evictResidentByHandle(handle)
				return out, false, fkErr
			}
			if out.StopErr != nil {
				s.evictResidentByHandle(handle)
				return out, false, out.StopErr
			}
			if out.LocalClose {
				killErr := adapter.ForceKill(handle)
				s.evictResidentByHandle(handle)
				if killErr != nil {
					return out, false, killErr
				}
			}
			return out, true, nil
		case <-forceCh:
		case <-timer.C:
		}
	}
	killErr := adapter.ForceKill(handle)
	s.evictResidentByHandle(handle)
	if killErr == nil && rt != nil {
		s.mu.Lock()
		killErr = rt.forceKillErr
		s.mu.Unlock()
	}
	return TurnOutcome{}, false, killErr
}

func (s *Service) recordTurnStopErr(rt *runningTurn, err error) {
	if rt == nil || err == nil {
		return
	}
	s.mu.Lock()
	if rt.stopErr == nil {
		rt.stopErr = err
	}
	s.mu.Unlock()
}

func (s *Service) checkRevoked(rt *runningTurn) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return rt.revoked, rt.revokeReason
}

func (s *Service) checkCancelOrRevoked(rt *runningTurn) (cancelled bool, revoked bool, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rt.revoked {
		return true, true, rt.revokeReason
	}
	if rt.cancelled || (rt.turnCtx != nil && rt.turnCtx.Err() != nil) {
		return true, false, ""
	}
	return false, false, ""
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
