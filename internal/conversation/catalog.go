package conversation

import (
	"errors"
	"sort"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

const catalogVersion = 1

// These records intentionally contain no full prompt, queued body, response
// body, or runtime credential. Bounded sanitized titles may be stored only
// after durable runtime custody or read-only backfill from persisted history.
type conversationRecord struct {
	Version         int          `json:"version"`
	Conversation    Conversation `json:"conversation"`
	Binding         Binding      `json:"binding"`
	LatestOperation string       `json:"latest_operation,omitempty"`
	ActivityTracked bool         `json:"activity_tracked,omitempty"`
	HasActivity     bool         `json:"has_activity,omitempty"`
}

type turnRecord struct {
	userPreview         string            // Memory only until the runtime accepts the input.
	notices             []store.ChatEvent // Retain until turn and notices commit together.
	approvalRevision    string            // Only the current, live ticket can be decided remotely.
	needsSave           bool              // A failed write must be retried even if the next observation is unchanged.
	Source              string            `json:"source,omitempty"`
	AuthSource          string            `json:"auth_source,omitempty"`
	AuthGrant           string            `json:"auth_grant,omitempty"`
	DelegationDepth     uint8             `json:"delegation_depth,omitempty"`
	SourceRole          string            `json:"source_role_id,omitempty"`
	DelegationID        string            `json:"delegation_id,omitempty"`
	cancelAfterDispatch bool
	Version             int       `json:"version"`
	Target              Target    `json:"target"`
	Turn                Turn      `json:"turn"`
	Digest              string    `json:"digest"`
	DraftRevision       uint64    `json:"draft_revision"`
	RuntimeRequest      string    `json:"runtime_request"`
	Binding             Binding   `json:"binding"`
	Unsettled           bool      `json:"unsettled"`
	TimeoutStops        uint8     `json:"timeout_stops,omitempty"`
	TimeoutStopAt       time.Time `json:"timeout_stop_at,omitzero"`
}

func (r *turnRecord) effectiveAuthSource() string {
	if r == nil {
		return ""
	}
	if r.Source != "" {
		return r.Source
	}
	return r.AuthSource
}

type opClaim struct {
	Target       Target `json:"target"`
	Kind         string `json:"kind"` // "create" | "turn"
	Conversation string `json:"conversation_id,omitempty"`
	Digest       string `json:"digest,omitempty"`
}

type catalog struct {
	people      *participants
	store       metadataStore
	nodeID      string
	target      Target
	lookupState func(string) RoleState
}

type metadataStore interface {
	Get(string, string, any) error
	Put(string, string, any) error
	List(string, any) error
}

type atomicClaimStore interface {
	PutIfAbsent(string, string, any) (bool, error)
}

func (c catalog) roleState(roleID string) RoleState {
	if c.lookupState != nil {
		return c.lookupState(roleID)
	}
	if roleID == DefaultRole {
		return RoleState{Exists: true, Revision: "default-v1"}
	}
	return RoleState{}
}

func (c catalog) conversation(id string) (conversationRecord, error) {
	var record conversationRecord
	err := c.store.Get("chat-conversation", id, &record)
	if errors.Is(err, store.ErrNotFound) {
		return record, FailKey("not_found", "err.conv.not_found")
	}
	if err != nil {
		return record, err
	}
	roleID := record.roleID()
	if record.Conversation.Target.Role == "" {
		record.Conversation.Target.Role = roleID
	}
	if record.Binding.Role == "" {
		record.Binding.Role = roleID
	}
	if record.Version != catalogVersion || record.Conversation.Target.Node != c.nodeID || !record.Binding.matchesRole(roleID) {
		return record, FailKey("binding_changed", "err.conv.catalog_mismatch")
	}
	return record, nil
}

func (c catalog) conversationForTarget(id string, target Target) (conversationRecord, error) {
	record, err := c.conversation(id)
	if err != nil {
		return record, err
	}
	if record.Conversation.Target != target {
		return conversationRecord{}, FailKey("not_found", "err.conv.not_found")
	}
	return record, nil
}

func (c catalog) turn(operation string) (turnRecord, error) {
	var record turnRecord
	err := c.store.Get("chat-turn", operation, &record)
	if err == nil {
		if record.Target.Role == "" {
			record.Target.Role = record.roleID()
		}
		if record.Binding.Role == "" {
			record.Binding.Role = record.Target.Role
		}
		record.restoreAuthor()
	}
	if err == nil && (record.Version != catalogVersion || record.Target.Node != c.nodeID) {
		err = FailKey("binding_changed", "err.conv.turn_mismatch")
	}
	return record, err
}

func (c catalog) saveConversation(record conversationRecord) error {
	return c.store.Put("chat-conversation", record.Conversation.ID, record)
}

func (c catalog) saveTurn(record turnRecord) error {
	record.restoreAuthor()
	if err := c.store.Put("chat-turn", record.Turn.Operation, record); err != nil {
		return err
	}
	c.people.remember(record.Turn)
	return nil
}

// claimOperation enforces atomic node-wide operation_id uniqueness across all
// roles using SQLite PutIfAbsent when available. Re-submitting the same
// operation_id with a different target, kind, or digest fails with conflict.
func (c catalog) claimOperation(opID string, claim opClaim) error {
	if opID == "" {
		return nil
	}
	if cs, ok := c.store.(atomicClaimStore); ok {
		inserted, err := cs.PutIfAbsent("chat-op", opID, claim)
		if err != nil {
			return err
		}
		if inserted {
			return nil
		}
		var existing opClaim
		if err := c.store.Get("chat-op", opID, &existing); err != nil {
			return err
		}
		if existing.Target != claim.Target || existing.Kind != claim.Kind {
			return FailKey("conflict", "err.conv.op_bound_other")
		}
		if claim.Kind == "turn" && existing.Digest != "" && claim.Digest != "" && existing.Digest != claim.Digest {
			return FailKey("conflict", "err.conv.op_bound_other")
		}
		return nil
	}
	var existing opClaim
	if err := c.store.Get("chat-op", opID, &existing); err == nil {
		if existing.Target != claim.Target || existing.Kind != claim.Kind {
			return FailKey("conflict", "err.conv.op_bound_other")
		}
		if claim.Kind == "turn" && existing.Digest != "" && claim.Digest != "" && existing.Digest != claim.Digest {
			return FailKey("conflict", "err.conv.op_bound_other")
		}
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return c.store.Put("chat-op", opID, claim)
}

func (c catalog) list(roleFilter string, offset int, source string, include func(conversationRecord) bool) ([]Conversation, error) {
	var records []conversationRecord
	if err := c.store.List("chat-conversation", &records); err != nil {
		return nil, err
	}
	view, err := c.listOrigins(nil)
	if err != nil {
		return nil, err
	}
	activity, err := c.readActivities(source, nil)
	if err != nil {
		return nil, err
	}
	list := make([]Conversation, 0, len(records))
	for _, record := range records {
		if record.Version != catalogVersion {
			return nil, FailKey("binding_changed", "err.conv.catalog_incompatible")
		}
		roleID := record.roleID()
		if record.Conversation.Target.Role == "" {
			record.Conversation.Target.Role = roleID
		}
		if record.Conversation.Target.Node != c.nodeID {
			continue
		}
		if roleFilter != "" && record.Conversation.Target.Role != roleFilter {
			continue
		}
		c.projectList(&record.Conversation, view)
		showActivity(&record.Conversation, activity[record.Conversation.ID])
		if include == nil || include(record) {
			list = append(list, record.Conversation)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := lastActivity(list[i]), lastActivity(list[j])
		if a.Equal(b) {
			return list[i].ID < list[j].ID
		}
		return a.After(b)
	})
	if offset >= len(list) {
		return []Conversation{}, nil
	}
	return list[offset:min(offset+50, len(list))], nil
}

func (c catalog) turns() ([]turnRecord, error) {
	var records []turnRecord
	if err := c.store.List("chat-turn", &records); err != nil {
		return nil, err
	}
	for i := range records {
		if records[i].Target.Role == "" {
			records[i].Target.Role = records[i].roleID()
		}
		if records[i].Binding.Role == "" {
			records[i].Binding.Role = records[i].Target.Role
		}
		if records[i].Version != catalogVersion || records[i].Target.Node != c.nodeID {
			return nil, FailKey("binding_changed", "err.conv.turn_mismatch")
		}
	}
	return records, nil
}

func (c catalog) latest(conversation string) (*Turn, error) {
	item, err := c.conversation(conversation)
	if err != nil {
		return nil, err
	}
	if item.LatestOperation == "" {
		return nil, nil
	}
	record, err := c.turn(item.LatestOperation)
	return &record.Turn, err
}

func ConversationID(target Target, operation string) string {
	id := model.Hash(struct {
		Target    Target
		Operation string
	}{target, operation})[:32]
	return id
}

func createRecord(target Target, roleRevision string, operation string, d Descriptor) conversationRecord {
	if roleRevision == "" {
		roleRevision = "default-v1"
	}
	id := ConversationID(target, operation)
	now := time.Now().UTC()
	return conversationRecord{
		Version:         catalogVersion,
		Conversation:    Conversation{ID: id, Target: target, RoleRevision: roleRevision, Runtime: d.ID, State: "creating", CreatedAt: now, UpdatedAt: now},
		Binding:         Binding{Role: target.Role, Runtime: d.ID, Generation: d.Binding, Key: id},
		ActivityTracked: true,
		HasActivity:     false,
	}
}
