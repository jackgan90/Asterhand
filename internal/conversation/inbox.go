package conversation

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/store"
)

// Only use the first line of an accepted input or a saved final answer.
// Omit code, paths, long tokens and common secret assignments. Tool calls,
// filenames, approval previews and background output never enter this path.
var omitSnippet = regexp.MustCompile(`(?i)\x60|[\\/$<>|]|^[>#]?\s*(?:powershell|cmd|pwsh|bash|sh|git|npm|python|curl)\b|[a-z0-9_-]{24}|\b(?:bearer|password|authorization|token|secret|api[_ -]?key)\b|[\p{Cf}]`)

func activityPreview(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if line == "" || omitSnippet.MatchString(line) {
		return ""
	}
	return FallbackTitle(line)
}

// An accepted input and a final reply can first appear in a single
// observation after a disconnect. Preserve their order and both transitions.
func (r *turnRecord) noteTransitions(previous Turn, reply string) {
	if r.Turn.Delivery != "accepted" {
		return
	}
	localDelegation := r.Source == "" && r.DelegationDepth != 0
	if previous.Delivery != "accepted" {
		r.notices = append(r.notices, store.ChatEvent{
			Kind: "user", Preview: r.userPreview, Local: r.Source != "", Peer: r.Source == "" && !localDelegation,
		})
		r.userPreview = ""
	}
	final := func(t Turn) bool {
		return t.Delivery == "accepted" && t.Run == "completed" && t.Persistence == "saved"
	}
	if final(r.Turn) && !final(previous) {
		r.notices = append(r.notices, store.ChatEvent{
			Kind: "assistant", Preview: activityPreview(reply), Local: !localDelegation, Peer: !localDelegation,
		})
	}
}

func (c catalog) saveObservedTurn(record *turnRecord) error {
	db, ok := c.store.(*store.Store)
	if len(record.notices) == 0 || !ok {
		return c.saveTurn(*record)
	}
	record.restoreAuthor()
	roleID := record.Target.Role
	if roleID == "" {
		roleID = record.Binding.Role
	}
	if roleID == "" {
		roleID = DefaultRole
	}
	if err := db.SaveChatTurn(record.Turn.Operation, record.Turn.Conversation, roleID, record, record.notices); err != nil {
		return err
	}
	record.notices = nil
	c.people.remember(record.Turn)
	return nil
}

func (c catalog) readActivities(source string, ids []string) (map[string]store.ChatActivity, error) {
	if db, ok := c.store.(interface {
		ChatActivities(string, []string) (map[string]store.ChatActivity, error)
	}); ok {
		return db.ChatActivities(source, ids)
	}
	return nil, nil
}

func showActivity(conv *Conversation, a store.ChatActivity) {
	conv.LastActivityAt, conv.ActivitySeq = a.At, a.Seq
	conv.ActivityKind, conv.Preview = a.Kind, a.Preview
	conv.Unread = a.Unread
}

func lastActivity(conv Conversation) time.Time {
	if conv.LastActivityAt.IsZero() {
		return conv.UpdatedAt
	}
	return conv.LastActivityAt
}

// Neither action touches the runtime or selection. Polling, including an
// automation read of the original chat, never advances a human read position.
func (s *Service) readAttention(r Request) (Response, error) {
	resp := Response{Target: r.Target}
	if resp.Target.Node == "" {
		resp.Target = s.Target()
	}
	db, ok := s.catalog.store.(*store.Store)
	if !ok {
		return resp, FailKey("unavailable", "err.conv.wire.unavailable")
	}
	if r.Action == "mark_read" {
		roleID := r.Target.Role
		if roleID == "" {
			roleID = DefaultRole
		}
		err := db.MarkChatRead(r.Source, roleID, r.Conversation, r.ActivitySeq)
		if errors.Is(err, store.ErrNotFound) {
			return resp, FailKey("not_found", "err.conv.not_found")
		}
		return resp, err
	}
	count, latest, err := db.ChatInbox(r.Source, r.Target.Role)
	if err != nil {
		return resp, err
	}
	resp.Inbox = &wire.Inbox{UnreadCount: count}
	if count > 0 {
		latestRole := latest.RoleID
		if latestRole == "" {
			latestRole = DefaultRole
		}
		resp.Inbox.Latest = &Conversation{
			ID: latest.ID, Target: Target{Node: s.Target().Node, Role: latestRole}, Unread: true, LastActivityAt: latest.At,
			ActivitySeq: latest.Seq, ActivityKind: latest.Kind,
		}
	}
	return resp, nil
}
