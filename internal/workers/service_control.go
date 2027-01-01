package workers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type CancelOptions struct{ RejectWaitingApproval bool }

func (s *Service) Cancel(ctx context.Context, turnID, expectedWorkspaceID string, options ...CancelOptions) (result Turn, err error) {
	released := false
	defer func() {
		if err == nil && !released {
			s.notifyActiveTurnsChanged()
		}
	}()
	t, err := s.GetTurn(turnID, expectedWorkspaceID)
	if err != nil {
		return Turn{}, err
	}
	if IsTurnTerminal(t.State) {
		return t, nil
	}
	s.mu.Lock()
	if len(options) > 0 && options[0].RejectWaitingApproval {
		if err = ctx.Err(); err != nil {
			s.mu.Unlock()
			return Turn{}, err
		}
		latest, err := s.store.GetTurn(turnID)
		if err != nil {
			s.mu.Unlock()
			return Turn{}, err
		}
		if s.waitingApprovalLocked(latest) {
			s.mu.Unlock()
			return Turn{}, humanApprovalPending()
		}
	}
	rt := s.activeTurns[turnID]
	if rt != nil {
		rt.cancelled = true
	}
	s.mu.Unlock()
	if rt != nil {
		rt.signalCancel()
		select {
		case <-rt.doneCh:
			released = true // releaseTurnLocks already sent the change.
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
		s.mu.Lock()
		pErr := rt.persistErr
		s.mu.Unlock()
		if pErr != nil {
			return Turn{}, pErr
		}
	} else if flushed, hadPending, fErr := s.flushPendingReconcile(turnID); hadPending {
		if fErr != nil {
			return Turn{}, fErr
		}
		return flushed, nil
	}
	return s.GetTurn(turnID, expectedWorkspaceID)
}

// SteerTurn injects mid-turn guidance into an actively running turn when the
// underlying harness adapter implements SteerAdapter (e.g. Codex turn/steer,
// Claude Code stream-json stdin). Never silently cancels or restarts turns on
// harnesses without native steering support.
func (s *Service) SteerTurn(ctx context.Context, in SteerInput) (Turn, error) {
	turnID := strings.TrimSpace(in.TurnID)
	if turnID == "" {
		return Turn{}, core.Fail("invalid_parameters", "turn_id is required")
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return Turn{}, core.Fail("invalid_parameters", "text is required")
	}
	if len(text) > maxSteerBytes {
		return Turn{}, core.Fail("invalid_parameters", fmt.Sprintf("text exceeds %d bytes limit", maxSteerBytes))
	}

	t, err := s.GetTurn(turnID, in.WorkspaceID)
	if err != nil {
		return Turn{}, err
	}
	switch t.State {
	case TurnWaitingApproval:
		return Turn{}, core.Fail("turn_not_running", "Turn is waiting for human permission approval; wait for approval to finish before steering")
	case TurnWaitingInput:
		return Turn{}, core.Fail("turn_not_running", "Turn is waiting for input; use workers_reply instead of workers_steer")
	case TurnRunning:
	default:
		return Turn{}, core.Fail("turn_not_running", fmt.Sprintf("Turn is in %s state; wait or use workers_send to start a new turn instead", t.State))
	}

	s.mu.Lock()
	rt, ok := s.activeTurns[turnID]
	var adapter Adapter
	var handle ThreadHandle
	var nativeTurnID string
	var blocked bool
	var harnessID, accessMode string
	var policyEpoch uint64
	if ok && rt != nil && rt.handle != nil {
		blocked = rt.revoked || rt.cancelled || rt.enteredReconcile
		adapter = s.adapters[rt.harnessID]
		handle = *rt.handle
		nativeTurnID = rt.nativeTurnID
		harnessID = rt.harnessID
		accessMode = rt.accessMode
		policyEpoch = rt.targetWorkerEpoch
	}
	s.mu.Unlock()

	if !ok || rt == nil || adapter == nil || nativeTurnID == "" || blocked {
		return Turn{}, core.Fail("turn_not_running", "Turn is not actively executing yet; wait briefly and retry")
	}
	if s.harnesses != nil {
		if err := s.harnesses.WithWorkerPolicySnapshot(harnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			if !snap.Enabled || (accessMode == harnesses.AccessWorkspaceWrite && !snap.AllowWorkspaceWrite) || (policyEpoch > 0 && snap.Epoch != policyEpoch) {
				return core.Fail("forbidden", "Target harness authorization was revoked")
			}
			return nil
		}); err != nil {
			return Turn{}, err
		}
	}
	if in.CheckCaller != nil {
		if err := in.CheckCaller(); err != nil {
			return Turn{}, err
		}
	}
	steerer, ok := adapter.(SteerAdapter)
	if !ok || !s.descriptorFor(t.HarnessID).SupportsSteering {
		return Turn{}, core.Fail("unsupported_steer", fmt.Sprintf("Harness %s does not support mid-turn steering; wait for this turn to finish (or cancel it) and call workers_send", t.HarnessID))
	}

	steerCtx, cancel := context.WithTimeout(withSteerCallerCheck(ctx, in.CheckCaller), 10*time.Second)
	defer cancel()
	if err := steerer.SteerTurn(steerCtx, handle, nativeTurnID, text); err != nil {
		var autoErr *core.Error
		if errors.As(err, &autoErr) {
			return Turn{}, autoErr
		}
		return Turn{}, core.Fail("steer_failed", fmt.Sprintf("Failed to steer running turn: %v", err))
	}
	return s.recordSteerDelivery(t, turnID, text), nil
}

// SupportsSteering reports whether the registered adapter and descriptor for
// harnessID support mid-turn steering, matching the runtime check in Steer.
func (s *Service) SupportsSteering(harnessID string) bool {
	desc := s.descriptorFor(harnessID)
	if !desc.SupportsSteering {
		return false
	}
	if adapter := s.adapters[harnessID]; adapter != nil {
		_, ok := adapter.(SteerAdapter)
		return ok
	}
	return true
}

func (s *Service) recordSteerDelivery(t Turn, turnID, text string) Turn {
	now := s.now().UTC()
	s.mu.Lock()
	if cur, exists := s.activeTurns[turnID]; exists {
		cur.lastEventAt = now
	}
	s.mu.Unlock()

	_, _ = s.store.AppendLog(turnID, LogEntry{
		Timestamp: now,
		Kind:      "steer",
		Summary:   truncateSummary("Steer: "+text, 500),
	})
	steerProgress := "Steer delivered: " + truncateSummary(text, 120)
	s.mu.Lock()
	if latest, gErr := s.store.GetTurn(turnID); gErr == nil && latest.State == TurnRunning {
		latest.Progress = steerProgress
		latest.UpdatedAt = now
		if s.store.SaveTurn(latest) == nil {
			if cur, exists := s.activeTurns[turnID]; exists {
				cur.lastProgress = steerProgress
			}
			t = latest
		}
	}
	s.mu.Unlock()
	s.populateTurnActivity(&t)
	s.notifyWaiters(turnID)
	return t
}
