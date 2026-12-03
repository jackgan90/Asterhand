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

func (s *Service) handleTurnAdapterEvent(rt *runningTurn, w *Worker, t *Turn, ev AdapterEvent) {
	now := s.now().UTC()
	sz := ev.Bytes
	if sz <= 0 {
		sz = len(ev.Summary)
	}
	s.mu.Lock()
	rt.lastEventAt = now
	rt.streamEvents++
	if sz > 0 {
		rt.streamBytes += int64(sz)
	}
	if ev.Kind == "delta" || (ev.Kind == "progress" && (ev.Summary == "" || !rt.waitingSince.IsZero() || rt.lastProgress == ev.Summary)) {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if ev.Kind != "delta" && ev.Kind != "progress" {
		_, _ = s.store.AppendLog(t.ID, LogEntry{
			Timestamp: now,
			Kind:      ev.Kind,
			ItemID:    ev.ItemID,
			Phase:     ev.Phase,
			Summary:   ev.Summary,
		})
	}
	switch ev.Kind {
	case "approval_mode":
		// Only reflect runtime fallback when worker was created with approval_mode="auto";
		// never let runtime init overwrite explicit strict_deny or read_only deny_escalation.
		if mode := strings.TrimSpace(ev.Summary); mode != "" && w.ApprovalMode == ApprovalModeAuto {
			s.updateWorkerState(w.ID, func(cur *Worker) {
				if cur.ApprovalMode == ApprovalModeAuto && cur.EffectiveApprovalMode != mode {
					cur.EffectiveApprovalMode = mode
					cur.UpdatedAt = now
				}
			})
		}
	case "commentary":
		fullText := ""
		if ev.Item != nil {
			fullText = strings.TrimSpace(ev.Item.Text)
		}
		if fullText == "" {
			fullText = strings.TrimSpace(ev.Summary)
		}
		seq := s.recordCommentary(rt, fullText, now)
		prog := firstNonEmptyStr(ev.Summary, truncateSummary(fullText, 160))
		if seq > 0 || prog != "" {
			s.persistTurnCommentary(rt, t.ID, seq, prog, now)
			s.notifyWaiters(t.ID)
		}
	case "progress", "command", "edit", "mcp", "search", "plan", "tool", "system", "approval_auto":
		if s.persistTurnProgress(rt, t.ID, ev.Summary, now) {
			s.notifyWaiters(t.ID)
		}
	}
}

func (s *Service) persistTurnCommentary(rt *runningTurn, turnID string, seq int64, prog string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.store.GetTurn(turnID)
	if err != nil || IsTurnTerminal(cur.State) || cur.State == TurnReconcile {
		return
	}
	if seq > cur.LatestCommentarySeq {
		cur.LatestCommentarySeq = seq
	}
	if prog != "" && cur.State != TurnWaitingApproval && cur.State != TurnWaitingInput {
		cur.Progress = prog
	}
	cur.UpdatedAt = now
	if s.store.SaveTurn(cur) == nil && rt != nil {
		rt.lastProgress = cur.Progress
	}
}

func (s *Service) persistTurnProgress(rt *runningTurn, turnID, summary string, now time.Time) bool {
	if summary == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rt != nil && (!rt.waitingSince.IsZero() || rt.lastProgress == summary) {
		return false
	}
	cur, err := s.store.GetTurn(turnID)
	if err != nil {
		return false
	}
	if cur.State == TurnWaitingApproval || cur.State == TurnWaitingInput || IsTurnTerminal(cur.State) || cur.State == TurnReconcile {
		if rt != nil {
			rt.lastProgress = cur.Progress
		}
		return false
	}
	if cur.Progress == summary {
		if rt != nil {
			rt.lastProgress = cur.Progress
		}
		return false
	}
	cur.Progress = summary
	cur.UpdatedAt = now
	if s.store.SaveTurn(cur) != nil {
		return false
	}
	if rt != nil {
		rt.lastProgress = summary
	}
	return true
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
		if s.isContextDispatched(rt) {
			s.handleContextStartError(rt, w, t, adapter, handle, sr.err)
			return turnStartResult{}, false
		}
		s.evictResidentByHandle(handle)
		killErr := adapter.ForceKill(handle)
		if killErr != nil {
			s.recordTurnStopErr(rt, killErr)
			_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Turn start failed (%v) and process termination could not be confirmed: %v", sr.err, killErr))
			return turnStartResult{}, false
		}
		if errors.Is(sr.err, ErrPreStartFailed) {
			if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
				if revoked {
					_, _ = s.finalizeRevoked(rt, w, t, reason, "")
				} else {
					_, _ = s.finalizeTurn(rt, w, t, TurnCancelled, nil, "cancelled", "Turn cancelled before dispatch")
				}
				return turnStartResult{}, false
			}
			code := "adapter_start_failed"
			if errors.Is(sr.err, errAgyLoginRequired) {
				code = "login_required"
			} else if strings.Contains(sr.err.Error(), "native_session_unrecoverable") {
				code = "native_session_unrecoverable"
			}
			_, _ = s.finalizeTurn(rt, w, t, TurnFailed, nil, code, sr.err.Error())
			return turnStartResult{}, false
		}
		_ = s.enterReconciliation(rt, w, t, "turn_start_unacknowledged", sr.err.Error())
		return turnStartResult{}, false
	}
	if cancelled, revoked, reason := s.checkCancelOrRevoked(rt); cancelled {
		if s.isContextDispatched(rt) {
			s.handleContextCancelAfterStart(rt, w, t, adapter, handle, sr, revoked, reason)
			return turnStartResult{}, false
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
			return turnStartResult{}, false
		}
		if revoked {
			_, _ = s.finalizeRevoked(rt, w, t, reason, sr.nativeID)
		} else {
			_, _ = s.finalizeTurn(rt, w, t, TurnCancelled, nil, "cancelled", "Cancelled by caller or node shutdown")
		}
		return turnStartResult{}, false
	}
	return sr, true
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
				code := firstNonEmptyStr(outcome.ErrorCode, "context_delivery_unconfirmed")
				msg := firstNonEmptyStr(outcome.ErrorMessage, "Turn ended before native context acceptance was confirmed")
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
			return

		case <-rt.cancelCh:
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
			return

		case <-stallTick.C:
			curNow := s.now().UTC()
			s.mu.Lock()
			paused := !rt.waitingSince.IsZero()
			activeElapsed := curNow.Sub(rt.execStarted) - rt.pausedTotal
			idleFor := curNow.Sub(rt.lastEventAt)
			s.mu.Unlock()
			if paused {
				continue
			}
			if activeElapsed >= wallDur {
				_ = adapter.InterruptTurn(rt.forceKillCtx, handle, sr.nativeID)
				outcome, ok, killErr := s.waitStopOrKill(rt, adapter, handle, sr.doneCh)
				if s.isContextDispatched(rt) && !s.isContextAccepted(rt) {
					s.handleUnacceptedExecutionExit(rt, w, t, adapter, handle, killErr, !ok || outcome.LocalClose, "wall_clock_timeout", "Turn exceeded wall-clock budget before context acceptance was confirmed", false, "")
					return
				}
				if killErr != nil {
					s.recordTurnStopErr(rt, killErr)
					_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Wall-clock timeout reached and worker termination could not be confirmed: %v", killErr))
					return
				}
				_, _ = s.finalizeTurn(rt, w, t, TurnInterrupted, outcome.Items, "wall_clock_timeout", "Turn exceeded wall-clock execution budget")
				return
			}
			if idleFor >= s.budgets.StallTimeout {
				_ = adapter.InterruptTurn(rt.forceKillCtx, handle, sr.nativeID)
				outcome, ok, killErr := s.waitStopOrKill(rt, adapter, handle, sr.doneCh)
				if s.isContextDispatched(rt) && !s.isContextAccepted(rt) {
					s.handleUnacceptedExecutionExit(rt, w, t, adapter, handle, killErr, !ok || outcome.LocalClose, "stall_timeout", "Worker stopped emitting events before context acceptance was confirmed", false, "")
					return
				}
				if killErr != nil {
					s.recordTurnStopErr(rt, killErr)
					_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Stall timeout reached and worker termination could not be confirmed: %v", killErr))
					return
				}
				_, _ = s.finalizeTurn(rt, w, t, TurnInterrupted, outcome.Items, "stall_timeout", "Worker stopped emitting events before completion")
				return
			}
		}
	}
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

func (s *Service) finalizeRevoked(rt *runningTurn, w *Worker, t *Turn, reason, nativeTurnID string) (bool, error) {
	now := s.now().UTC()
	afterVCS := CaptureVCSSnapshot(context.Background(), w.WorkspaceRoot)
	var latestSeq int64
	if rt != nil {
		s.mu.Lock()
		latestSeq = rt.commentarySeq
		s.mu.Unlock()
	}
	s.archiveTurnCommentaries(rt, "")
	checkTurn := requireNonTerminalTurn
	if rt == nil {
		checkTurn = requireReconcileState
	}
	if err := s.ensureContextAcceptedPersisted(rt, w, t); err != nil {
		s.recordPersistFailure(rt, w, t, "state_persist_failed", fmt.Sprintf("Failed to flush confirmed context acceptance: %v", err), true, "", "", nativeTurnID, true, reason, err)
		return false, err
	}
	curTurn, workerUpdated, evicted, err := s.commitTurnAndWorker(t.ID, w.ID, residentActionEvict, checkTurn, func(cur *Turn) {
		cur.RevocationRequested = true
		cur.RevocationReason = reason
		if nativeTurnID != "" && cur.NativeTurnID == "" {
			cur.NativeTurnID = nativeTurnID
		} else if t.NativeTurnID != "" && cur.NativeTurnID == "" {
			cur.NativeTurnID = t.NativeTurnID
		}
		if latestSeq > cur.LatestCommentarySeq {
			cur.LatestCommentarySeq = latestSeq
		}
		cur.State = TurnCancelledRevoked
		cur.AnswerAvailable = false
		cur.AnswerSource = AnswerSourceNone
		cur.ErrorCode = "authorization_revoked"
		cur.ErrorMessage = reason
		cur.PendingInteraction = nil
		cur.WriteLockRetained = false
		cur.WriteLockRoot = ""
		cur.WriteLockKey = ""
		cur.WriteLockReason = ""
		cur.AfterVCS = afterVCS
		cur.UpdatedAt = now
		cur.FinishedAt = &now
	}, func(cur *Worker) bool {
		if cur.ActiveTurnID != t.ID {
			return false
		}
		cur.State = WorkerIdle
		cur.ActiveTurnID = ""
		cur.UpdatedAt = now
		return true
	})
	if err != nil {
		if errors.Is(err, errTurnStateStale) {
			*t = curTurn
			return false, nil
		}
		s.recordPersistFailure(rt, w, t, "state_persist_failed", fmt.Sprintf("Failed to persist revoked state: %v", err), true, "", "", nativeTurnID, true, reason, err)
		return false, err
	}
	*t = curTurn
	if workerUpdated {
		w.State = WorkerIdle
		w.ActiveTurnID = ""
		w.UpdatedAt = now
	}
	s.closeDetachedResident(evicted)
	s.notifyWaiters(t.ID)
	return true, nil
}

func (s *Service) finalizeTurn(rt *runningTurn, w *Worker, t *Turn, state string, items []NativeItem, errCode, errMsg string) (bool, error) {
	now := s.now().UTC()
	if state == "" {
		state = TurnFailed
	}
	if rt == nil {
		cur, err := s.store.GetTurn(t.ID)
		if err != nil {
			return false, err
		}
		if cur.State != TurnReconcile {
			*t = cur
			return false, nil
		}
	}
	answer, source, avail, partial := SelectFinalAnswer(state, items)
	var (
		resultBytes     int
		resultTruncated bool
	)
	bodyToSave := ""
	if avail && answer != "" {
		bodyToSave = answer
	} else if !avail && partial != "" {
		bodyToSave = partial
	}
	if bodyToSave != "" {
		n, trunc, err := s.store.SaveResultText(t.ID, bodyToSave, now)
		if err != nil {
			s.recordPersistFailure(rt, w, t, "state_persist_failed", fmt.Sprintf("Failed to persist turn result: %v", err), true, "", "", t.NativeTurnID, false, "", err)
			return false, err
		}
		resultBytes = n
		resultTruncated = trunc
	}
	afterVCS := CaptureVCSSnapshot(context.Background(), w.WorkspaceRoot)
	var latestSeq int64
	if rt != nil {
		s.mu.Lock()
		latestSeq = rt.commentarySeq
		s.mu.Unlock()
	}
	archivedAnswer := ""
	if state == TurnCompleted && avail {
		archivedAnswer = answer
	}
	s.archiveTurnCommentaries(rt, archivedAnswer)

	if err := s.ensureContextAcceptedPersisted(rt, w, t); err != nil {
		s.recordPersistFailure(rt, w, t, "state_persist_failed", fmt.Sprintf("Failed to flush confirmed context acceptance: %v", err), true, "", "", t.NativeTurnID, false, "", err)
		return false, err
	}
	curTurn, workerUpdated, evicted, _, _, err := s.commitFinalizedTurn(
		rt, w, t, state, answer, source, avail, partial, bodyToSave, errCode, errMsg,
		resultBytes, resultTruncated, latestSeq, afterVCS, now,
	)
	if err != nil {
		if errors.Is(err, errTurnStateStale) {
			*t = curTurn
			return false, nil
		}
		return false, err
	}
	*t = curTurn
	if workerUpdated {
		w.State = WorkerIdle
		w.ActiveTurnID = ""
		w.UpdatedAt = now
	}
	s.closeDetachedResident(evicted)
	s.notifyWaiters(t.ID)
	return true, nil
}

func (s *Service) enterReconciliation(rt *runningTurn, w *Worker, t *Turn, errCode, errMsg string) error {
	return s.enterReconciliationInternal(rt, w, t, errCode, errMsg, false)
}

func (s *Service) enterReconciliationRetained(rt *runningTurn, w *Worker, t *Turn, errCode, errMsg string) error {
	return s.enterReconciliationInternal(rt, w, t, errCode, errMsg, true)
}

func (s *Service) enterReconciliationInternal(rt *runningTurn, w *Worker, t *Turn, errCode, errMsg string, retainLock bool) error {
	now := s.now().UTC()
	lockRoot := ""
	lockKey := ""
	if retainLock && w.AccessMode == harnesses.AccessWorkspaceWrite {
		lockRoot = w.WorkspaceRoot
		lockKey = w.WorktreeKey
		if rt != nil {
			if rt.workspaceRoot != "" {
				lockRoot = rt.workspaceRoot
			}
			if rt.worktreeKey != "" {
				lockKey = rt.worktreeKey
			}
			s.retainWriteLock(rt.turnID)
		}
	}
	if err := s.ensureContextAcceptedPersisted(rt, w, t); err != nil {
		s.recordPersistFailure(rt, w, t, errCode, errMsg, retainLock, lockRoot, lockKey, t.NativeTurnID, t.RevocationRequested, t.RevocationReason, err)
		return err
	}
	curTurn, workerUpdated, err := s.commitReconciliationWithEffectiveRevocation(rt, w, t, errCode, errMsg, retainLock, lockRoot, lockKey, now)
	if err != nil {
		return err
	}
	*t = curTurn
	if workerUpdated {
		w.State = WorkerReconcile
		w.ActiveTurnID = t.ID
		w.UpdatedAt = now
	}
	s.notifyWaiters(t.ID)
	return nil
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

func (s *Service) releaseTurnLocks(rt *runningTurn) {
	s.mu.Lock()
	syncAndClear := func() {
		if rt.enteredReconcile && rt.revoked {
			reason := firstNonEmptyStr(rt.revokeReason, "Authorization was revoked")
			if pr, ok := s.pendingReconcile[rt.turnID]; ok {
				if !pr.revoked {
					pr.revoked = true
					pr.revokeReason = firstNonEmptyStr(pr.revokeReason, reason)
					s.pendingReconcile[rt.turnID] = pr
				}
			} else if err := s.store.MarkReconcileTurnRevoked(rt.turnID, reason, s.now().UTC()); err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, errTurnStateStale) {
				s.pendingReconcile[rt.turnID] = pendingReconcileInfo{
					turnID:       rt.turnID,
					workerID:     rt.workerID,
					revoked:      true,
					revokeReason: reason,
				}
			}
		}
		delete(s.activeTurns, rt.turnID)
		if s.workerTurn[rt.workerID] == rt.turnID {
			delete(s.workerTurn, rt.workerID)
		}
		if lk, ok := s.writeLocks[rt.turnID]; ok && !lk.retained {
			delete(s.writeLocks, rt.turnID)
		}
	}
	if rt.enteredReconcile && !rt.revoked && s.harnesses != nil {
		_ = s.harnesses.WithCollabPolicyAdmit(rt.callerID, rt.harnessID, func(snap harnesses.CollabPolicySnapshot) error {
			if rev, rsn := checkCompletionPolicyRevoked(snap, rt, rt.accessMode); rev {
				rt.revoked = true
				rt.cancelled = true
				rt.revokeReason = rsn
			}
			syncAndClear()
			return nil
		})
	} else {
		syncAndClear()
	}
	s.mu.Unlock()
}

func composePrompt(prompt string, artifacts []string, gitRef, diffBase, outputContract string) string {
	if len(artifacts) == 0 && gitRef == "" && diffBase == "" && outputContract == "" {
		return prompt
	}
	var b strings.Builder
	b.WriteString(prompt)
	b.WriteString("\n\n---\nStructured Handoff Context:")
	if len(artifacts) > 0 {
		b.WriteString("\nReferenced workspace files:")
		for _, p := range artifacts {
			b.WriteString("\n- ")
			b.WriteString(p)
		}
	}
	if gitRef != "" {
		b.WriteString("\nTarget git ref: ")
		b.WriteString(gitRef)
	}
	if diffBase != "" {
		b.WriteString("\nDiff base: ")
		b.WriteString(diffBase)
	}
	if outputContract != "" {
		b.WriteString("\nExpected output contract: ")
		b.WriteString(outputContract)
	}
	return b.String()
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
