package workspace

import (
	"slices"
	"time"
)

// PendingPeerApproval confirms the executor still owns this exact live
// ticket. The activity projection can outlive a timeout or an earlier click.
func (s *Service) PendingPeerApproval(op Operation, source, grant string) bool {
	if s.exec == nil || source == "" || grant == "" || op.Approval == nil ||
		op.Scope.Source != source || op.Scope.Grant != grant || op.Scope.DelegationDepth != 0 ||
		s.checkExecGrant(op.Scope) != nil {
		return false
	}
	m := s.exec
	m.mu.Lock()
	defer m.mu.Unlock()
	tk := m.approvals[op.Approval.ID]
	return tk != nil && tk.callID == op.ID && tk.scope == op.Scope && tk.decision == "" &&
		tk.cancelReason == "" && !tk.claimed && !tk.settled && time.Now().Before(tk.deadline)
}

// A decision belongs to the exact peer revision admitted for this turn.
// Never read the peer database while holding a workspace or executor lock.
func (s *Service) checkExecGrant(scope Scope) error {
	if scope.Source == "" {
		return nil
	}
	if p := s.scopePolicy(scope); !p.Chat || !p.Execute {
		return fail("not_authorized")
	}
	return nil
}

// InvalidatePeerApprovals only withdraws pending decisions. A command or
// Worker already accepted by its independent service remains under local control.
func (s *Service) InvalidatePeerApprovals(source, revision string) {
	m := s.exec
	if m == nil || source == "" {
		return
	}
	type cancelledCard struct {
		callID string
		view   ApprovalView
	}
	var cancelled []cancelledCard
	wake := false
	m.mu.Lock()
	for _, tk := range m.approvals {
		if tk.scope.Source != source || tk.scope.Grant != revision || tk.claimed || tk.settled {
			continue
		}
		if m.cancelApprovalTicketLocked(tk, "not_authorized") {
			wake = true
		}
		if tk.cancelReason == "not_authorized" {
			view := tk.view
			view.Targets = slices.Clone(view.Targets)
			cancelled = append(cancelled, cancelledCard{tk.callID, view})
		}
	}
	m.mu.Unlock()
	for _, item := range cancelled {
		s.updateCallApprovalRecord(item.callID, "", "", "cancelled", "not_authorized", &item.view)
	}
	if wake {
		s.sched.wake()
	}
}
