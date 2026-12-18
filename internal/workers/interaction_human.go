package workers

import (
	"sort"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (s *Service) SetInteractionsObserver(fn func([]InteractionView)) {
	s.mu.Lock()
	s.onInteractionsChanged = fn
	s.mu.Unlock()
}

func (s *Service) notifyInteractionsChanged() {
	s.mu.Lock()
	fn := s.onInteractionsChanged
	s.mu.Unlock()
	if fn != nil {
		fn(s.ListHumanInteractions())
	}
}

// ListHumanInteractions returns all currently pending interactions visible to
// human UIs (desktop bottom-right action center and Web panel), ordered with
// approvals ahead of questions, oldest first within each category.
func (s *Service) ListHumanInteractions() []InteractionView {
	s.mu.Lock()
	out := make([]InteractionView, 0, len(s.interactions))
	for _, pi := range s.interactions {
		if pi.isResolved() {
			continue
		}
		v := pi.snapshot()
		if v.VisibleToHuman {
			out = append(out, v)
		}
	}
	s.mu.Unlock()
	sortInteractions(out)
	return out
}

// ListAllPendingInteractions returns all pending interactions (including input
// questions currently in caller-A grace window).
func (s *Service) ListAllPendingInteractions() []InteractionView {
	s.mu.Lock()
	out := make([]InteractionView, 0, len(s.interactions))
	for _, pi := range s.interactions {
		if pi.isResolved() {
			continue
		}
		out = append(out, pi.snapshot())
	}
	s.mu.Unlock()
	sortInteractions(out)
	return out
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

// DecideInteractionHuman handles a human approval or question response from
// either the desktop bottom-right interactive popup or the Web panel.
// Idempotent by request_id: only the first caller wins.
func (s *Service) DecideInteractionHuman(requestID string, dec InteractionDecision) (InteractionView, error) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return InteractionView{}, automation.Fail("invalid_parameters", "request_id is required")
	}
	s.mu.Lock()
	pi, ok := s.interactions[requestID]
	if !ok {
		s.mu.Unlock()
		return InteractionView{}, automation.Fail("not_found", "Pending interaction not found or already resolved")
	}
	snap := pi.snapshot()
	dec.Actor = "human"
	if snap.Kind == InteractionApproval {
		switch dec.Decision {
		case DecisionAllowOnce, DecisionDeny, DecisionCancelTurn:
		case DecisionAllowSession:
			if !snap.AllowSessionOK || snap.HardRedline {
				s.mu.Unlock()
				return InteractionView{}, automation.Fail("forbidden", "Session auto-approve is not permitted for hard-redline requests")
			}
		default:
			s.mu.Unlock()
			return InteractionView{}, automation.Fail("invalid_parameters", "decision must be allow_once, allow_session, deny, or cancel_turn")
		}
	} else {
		switch dec.Decision {
		case DecisionAnswer, "":
			dec.Decision = DecisionAnswer
			if err := validateInputReplyAnswers(snap.Questions, snap.ExplicitRequired, dec.Text, dec.Answers); err != nil {
				s.mu.Unlock()
				return InteractionView{}, err
			}
		case DecisionCancelTurn:
		default:
			s.mu.Unlock()
			return InteractionView{}, automation.Fail("invalid_parameters", "decision must be answer or cancel_turn")
		}
	}
	if pi.isResolved() || (pi.ctx != nil && pi.ctx.Err() != nil) || (pi.rt != nil && (pi.rt.cancelled || pi.rt.revoked)) {
		s.mu.Unlock()
		return InteractionView{}, automation.Fail("conflict", "Interaction was already resolved or cancelled")
	}
	now := s.now().UTC()
	if dec.Decision == DecisionAllowSession && snap.Kind == InteractionApproval && !snap.HardRedline && snap.AllowSessionOK {
		cur, err := s.store.GetWorker(snap.WorkerID)
		if err != nil {
			s.mu.Unlock()
			return InteractionView{}, err
		}
		if cur.State == WorkerClosed {
			s.mu.Unlock()
			return InteractionView{}, automation.Fail("conflict", "Worker is closed")
		}
		cur.SessionAutoApprove = true
		cur.UpdatedAt = now
		if err := s.store.SaveWorker(cur); err != nil {
			s.mu.Unlock()
			return InteractionView{}, err
		}
	}
	if snap.Kind == InteractionInput && hasSecretQuestion(snap.Questions) && dec.Decision == DecisionAnswer {
		curT, gErr := s.store.GetTurn(snap.TurnID)
		if gErr != nil {
			s.mu.Unlock()
			return InteractionView{}, gErr
		}
		if !curT.HasSecretInput {
			curT.HasSecretInput = true
			curT.UpdatedAt = now
			if sErr := s.store.SaveTurn(curT); sErr != nil {
				s.mu.Unlock()
				return InteractionView{}, sErr
			}
		}
	}
	if !pi.claim() {
		s.mu.Unlock()
		return InteractionView{}, automation.Fail("conflict", "Interaction was already resolved")
	}
	delete(s.interactions, requestID)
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
		return Worker{}, automation.Fail("not_found", "Worker not found")
	}
	if w.State == WorkerClosed {
		s.mu.Unlock()
		return Worker{}, automation.Fail("conflict", "Closed worker cannot be modified")
	}
	if enabled && w.AccessMode == harnesses.AccessReadOnly {
		s.mu.Unlock()
		return Worker{}, automation.Fail("forbidden", "read_only worker cannot enable session auto-approve")
	}
	w.SessionAutoApprove = enabled
	w.UpdatedAt = s.now().UTC()
	if err := s.store.SaveWorker(w); err != nil {
		s.mu.Unlock()
		return Worker{}, err
	}
	if !enabled {
		if _, busy := s.workerTurn[w.ID]; !busy {
			if rp, ok := s.residents[w.ID]; ok {
				toClose = rp
				delete(s.residents, w.ID)
			}
		}
	}
	s.mu.Unlock()
	if toClose != nil {
		if ad := s.adapters[toClose.harnessID]; ad != nil {
			_ = ad.CloseThread(toClose.handle)
		}
	}
	return w, nil
}
