package conversation

import (
	"encoding/json"

	"github.com/jackgan90/Asterhand/internal/store"
)

type ListFilter struct {
	IncludeEmpty bool
	RelationNode string
	Role         string
	Membership   string
}

// ListPage bounds both row reads and serialized payload size, even when titles
// are long or an actor's allowed conversations are sparse. A nonempty next
// cursor can accompany an empty or shortened page; callers must continue until
// next == 0 rather than treating that as end-of-list.
func (s *Service) ListPage(before int64, limit int, includeEmpty bool, allowed func(string) bool) ([]Conversation, int64, error) {
	return s.ListRelated(before, limit, includeEmpty, "", allowed)
}

func (s *Service) ListRelated(before int64, limit int, includeEmpty bool, relation string, allowed func(string) bool) ([]Conversation, int64, error) {
	return s.ListFiltered(before, limit, ListFilter{IncludeEmpty: includeEmpty, RelationNode: relation}, allowed)
}

func (s *Service) ListFiltered(before int64, limit int, filter ListFilter, allowed func(string) bool) ([]Conversation, int64, error) {
	const conversationPageByteBudget = 44 * 1024
	if rowPager, ok := s.catalog.store.(interface {
		PageRows(string, int64, int) ([]store.PagedRow, int64, error)
	}); ok {
		s.mu.Lock()
		snap := s.listSnapshotLocked()
		rows, next, err := rowPager.PageRows("chat-conversation", before, limit)
		s.mu.Unlock()
		if err != nil {
			return nil, 0, err
		}
		return s.filterListPageRows(snap, rows, next, conversationPageByteBudget, filter, allowed)
	}
	if pager, ok := s.catalog.store.(interface {
		Page(string, int64, int) ([]json.RawMessage, int64, error)
	}); ok {
		s.mu.Lock()
		snap := s.listSnapshotLocked()
		rawRows, next, err := pager.Page("chat-conversation", before, limit)
		s.mu.Unlock()
		if err != nil {
			return nil, 0, err
		}
		rows := make([]store.PagedRow, len(rawRows))
		for i, raw := range rawRows {
			rows[i] = store.PagedRow{Body: raw}
		}
		return s.filterListPageRows(snap, rows, next, 0, filter, allowed)
	}
	return nil, 0, FailKey("unsupported", "err.conv.capability_unsupported")
}

func (s *Service) filterListPageRows(snap listViewSnapshot, rows []store.PagedRow, next int64, byteBudget int, filter ListFilter, allowed func(string) bool) ([]Conversation, int64, error) {
	records := make([]conversationRecord, len(rows))
	ids := make([]string, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal(row.Body, &records[i]); err != nil {
			return nil, 0, err
		}
		ids[i] = records[i].Conversation.ID
	}
	view, err := s.catalog.listOrigins(ids)
	if err != nil {
		return nil, 0, err
	}
	activity, err := s.catalog.readActivities("", ids)
	if err != nil {
		return nil, 0, err
	}
	items := []Conversation{}
	totalBytes := 2 // outer JSON array brackets
	var lastProcessedRowID int64
	for i, row := range rows {
		item := records[i]
		if item.Conversation.Target.Role == "" {
			item.Conversation.Target.Role = item.roleID()
		}
		s.catalog.projectList(&item.Conversation, view)
		showActivity(&item.Conversation, activity[item.Conversation.ID])
		if item.Version == catalogVersion && item.Conversation.Target.Node == s.catalog.nodeID &&
			(filter.Role == "" || item.Conversation.Target.Role == filter.Role) &&
			(filter.IncludeEmpty || snap.visible(item)) && allowed(item.Conversation.ID) &&
			matchesRelation(item.Conversation, filter.RelationNode, filter.Membership) {
			conv := snap.decorate(item.Conversation)
			encoded, err := json.Marshal(conv)
			if err != nil {
				return nil, 0, err
			}
			added := len(encoded)
			if len(items) > 0 {
				added++ // comma separator
			}
			if byteBudget > 0 && len(items) > 0 && totalBytes+added > byteBudget && row.RowID > 0 {
				return items, lastProcessedRowID, nil
			}
			items = append(items, conv)
			totalBytes += added
		}
		if row.RowID > 0 {
			lastProcessedRowID = row.RowID
		}
	}
	return items, next, nil
}

// OperationStatus only consults metadata/receipts and never re-enqueues a body.
func (s *Service) OperationStatus(operation string) (*Conversation, *Turn, error) {
	s.mu.Lock()
	if record, err := s.catalog.turn(operation); err == nil {
		s.mu.Unlock()
		return nil, &record.Turn, nil
	} else if !isMissing(err) {
		s.mu.Unlock()
		return nil, nil, err
	}
	var intent queueIntent
	if err := s.catalog.store.Get("chat-intent", operation, &intent); err == nil {
		s.mu.Unlock()
		return nil, &intent.Turn, nil
	} else if !isMissing(err) {
		s.mu.Unlock()
		return nil, nil, err
	}
	var claim opClaim
	if err := s.catalog.store.Get("chat-op", operation, &claim); err == nil && claim.Kind == "create" && claim.Conversation != "" {
		item, err := s.catalog.conversation(claim.Conversation)
		s.mu.Unlock()
		if err != nil {
			if PublicError(err).Code == "not_found" {
				return nil, nil, store.ErrNotFound
			}
			return nil, nil, err
		}
		conv := item.Conversation
		return &conv, nil, s.catalog.projectOne(&conv)
	}
	// Conversation IDs depend only on target and operation, not on runtime
	// configuration, so an old receipt remains queryable after model changes.
	id := createRecord(s.Target(), "", operation, Descriptor{}).Conversation.ID
	item, err := s.catalog.conversation(id)
	s.mu.Unlock()
	if err != nil {
		if PublicError(err).Code == "not_found" {
			return nil, nil, store.ErrNotFound
		}
		return nil, nil, err
	}
	conv := item.Conversation
	return &conv, nil, s.catalog.projectOne(&conv)
}
