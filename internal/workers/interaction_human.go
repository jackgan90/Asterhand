package workers

import (
	"sort"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (s *Service) SetInteractionsObserver(fn func([]InteractionView)) {
	s.mu.Lock()
	s.interactions.setObserverLocked(fn)
	s.mu.Unlock()
}

// SetInteractionDetailsObserver registers a human-popup observer that receives
// internal approval inspection fields without changing the public InteractionView schema.
func (s *Service) SetInteractionDetailsObserver(fn func([]InteractionDetails)) {
	s.mu.Lock()
	s.interactions.setDetailsObserverLocked(fn)
	s.mu.Unlock()
}

func (s *Service) notifyInteractionsChanged() {
	// A concurrent timer must not publish an older queue after the user
	// already resolved the request. The observer runs outside Service.mu.
	s.interactions.publishMu.Lock()
	defer s.interactions.publishMu.Unlock()
	s.mu.Lock()
	fn := s.interactions.observerLocked()
	dfn := s.interactions.detailsObserverLocked()
	if fn == nil && dfn == nil {
		s.mu.Unlock()
		return
	}
	details := s.popupInteractionDetailsLocked()
	s.mu.Unlock()
	sortInteractionDetails(details)
	if dfn != nil {
		dfn(details)
	}
	if fn != nil {
		views := make([]InteractionView, len(details))
		for i, d := range details {
			views[i] = d.InteractionView
		}
		fn(views)
	}
}

// ListHumanInteractions returns all currently pending interactions visible to
// human UIs (desktop bottom-right action center and Web panel), ordered with
// approvals ahead of questions, oldest first within each category.
func (s *Service) ListHumanInteractions() []InteractionView {
	s.mu.Lock()
	out := s.interactions.listHumanLocked()
	s.mu.Unlock()
	sortInteractions(out)
	return out
}

// ListAllPendingInteractions returns all pending interactions (including input
// questions currently in caller-A grace window).
func (s *Service) ListAllPendingInteractions() []InteractionView {
	s.mu.Lock()
	out := s.interactions.listAllLocked()
	s.mu.Unlock()
	sortInteractions(out)
	return out
}

// ListHumanInteractionDetails returns pending human-visible interactions with
// internal inspection fields (workdir, split read/write paths, network flag)
// for Web UI rendering without modifying the public CLI/MCP schema.
func (s *Service) ListHumanInteractionDetails() []InteractionDetails {
	s.mu.Lock()
	out := s.interactions.listHumanDetailsLocked()
	s.mu.Unlock()
	sortInteractionDetails(out)
	return out
}

// ListAllPendingInteractionDetails returns all pending interactions with
// internal inspection fields for Web UI rendering.
func (s *Service) ListAllPendingInteractionDetails() []InteractionDetails {
	s.mu.Lock()
	out := s.interactions.listAllDetailsLocked()
	s.mu.Unlock()
	sortInteractionDetails(out)
	return out
}

func sortInteractionDetails(items []InteractionDetails) {
	sort.Slice(items, func(i, j int) bool {
		return compareInteractionView(items[i].InteractionView, items[j].InteractionView)
	})
}

func compareInteractionView(a, b InteractionView) bool {
	pa := interactionPriority(a.Kind)
	pb := interactionPriority(b.Kind)
	if pa != pb {
		return pa < pb
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.RequestID < b.RequestID
}

func sortInteractions(items []InteractionView) {
	sort.Slice(items, func(i, j int) bool {
		return compareInteractionView(items[i], items[j])
	})
}

func interactionPriority(kind string) int {
	if kind == InteractionApproval {
		return 0
	}
	return 1
}

func validateHumanDecision(snap InteractionView, dec *InteractionDecision) error {
	dec.Actor = "human"
	if snap.Kind == InteractionApproval {
		switch dec.Decision {
		case DecisionAllowOnce, DecisionDeny, DecisionCancelTurn:
			return nil
		case DecisionAllowSession:
			if !snap.AllowSessionOK || snap.HardRedline {
				return core.Fail("forbidden", "Session auto-approve is not permitted for hard-redline requests")
			}
			return nil
		default:
			return core.Fail("invalid_parameters", "decision must be allow_once, allow_session, deny, or cancel_turn")
		}
	}
	switch dec.Decision {
	case DecisionAnswer, "":
		dec.Decision = DecisionAnswer
		return validateInputReplyAnswers(snap.Questions, snap.ExplicitRequired, dec.Text, dec.Answers)
	case DecisionCancelTurn:
		return nil
	default:
		return core.Fail("invalid_parameters", "decision must be answer or cancel_turn")
	}
}

func (s *Service) persistHumanDecisionSideEffectsLocked(snap InteractionView, dec InteractionDecision, now time.Time) error {
	if dec.Decision == DecisionAllowSession && snap.Kind == InteractionApproval && !snap.HardRedline && snap.AllowSessionOK {
		cur, err := s.store.GetWorker(snap.WorkerID)
		if err != nil {
			return err
		}
		if cur.State == WorkerClosed {
			return core.Fail("conflict", "Worker is closed")
		}
		cur.SessionAutoApprove = true
		cur.UpdatedAt = now
		if err := s.store.SaveWorker(cur); err != nil {
			return err
		}
	}
	if snap.Kind == InteractionInput && hasSecretQuestion(snap.Questions) && dec.Decision == DecisionAnswer {
		curT, gErr := s.store.GetTurn(snap.TurnID)
		if gErr != nil {
			return gErr
		}
		if !curT.HasSecretInput {
			curT.HasSecretInput = true
			curT.UpdatedAt = now
			if sErr := s.store.SaveTurn(curT); sErr != nil {
				return sErr
			}
		}
	}
	return nil
}

// DecideInteractionHuman handles a human approval or question response from
// the desktop popup or Web panel.
// Idempotent by request_id: only the first caller wins.
func (s *Service) DecideInteractionHuman(requestID string, dec InteractionDecision) (InteractionView, error) {
	return s.decideInteractionHuman(requestID, dec, nil)
}

func (s *Service) decideInteractionHuman(requestID string, dec InteractionDecision, check func(InteractionView) error) (InteractionView, error) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return InteractionView{}, core.Fail("invalid_parameters", "request_id is required")
	}
	s.mu.Lock()
	pi, ok := s.interactions.getPendingLocked(requestID)
	if !ok {
		s.mu.Unlock()
		return InteractionView{}, core.Fail("not_found", "Pending interaction not found or already resolved")
	}
	snap := pi.snapshot()
	if err := validateHumanDecision(snap, &dec); err != nil {
		s.mu.Unlock()
		return InteractionView{}, err
	}
	if pi.isResolved() || (pi.ctx != nil && pi.ctx.Err() != nil) || (pi.rt != nil && (pi.rt.cancelled || pi.rt.revoked)) {
		s.mu.Unlock()
		return InteractionView{}, core.Fail("conflict", "Interaction was already resolved or cancelled")
	}
	if check != nil {
		if err := check(snap); err != nil {
			s.mu.Unlock()
			return InteractionView{}, err
		}
	}
	now := s.now().UTC()
	if err := s.persistHumanDecisionSideEffectsLocked(snap, dec, now); err != nil {
		s.mu.Unlock()
		return InteractionView{}, err
	}
	if !pi.claim() {
		s.mu.Unlock()
		return InteractionView{}, core.Fail("conflict", "Interaction was already resolved")
	}
	s.interactions.deletePendingLocked(requestID)
	s.syncTurnInteractionStateLocked(snap.TurnID, nil, "", resolvedInteractionProgress(snap.Kind, dec.Decision), now, dec.Decision != DecisionCancelTurn)
	s.mu.Unlock()

	pi.deliver(dec)
	s.notifyWaiters(snap.TurnID)
	s.notifyInteractionsChanged()
	return snap, nil
}

// SetSessionAutoApproveHuman allows a human (Web UI) to enable or revoke the
// per-worker session auto-approve policy. Synchronized under s.mu with
// DecideInteractionHuman so revokes can never be overwritten by a late grant.
func (s *Service) SetSessionAutoApproveHuman(workerID string, enabled bool) (Worker, error) {
	id := strings.TrimSpace(workerID)
	var toClose *residentProc
	s.mu.Lock()
	w, err := s.store.GetWorker(id)
	if err != nil {
		s.mu.Unlock()
		return Worker{}, core.Fail("not_found", "Worker not found")
	}
	if w.State == WorkerClosed {
		s.mu.Unlock()
		return Worker{}, core.Fail("conflict", "Closed worker cannot be modified")
	}
	if enabled && w.AccessMode == harnesses.AccessReadOnly {
		s.mu.Unlock()
		return Worker{}, core.Fail("forbidden", "read_only worker cannot enable session auto-approve")
	}
	w.SessionAutoApprove = enabled
	w.UpdatedAt = s.now().UTC()
	if err := s.store.SaveWorker(w); err != nil {
		s.mu.Unlock()
		return Worker{}, err
	}
	if !enabled {
		if _, busy := s.workerTurn[w.ID]; !busy {
			toClose = s.residentPool.detachLocked(w.ID)
		}
	}
	s.mu.Unlock()
	s.closeDetachedResident(toClose)
	return w, nil
}
