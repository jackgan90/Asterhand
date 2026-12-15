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
	DelegationDepth     uint8             `json:"delegation_depth,omitempty"`
	cancelAfterDispatch bool
	Version             int     `json:"version"`
	Target              Target  `json:"target"`
	Turn                Turn    `json:"turn"`
	Digest              string  `json:"digest"`
	DraftRevision       uint64  `json:"draft_revision"`
	RuntimeRequest      string  `json:"runtime_request"`
	Binding             Binding `json:"binding"`
	Unsettled           bool    `json:"unsettled"`
}

type catalog struct {
	people *participants
	store  metadataStore
	target Target
}

type metadataStore interface {
	Get(string, string, any) error
	Put(string, string, any) error
	List(string, any) error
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
	if record.Version != catalogVersion || record.Conversation.Target != c.target || !record.Binding.matchesRole(c.target.Role) {
		return record, FailKey("binding_changed", "err.conv.catalog_mismatch")
	}
	return record, nil
}

func (c catalog) turn(operation string) (turnRecord, error) {
	var record turnRecord
	err := c.store.Get("chat-turn", operation, &record)
	if err == nil {
		record.restoreAuthor()
	}
	if err == nil && (record.Version != catalogVersion || record.Target != c.target) {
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

func (c catalog) list(offset int, source string, include func(conversationRecord) bool) ([]Conversation, error) {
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
		c.projectList(&record.Conversation, view)
		showActivity(&record.Conversation, activity[record.Conversation.ID])
		if record.Conversation.Target == c.target && (include == nil || include(record)) {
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
	for _, record := range records {
		if record.Version != catalogVersion || record.Target != c.target {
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

func createRecord(target Target, operation string, d Descriptor) conversationRecord {
	id := ConversationID(target, operation)
	now := time.Now().UTC()
	return conversationRecord{
		Version:         catalogVersion,
		Conversation:    Conversation{ID: id, Target: target, RoleRevision: "default-v1", Runtime: d.ID, State: "creating", CreatedAt: now, UpdatedAt: now},
		Binding:         Binding{Role: target.Role, Runtime: d.ID, Generation: d.Binding, Key: id},
		ActivityTracked: true,
		HasActivity:     false,
	}
}
