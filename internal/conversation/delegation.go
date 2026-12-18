package conversation

import (
	"strings"

	"github.com/jackgan90/Asterhand/internal/model"
)

// delegationRelation durably binds a delegated destination conversation to its
// immutable origin. Human follow-up sets HumanClosed one-way to prevent model
// delegation from injecting further turns or leaking private follow-up back.
type delegationRelation struct {
	SourceNode      string `json:"source_node_id"`
	SourceRole      string `json:"source_role_id"`
	DelegationID    string `json:"delegation_id"`
	PairBinding     string `json:"pair_binding,omitempty"`
	DestinationNode string `json:"destination_node_id"`
	DestinationRole string `json:"destination_role_id"`
	DestinationConv string `json:"destination_conversation_id"`
	HumanClosed     bool   `json:"human_closed,omitempty"`
	HumanClosedAt   string `json:"human_closed_at,omitempty"`
}

func (r delegationRelation) matches(other delegationRelation) bool {
	return r.SourceNode == other.SourceNode &&
		r.SourceRole == other.SourceRole &&
		r.DelegationID == other.DelegationID &&
		r.PairBinding == other.PairBinding &&
		r.DestinationNode == other.DestinationNode &&
		r.DestinationRole == other.DestinationRole &&
		r.DestinationConv == other.DestinationConv
}

func (c catalog) delegation(convID string) (delegationRelation, bool, error) {
	var rel delegationRelation
	err := c.store.Get("chat-delegation", convID, &rel)
	if err == nil {
		return rel, true, nil
	}
	if isMissing(err) {
		return delegationRelation{}, false, nil
	}
	return delegationRelation{}, false, err
}

func (c catalog) listDelegations(ids []string) (map[string]delegationRelation, error) {
	result := make(map[string]delegationRelation)
	if ids != nil && len(ids) == 0 {
		return result, nil
	}
	var all []delegationRelation
	if err := c.store.List("chat-delegation", &all); err != nil {
		return nil, err
	}
	if ids == nil {
		for _, rel := range all {
			if rel.DestinationConv != "" {
				result[rel.DestinationConv] = rel
			}
		}
		return result, nil
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	for _, rel := range all {
		if wanted[rel.DestinationConv] {
			result[rel.DestinationConv] = rel
		}
	}
	return result, nil
}

// isLocalDelegatedTurn reports whether turnID inside convID belongs to a
// same-node role delegation turn (so background results mirror unread to the
// source role rather than triggering a duplicate unread on the target role).
func (c catalog) isLocalDelegatedTurn(convID, turnID string) bool {
	if convID == "" || turnID == "" {
		return false
	}
	rel, ok, err := c.delegation(convID)
	if err != nil || !ok || rel.PairBinding != "" {
		return false
	}
	var turns []turnRecord
	if err := c.store.List("chat-turn", &turns); err != nil {
		return false
	}
	for _, rec := range turns {
		if rec.Turn.Conversation == convID && (rec.RuntimeRequest == turnID || rec.Turn.ID == turnID) {
			return rec.Source == "" && rec.DelegationDepth != 0
		}
	}
	return false
}

func (c catalog) saveDelegation(rel delegationRelation) error {
	return c.store.Put("chat-delegation", rel.DestinationConv, rel)
}

func (c catalog) expectedDelegation(r Request, convID string) delegationRelation {
	sourceNode := c.nodeID
	if r.Source != "" {
		sourceNode, _, _ = strings.Cut(r.Source, ".")
	}
	return delegationRelation{
		SourceNode:      sourceNode,
		SourceRole:      r.SourceRole,
		DelegationID:    r.DelegationID,
		PairBinding:     r.Source,
		DestinationNode: r.Target.Node,
		DestinationRole: r.Target.Role,
		DestinationConv: convID,
	}
}

func (c catalog) ensureDelegationOnPrepare(r Request, convID string, convExisted bool) error {
	if r.DelegationDepth == 0 {
		return nil
	}
	if r.Source == "" && r.SourceRole == r.Target.Role {
		return FailKey("invalid_request", "err.conv.delegation_self")
	}
	want := c.expectedDelegation(r, convID)
	existing, found, err := c.delegation(convID)
	if err != nil {
		return err
	}
	if found {
		if existing.HumanClosed {
			return FailKey("forbidden", "err.conv.delegation_closed")
		}
		if !existing.matches(want) {
			return FailKey("forbidden", "err.peer.chat_denied")
		}
		return nil
	}
	if convExisted {
		return FailKey("forbidden", "err.peer.chat_denied")
	}
	if cs, ok := c.store.(atomicClaimStore); ok {
		inserted, err := cs.PutIfAbsent("chat-delegation", convID, want)
		if err != nil {
			return err
		}
		if !inserted {
			again, ok, err := c.delegation(convID)
			if err != nil {
				return err
			}
			if !ok || again.HumanClosed || !again.matches(want) {
				return FailKey("forbidden", "err.peer.chat_denied")
			}
		}
		return nil
	}
	return c.saveDelegation(want)
}

func (c catalog) checkDelegationAdmission(r Request, item conversationRecord) (*delegationRelation, error) {
	existing, found, err := c.delegation(item.Conversation.ID)
	if err != nil {
		return nil, err
	}
	if r.DelegationDepth != 0 {
		if r.Source == "" && r.SourceRole == r.Target.Role {
			return nil, FailKey("invalid_request", "err.conv.delegation_self")
		}
		want := c.expectedDelegation(r, item.Conversation.ID)
		if !found {
			// Existing non-delegated (including blank private) conversations must never
			// be retroactively turned into delegated conversations on enqueue/submit;
			// new delegated conversations establish chat-delegation atomically in prepare.
			return nil, FailKey("forbidden", "err.peer.chat_denied")
		}
		if existing.HumanClosed {
			return nil, FailKey("forbidden", "err.conv.delegation_closed")
		}
		if !existing.matches(want) {
			return nil, FailKey("forbidden", "err.peer.chat_denied")
		}
		return nil, nil
	}
	if found && !existing.HumanClosed {
		closed := existing
		closed.HumanClosed = true
		closed.HumanClosedAt = model.Now()
		return &closed, nil
	}
	return nil, nil
}
