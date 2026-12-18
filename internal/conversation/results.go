package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

type ResultMessage = wire.ResultMessage
type ResultPage = wire.ResultPage

const MaxResultBytes = 8 << 10

// Optional so an unavailable provider never prevents factual delivery.
func (s *Service) SummarizeBackground(ctx context.Context, facts string) string {
	return s.SummarizeBackgroundForRole(ctx, DefaultRole, facts)
}

func (s *Service) SummarizeBackgroundForRole(ctx context.Context, roleID, facts string) string {
	if roleID == "" {
		roleID = DefaultRole
	}
	if summarizer, ok := s.runtime.(interface {
		SummarizeBackgroundForRole(context.Context, string, string) (string, error)
	}); ok {
		text, err := summarizer.SummarizeBackgroundForRole(ctx, roleID, facts)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(text)
	}
	summarizer, ok := s.runtime.(interface {
		SummarizeBackground(context.Context, string) (string, error)
	})
	if !ok {
		return ""
	}
	text, err := summarizer.SummarizeBackground(ctx, facts)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(text)
}

// AppendResult is internal to the owner node. Clients only consume Results.
// It neither enters the generation queue nor changes the latest turn pointer.
func (s *Service) AppendResult(item ResultMessage) error {
	return s.appendResults(item.Conversation, "", nil, []ResultMessage{item})
}

func (s *Service) CommitPeerReply(conversation, id string, next any, items []ResultMessage) error {
	if !ValidID(id) {
		return FailKey("invalid_request", "err.conv.wire.invalid_message_id")
	}
	return s.appendResults(conversation, id, next, items)
}

func (s *Service) appendResults(conversation, id string, next any, items []ResultMessage) error {
	entries := make([]store.PeerResult, 0, len(items))
	for _, item := range items {
		if item.Conversation != conversation || id != "" && item.Kind != "peer" {
			return FailKey("invalid_request", "err.conv.wire.invalid_message_id")
		}
		if !ValidID(item.Conversation) || !ValidID(item.ID) || item.Turn != "" && !ValidID(item.Turn) ||
			item.Kind != "command" && item.Kind != "worker" && item.Kind != "peer" ||
			len(item.Text) > MaxResultBytes || !utf8.ValidString(item.Text) || strings.TrimSpace(item.Text) == "" {
			return FailKey("invalid_request", "err.conv.wire.invalid_message_id")
		}
		item.Sequence, item.CreatedAt = 0, time.Now().UTC()
		entries = append(entries, store.PeerResult{ID: item.ID, Digest: model.Hash([]string{item.Turn, item.Kind, item.Text}), Value: item})
	}
	convRec, err := s.catalog.conversation(conversation)
	if err != nil {
		return err
	}
	roleID := convRec.Conversation.Target.Role
	if roleID == "" {
		roleID = DefaultRole
	}
	db, ok := s.catalog.store.(*store.Store)
	if !ok {
		return FailKey("unavailable", "err.conv.wire.unavailable")
	}
	var added bool
	localDelegated := false
	if id != "" {
		added, err = db.CommitPeerReply(conversation, roleID, id, next, entries)
	} else {
		entry := entries[0]
		localDelegated = s.catalog.isLocalDelegatedTurn(conversation, items[0].Turn)
		added, err = db.InsertChatResultWithNotice(conversation, roleID, entry.ID, entry.Digest, entry.Value, !localDelegated, !localDelegated)
	}
	if errors.Is(err, store.ErrConflict) {
		return FailKey("conflict", "err.conv.op_bound_other")
	}
	if added {
		s.changed(conversation)
		if !localDelegated {
			s.mu.Lock()
			handler := s.onCompleted
			s.mu.Unlock()
			if handler != nil {
				handler()
			}
		}
	}
	return err
}

// Results stays available without a running Gateway or a configured model.
func (s *Service) Results(conversationID string, after int64, limit int) (ResultPage, error) {
	page := ResultPage{Items: []ResultMessage{}, Next: after}
	if !ValidID(conversationID) || after < 0 || limit < 0 {
		return page, FailKey("invalid_request", "err.conv.wire.invalid_page")
	}
	conversation, err := s.catalog.conversation(conversationID)
	if err != nil {
		return page, err
	}
	page.ConversationVersion = s.conversationVersion(conversation)
	db, ok := s.catalog.store.(*store.Store)
	if !ok {
		return page, FailKey("unavailable", "err.conv.wire.unavailable")
	}
	if limit == 0 || limit > 32 {
		limit = 32
	}
	rows, err := db.ChatResults(conversationID, after, limit+1)
	if err != nil {
		return page, err
	}
	// Keep a page within the 48 KiB text-only MCP budget. A single valid
	// message can exceed it after HTML escaping but always fits PageBytes.
	remaining := 44 << 10
	for _, row := range rows {
		if len(page.Items) == limit || len(page.Items) != 0 && len(row.Body)+32 > remaining {
			page.HasMore = true
			break
		}
		var item ResultMessage
		if err = json.Unmarshal(row.Body, &item); err != nil || item.Conversation != conversationID {
			return ResultPage{}, FailKey("unavailable", "err.conv.catalog_mismatch")
		}
		item.Sequence, page.Next = row.Sequence, row.Sequence
		remaining -= len(row.Body) + 32
		page.Items = append(page.Items, item)
	}
	return page, nil
}
