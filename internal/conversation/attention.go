package conversation

import (
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

// SetChangeHandler connects the visible desktop view to changes made outside
// that editor. The signal carries no message body and never takes focus.
func (s *Service) SetChangeHandler(handler func(string)) {
	s.mu.Lock()
	s.onChanged = handler
	s.mu.Unlock()
}

func (s *Service) changed(conversation string) {
	s.mu.Lock()
	fn := s.onChanged
	s.mu.Unlock()
	if fn != nil {
		fn(conversation)
	}
}

// A results read already has the durable conversation record. Combine it
// with this conversation's live work to detect even turns that start AND
// finish between two polls. Never expose a node-wide activity counter.
func (s *Service) conversationVersion(row conversationRecord) string {
	id := row.Conversation.ID
	parts := []string{id, row.LatestOperation, row.Conversation.State}
	if st := s.roleState(row.roleID()); st.Archived {
		parts = append(parts, "role_archived")
	}
	s.mu.Lock()
	if slot := s.existingSlotLocked(row.roleID()); slot != nil {
		if a := slot.active; a != nil && a.Turn.Conversation == id {
			parts = append(parts, a.Turn.Operation, a.Turn.Delivery, a.Turn.Run)
		}
		for _, q := range slot.queue {
			if q.item.Conversation == id {
				parts = append(parts, q.item.Operation, q.item.State)
			}
		}
	}
	s.mu.Unlock()
	return model.Hash(parts)
}

// The local viewer can be reading a shared thread while access changes. Use
// the same state already projected for history and leave peer responses alone.
func withAccess(version string, conv *Conversation) string {
	if conv != nil && conv.AccessClosed {
		version += ".closed"
	}
	if conv != nil && conv.RoleArchived {
		version += ".archived"
	}
	return version
}

func (s *Service) pendingApprovals(roleFilter string) []wire.PendingApproval {
	items, _ := s.reviewApprovals(Request{Target: Target{Node: s.catalog.nodeID, Role: roleFilter}}, "", nil)
	return items
}

// HasPendingApprovals checks all active role turns. The tray only needs a
// presence check and must not start a runtime or read disk.
func (s *Service) HasPendingApprovals() bool {
	type activeCheck struct {
		roleID, convID, reqID string
	}
	s.mu.Lock()
	if s.stopping || s.fault != nil {
		s.mu.Unlock()
		return false
	}
	var checks []activeCheck
	for _, id := range s.sortedSlotIDsLocked() {
		slot := s.slots[id]
		if slot.active != nil && slot.fault == nil {
			checks = append(checks, activeCheck{
				roleID: id,
				convID: slot.active.Turn.Conversation,
				reqID:  slot.active.RuntimeRequest,
			})
		}
	}
	s.mu.Unlock()
	for _, chk := range checks {
		ws := s.currentWorkspaceForRole(chk.roleID)
		if ws != nil && len(ws.PendingApprovals(chk.convID, chk.reqID)) > 0 {
			return true
		}
	}
	return false
}

// ReviewPeerApprovals is used only by the human approval endpoint after
// pairing and permission checks. The normal chat dispatcher stays closed.
func (s *Service) ReviewPeerApprovals(r Request, revision string, owns func(string) bool) ([]wire.PendingApproval, error) {
	if r.Source == "" || r.Grant == "" || revision == "" || r.Target.Node != s.catalog.nodeID || owns == nil {
		return nil, FailKey("forbidden", "err.peer.chat_denied")
	}
	if r.Target.Role == "" && r.Action != "pending_approvals" {
		return nil, FailKey("forbidden", "err.peer.chat_denied")
	}
	if r.Target.Role != "" && !wire.ValidRoleID(r.Target.Role) {
		return nil, FailKey("forbidden", "err.peer.chat_denied")
	}
	return s.reviewApprovals(r, revision, owns)
}

func (s *Service) reviewApprovals(r Request, revision string, owns func(string) bool) ([]wire.PendingApproval, error) {
	remote := r.Source != ""
	stale := func() ([]wire.PendingApproval, error) {
		if r.Action == "approve_tool" {
			return nil, FailKey("already_resolved", "err.peer.approval_stale")
		}
		return nil, nil
	}
	// Idle queries must not start a workspace or load model settings.
	// A stale ticket cannot attach to another turn.
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return stale()
	}
	var actives []turnRecord
	if r.Target.Role != "" {
		if slot := s.existingSlotLocked(r.Target.Role); slot != nil && slot.active != nil && slot.fault == nil {
			actives = append(actives, *slot.active)
		}
	} else {
		for _, id := range s.sortedSlotIDsLocked() {
			slot := s.slots[id]
			if slot.active != nil && slot.fault == nil {
				actives = append(actives, *slot.active)
			}
		}
	}
	s.mu.Unlock()
	if len(actives) == 0 {
		return stale()
	}

	var items []wire.PendingApproval
	for _, active := range actives {
		turn, request, target := active.Turn, active.RuntimeRequest, active.Target
		if target.Role == "" {
			target.Role = active.roleID()
		}
		if remote && (active.Source != r.Source || active.approvalRevision != revision ||
			active.DelegationDepth != 0 || turn.AuthorKind != "user" ||
			(r.Target.Role != "" && target != r.Target) ||
			(r.Target.Role == "" && target.Node != r.Target.Node) ||
			r.Conversation != "" && r.Conversation != turn.Conversation || !owns(turn.Conversation)) {
			continue
		}
		files, err := s.workspaceForRole(target.Role)
		if err != nil || files == nil {
			continue
		}
		node := turn.AuthorNode
		if node == target.Node {
			node = ""
		}
		for _, op := range files.PendingApprovals(turn.Conversation, request) {
			item := wire.PendingApproval{
				Conversation: turn.Conversation, Turn: turn.ID, Operation: turn.Operation,
				Target: target, Approval: op.Approval.ID, Kind: op.Approval.Kind, Tool: op.Tool, SourceNode: node,
			}
			if remote {
				if !files.PendingPeerApproval(op, r.Source, r.Grant) {
					continue
				}
				switch r.Action {
				case "pending_approvals":
				case "approval_details":
					if r.Conversation == "" {
						return nil, FailKey("forbidden", "err.peer.chat_denied")
					}
					item.Details = toWireToolApproval(op.Approval)
					item.Details.CanAlways, item.Details.CanSession = false, false
				case "approve_tool":
					if r.Operation != turn.Operation || r.Conversation != turn.Conversation || r.ApprovalID != item.Approval ||
						(r.Decision != "allow_once" && r.Decision != "deny") {
						continue
					}
					if _, err := files.ApproveToolCallForTurn(turn.Conversation, request, item.Approval, r.Decision); err != nil {
						return stale()
					}
					return nil, nil
				default:
					return nil, FailKey("forbidden", "err.peer.chat_denied")
				}
			}
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return stale()
	}
	return items, nil
}
