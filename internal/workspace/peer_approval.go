package workspace

// PendingPeerApproval confirms the executor still owns this exact live
// ticket. The activity projection can outlive a timeout or an earlier click.
func (s *Service) PendingPeerApproval(op Operation, source, grant string) bool {
	if s.exec == nil || source == "" || grant == "" || op.Approval == nil ||
		op.Scope.Source != source || op.Scope.Grant != grant || op.Scope.DelegationDepth != 0 ||
		s.checkExecGrant(op.Scope) != nil {
		return false
	}
	return s.exec.IsApprovalPending(op.Approval.ID, op.ID, op.Scope)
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
	if s.exec == nil || source == "" {
		return
	}
	cancelled, wake := s.exec.CancelPeerApprovals(source, revision)
	for _, item := range cancelled {
		view := item.View
		s.updateCallApprovalRecord(item.CallID, "", "", "cancelled", "not_authorized", &view)
	}
	if wake {
		s.sched.wake()
	}
}
