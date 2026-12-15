package conversation

import (
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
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
	s.mu.Lock()
	if a := s.active; a != nil && a.Turn.Conversation == id {
		parts = append(parts, a.Turn.Operation, a.Turn.Delivery, a.Turn.Run)
	}
	for _, q := range s.queue {
		if q.item.Conversation == id {
			parts = append(parts, q.item.Operation, q.item.State)
		}
	}
	s.mu.Unlock()
	return model.Hash(parts)
}

// The local viewer can be reading a shared thread while access changes. Use
// the same state already projected for history and leave peer responses alone.
func withAccess(version string, conv *Conversation) string {
	if conv != nil && conv.AccessClosed {
		return version + ".closed"
	}
	return version
}

func (s *Service) pendingApprovals() []wire.PendingApproval {
	items, _ := s.reviewApprovals(Request{}, "", nil)
	return items
}

// HasPendingApprovals checks the same active turn as the desktop list. The
// tray only needs a presence check and must not start a runtime or read disk.
func (s *Service) HasPendingApprovals() bool {
	provider, ok := s.runtime.(interface{ CurrentWorkspace() *workspace.Service })
	if !ok {
		return false
	}
	s.mu.Lock()
	if s.active == nil || s.stopping || s.fault != nil {
		s.mu.Unlock()
		return false
	}
	conversation, request := s.active.Turn.Conversation, s.active.RuntimeRequest
	s.mu.Unlock()
	return len(provider.CurrentWorkspace().PendingApprovals(conversation, request)) > 0
}

// ReviewPeerApprovals is used only by the human approval endpoint after
// pairing and permission checks. The normal chat dispatcher stays closed.
func (s *Service) ReviewPeerApprovals(r Request, revision string, owns func(string) bool) ([]wire.PendingApproval, error) {
	if r.Source == "" || r.Grant == "" || revision == "" || r.Target != s.Target() || owns == nil {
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
	// One generation slot per node. Idle queries must not start a workspace
	// or load model settings. A stale ticket cannot attach to another turn.
	s.mu.Lock()
	if s.active == nil || s.stopping {
		s.mu.Unlock()
		return stale()
	}
	active := *s.active
	s.mu.Unlock()
	turn, request, target := active.Turn, active.RuntimeRequest, active.Target
	if remote && (active.Source != r.Source || active.approvalRevision != revision ||
		active.DelegationDepth != 0 || turn.AuthorKind != "user" || target != r.Target ||
		r.Conversation != "" && r.Conversation != turn.Conversation || !owns(turn.Conversation)) {
		return stale()
	}
	files, err := s.Workspace()
	if err != nil || files == nil {
		return stale()
	}
	node := turn.AuthorNode
	if node == target.Node {
		node = ""
	}
	var items []wire.PendingApproval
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
				if _, err := files.ApproveToolCall(turn.Conversation, item.Approval, r.Decision); err != nil {
					return stale()
				}
				return nil, nil
			default:
				return nil, FailKey("forbidden", "err.peer.chat_denied")
			}
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return stale()
	}
	return items, nil
}
