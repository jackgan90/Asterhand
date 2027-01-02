package workers

import (
	"slices"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// supportsPanelView decides desktop panel eligibility strictly from the
// intersection of caller host capabilities and target adapter capabilities.
func (s *Service) supportsPanelView(callerID, harnessID string) bool {
	callerCaps, ok := harnesses.StaticCapabilities(callerID)
	return ok && callerCaps.SupportsDesktopPanel && s.descriptorFor(harnessID).SupportsPanelView
}

// supportsPanelApproval requires panel view eligibility plus native approval
// form support on both the calling host and target worker adapter.
func (s *Service) supportsPanelApproval(callerID, harnessID string) bool {
	callerCaps, ok := harnesses.StaticCapabilities(callerID)
	if !ok || !callerCaps.SupportsDesktopPanel || !callerCaps.SupportsDesktopPanelReview {
		return false
	}
	desc := s.descriptorFor(harnessID)
	return desc.SupportsPanelView && desc.SupportsPanelApproval
}

// CanReviewPanelApproval reports whether v is a complete, non-secret approval
// for turn whose caller host and target adapter both support native approval forms.
func (s *Service) CanReviewPanelApproval(turn Turn, v InteractionView) bool {
	return v.Kind == InteractionApproval && v.VisibleToHuman && !v.DetailsTruncated &&
		s.supportsPanelApproval(turn.CallerID, v.HarnessID) &&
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

// ListTurnPendingInteractionDetails returns all unresolved pending interactions
// for a single turn with internal inspection details in canonical priority order.
func (s *Service) ListTurnPendingInteractionDetails(turnID string) []InteractionDetails {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.interactions.pendingListForTurnLocked(turnID)
	out := make([]InteractionDetails, 0, len(list))
	for _, pi := range list {
		out = append(out, pi.detailSnapshot())
	}
	return out
}

// PanelApprovalDetails keeps internal approval inspection fields local to the
// human prompt without changing the public interaction schema.
type PanelApprovalDetails struct {
	InteractionDetails
}

func (s *Service) PanelApproval(turn Turn, requestID string) (PanelApprovalDetails, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pi, ok := s.interactions.getPendingLocked(requestID); ok && !pi.isResolved() {
		if d := pi.detailSnapshot(); s.CanReviewPanelApproval(turn, d.InteractionView) {
			return PanelApprovalDetails{InteractionDetails: d}, nil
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

func (s *Service) popupInteractionDetailsLocked() []InteractionDetails {
	details := s.interactions.listHumanDetailsLocked()
	now := s.clockNow()
	return slices.DeleteFunc(details, func(d InteractionDetails) bool {
		v := d.InteractionView
		pi := s.interactions.pending[v.RequestID]
		if pi.rt == nil || !pi.rt.panelLinked || hasSecretQuestion(v.Questions) ||
			(v.Kind == InteractionApproval && !s.supportsPanelApproval(pi.rt.callerID, v.HarnessID)) {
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
