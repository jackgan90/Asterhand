package workers

import (
	"slices"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
)

// CanReviewPanelApproval reports whether v is a complete, non-secret approval
// for turn whose target adapter supports native host approval forms.
func (s *Service) CanReviewPanelApproval(turn Turn, v InteractionView) bool {
	return v.Kind == InteractionApproval && v.VisibleToHuman && !v.DetailsTruncated &&
		s.descriptorFor(v.HarnessID).SupportsPanelApproval &&
		v.WorkerID == turn.WorkerID && v.TurnID == turn.ID && v.WorkspaceID == turn.WorkspaceID &&
		!hasSecretQuestion(v.Questions)
}

// ListTurnPendingInteractions returns all unresolved pending interactions for a
// single turn in canonical priority order.
func (s *Service) ListTurnPendingInteractions(turnID string) []InteractionView {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.interactions.pendingListForTurnLocked(turnID)
	out := make([]InteractionView, 0, len(list))
	for _, pi := range list {
		out = append(out, pi.snapshot())
	}
	return out
}

// PanelApprovalDetails keeps the original command's working directory local
// to the human prompt without changing the public interaction schema.
type PanelApprovalDetails struct {
	InteractionView
	Workdir string
}

func (s *Service) PanelApproval(turn Turn, requestID string) (PanelApprovalDetails, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pi, ok := s.interactions.getPendingLocked(requestID); ok && !pi.isResolved() {
		if v := pi.snapshot(); s.CanReviewPanelApproval(turn, v) {
			return PanelApprovalDetails{InteractionView: v, Workdir: pi.workdir}, nil
		}
	}
	return PanelApprovalDetails{}, core.Fail("not_found", "Pending approval not found")
}

// DecidePanelApproval shares the human arbiter, including cancellation, with
// Web and the popup. It cannot set session policy or supply question answers.
func (s *Service) DecidePanelApproval(turn Turn, requestID, decision string, check func() error) error {
	if decision != DecisionAllowOnce && decision != DecisionDeny {
		return core.Fail("invalid_parameters", "Expected a one-time decision")
	}
	_, err := s.decideInteractionHuman(requestID, InteractionDecision{Decision: decision}, func(v InteractionView) error {
		if !s.CanReviewPanelApproval(turn, v) {
			return core.Fail("not_found", "Pending approval not found")
		}
		return check()
	})
	return err
}

// Give a visible panel several refresh cycles to report the requests it
// actually rendered. Neither Web visibility nor escalation timers change.
const panelPopupDelay = 6 * time.Second

func (s *Service) popupInteractionsLocked() []InteractionView {
	views := s.interactions.listHumanLocked()
	now := s.clockNow()
	return slices.DeleteFunc(views, func(v InteractionView) bool {
		pi := s.interactions.pending[v.RequestID]
		if pi.rt == nil || !pi.rt.panelLinked || hasSecretQuestion(v.Questions) ||
			(v.Kind == InteractionApproval && !s.descriptorFor(v.HarnessID).SupportsPanelApproval) {
			return false
		}
		if pi.popupTimer == nil {
			pi.popupAfter = now.Add(panelPopupDelay)
			pi.popupTimer = time.AfterFunc(panelPopupDelay, s.notifyInteractionsChanged)
		}
		return now.Before(pi.popupAfter)
	})
}

// PanelShowing is only called for complete, actionable items from a scoped
// turn. A popup already shown stays available to avoid losing typed answers.
func (s *Service) PanelShowing(turnID string, requestIDs []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clockNow()
	for _, id := range requestIDs {
		pi, ok := s.interactions.getPendingLocked(id)
		if ok && pi.popupTimer != nil && now.Before(pi.popupAfter) && pi.snapshot().TurnID == turnID {
			pi.popupAfter = now.Add(panelPopupDelay)
			pi.popupTimer.Reset(panelPopupDelay)
		}
	}
}
