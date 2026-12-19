package conversation

import (
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
)

// Only the authenticated source determines the sending node. A human typing
// on A is not the assistant running on A. Neither is an OpenClaw role string.
func turnAuthor(target Target, source, sourceRole string, depth uint8, automated bool) Author {
	a := Author{AuthorNode: target.Node, AuthorKind: "user"}
	if source != "" {
		a.AuthorNode, _, _ = strings.Cut(source, ".")
	}
	switch {
	case depth != 0:
		role := sourceRole
		if role == "" {
			role = DefaultRole
		}
		a.AuthorKind, a.AuthorRole = "agent", role
	case automated:
		a.AuthorKind = "automation"
	}
	return a
}

func (record *turnRecord) restoreAuthor() {
	if record.Turn.AuthorKind == "" {
		record.Turn.Author = turnAuthor(record.Target, record.Source, record.SourceRole, record.DelegationDepth, false)
		// Older turns authenticate the originating node but do not tell
		// us whether a person or an automation client submitted the input.
		if record.DelegationDepth == 0 {
			record.Turn.AuthorKind = "unknown"
		}
	}
}

// Rebuild this projection from the same durable turn records already read for
// recovery. Never scan the whole turn log when polling a history page.
type participants struct {
	mu        sync.RWMutex
	byTurn    map[messageKey]Author
	byMessage map[messageKey]Author
	first     map[string]firstAuthor
}

type messageKey struct{ conversation, id string }
type firstAuthor struct {
	at   time.Time
	kind string
}

func (p *participants) remember(t Turn) {
	if t.ID == "" || t.AuthorKind == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byTurn == nil {
		p.byTurn = make(map[messageKey]Author)
		p.byMessage = make(map[messageKey]Author)
		p.first = make(map[string]firstAuthor)
	}
	p.byTurn[messageKey{t.Conversation, t.ID}] = t.Author
	if t.UserMessage != "" {
		p.byMessage[messageKey{t.Conversation, t.UserMessage}] = t.Author
	}
	if first, found := p.first[t.Conversation]; !found || t.StartedAt.Before(first.at) {
		p.first[t.Conversation] = firstAuthor{t.StartedAt, t.AuthorKind}
	}
}

func (p *participants) annotate(id string, target Target, m *Message) {
	switch m.Role {
	case "assistant":
		m.Author = Author{AuthorKind: "assistant", AuthorNode: target.Node, AuthorRole: target.Role}
	case "user":
		p.mu.RLock()
		a, ok := p.byTurn[messageKey{id, m.Turn}]
		if !ok {
			a, ok = p.byMessage[messageKey{id, m.ID}]
		}
		p.mu.RUnlock()
		if !ok {
			a = Author{AuthorKind: "unknown"}
		}
		m.Author = a
	}
}

// peer names and grants change independently of the conversation. Project
// them on read only. An old pairing never inherits the replacement's grants.
type originView struct {
	owners      map[string]string
	peers       map[string]model.Peer
	delegations map[string]delegationRelation
}

func (c catalog) listOrigins(ids []string) (originView, error) {
	view := originView{peers: make(map[string]model.Peer)}
	var err error
	view.delegations, err = c.listDelegations(ids)
	if err != nil {
		return view, err
	}
	records, ok := c.store.(interface {
		ChatOwners([]string) (map[string]string, error)
	})
	if !ok {
		return view, nil
	}
	view.owners, err = records.ChatOwners(ids)
	if err != nil || len(view.owners) == 0 {
		return view, err
	}
	var peers []model.Peer
	if err = c.store.List("peer", &peers); err != nil {
		return view, err
	}
	for _, peer := range peers {
		view.peers[peer.ID] = peer
	}
	return view, nil
}

func (c catalog) project(conv *Conversation, source string, peer model.Peer, rel *delegationRelation) {
	c.people.mu.RLock()
	conv.SourceKind = c.people.first[conv.ID].kind
	c.people.mu.RUnlock()
	if conv.Target.Role != "" {
		conv.RoleArchived = c.roleState(conv.Target.Role).Archived
	}
	if source != "" {
		node, pair, ok := strings.Cut(source, ".")
		conv.Shared, conv.SourceNode = true, node
		// Disabling chat is reversible within a membership. Leaving or
		// rejoining permanently retires the original relationship.
		conv.PastMembership = !ok || pair == "" || node != peer.ID || peer.PairID != pair || peer.Revoked
		conv.AccessClosed = conv.PastMembership || !peer.Chat
		if node == peer.ID {
			conv.SourceName = peer.Name
		}
		if conv.SourceKind == "agent" {
			conv.Delegated = true
			conv.SourceRole = DefaultRole
		}
	}
	if rel != nil {
		conv.Delegated = true
		if conv.SourceKind == "" {
			conv.SourceKind = "agent"
		}
		conv.SourceNode = rel.SourceNode
		conv.SourceRole = rel.SourceRole
	}
}

func (c catalog) projectList(conv *Conversation, view originView) {
	source := view.owners[conv.ID]
	node, _, _ := strings.Cut(source, ".")
	var rel *delegationRelation
	if r, ok := view.delegations[conv.ID]; ok {
		rel = &r
	}
	c.project(conv, source, view.peers[node], rel)
}

func (c catalog) projectOne(conv *Conversation) error {
	var rel *delegationRelation
	if r, ok, err := c.delegation(conv.ID); err != nil {
		return err
	} else if ok {
		rel = &r
	}
	var source string
	if err := c.store.Get("chat-peer-owner", conv.ID, &source); err != nil {
		if isMissing(err) {
			c.project(conv, "", model.Peer{}, rel)
			return nil
		}
		return err
	}
	node, _, _ := strings.Cut(source, ".")
	var peer model.Peer
	if err := c.store.Get("peer", node, &peer); err != nil && !isMissing(err) {
		return err
	}
	c.project(conv, source, peer, rel)
	return nil
}

func matchesRelation(conv Conversation, node, membership string) bool {
	if membership != "" && conv.PastMembership != (membership == "former") {
		return false
	}
	return node == "" || !conv.Shared && conv.Target.Node == node || conv.Shared && conv.SourceNode == node
}

func (c catalog) checkJoin(r Request) error {
	if r.Source != "" {
		if r.JoinShared {
			return FailKey("forbidden", "err.peer.chat_denied")
		}
		return nil
	}
	conv := Conversation{ID: r.Conversation}
	if err := c.projectOne(&conv); err != nil {
		return err
	}
	if conv.AccessClosed || conv.Shared != r.JoinShared {
		return FailKey("forbidden", "err.conv.shared_join")
	}
	return nil
}

func (c catalog) annotateReply(r Request, response *Response) error {
	if conv := response.Conversation; conv != nil && conv.ID != "" {
		if err := c.projectOne(conv); err != nil {
			response.Conversation, response.Page = nil, nil
			return err
		}
	}
	target := c.target
	if response.Conversation != nil && response.Conversation.Target.Node != "" {
		target = response.Conversation.Target
	} else if r.Target.Node != "" && r.Target.Role != "" {
		target = r.Target
	}
	if page := response.Page; page != nil {
		// Some runtimes reuse their history slice for the same cursor.
		page.Messages = append([]Message{}, page.Messages...)
		for i := range page.Messages {
			c.people.annotate(r.Conversation, target, &page.Messages[i])
		}
	}
	if response.Live != nil {
		c.people.annotate(r.Conversation, target, response.Live)
	}
	if item := response.QueueItem; item != nil && item.Turn != nil {
		item.Author = item.Turn.Author
	}
	return nil
}
