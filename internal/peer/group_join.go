package peer

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"sync/atomic"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
)

const joinTTL = 5 * time.Minute

type JoinMessage struct {
	RequestID      string            `json:"request_id"`
	GroupID        string            `json:"group_id"`
	NodeID         string            `json:"node_id"`
	Name           string            `json:"name,omitempty"`
	LastGeneration uint64            `json:"last_generation,omitempty"`
	Snapshot       *model.GroupState `json:"snapshot,omitempty"`
}

type outgoing struct {
	discovery
	message JoinMessage
	expires time.Time
}

type pending struct {
	model.JoinRequestView
	client   model.Peer
	group    string
	last     uint64
	assigned model.GroupMember
}

type joinState struct {
	discovered map[string]discovery
	out        *outgoing
	pending    map[string]*pending
	rejected   bool
}

type GroupView struct {
	State     string                  `json:"state"`
	GroupID   string                  `json:"group_id,omitempty"`
	Name      string                  `json:"name,omitempty"`
	RequestID string                  `json:"request_id,omitempty"`
	ExpiresAt *time.Time              `json:"expires_at,omitempty"`
	Rejected  bool                    `json:"rejected,omitempty"`
	Pending   []model.JoinRequestView `json:"pending_requests"`
}

func (m *Manager) expireLocked() {
	now := time.Now()
	if out := m.joins.out; out != nil && !now.Before(out.expires) {
		m.joins.out = nil
	}
	for key, v := range m.joins.pending {
		if !now.Before(v.ExpiresAt) {
			delete(m.joins.pending, key)
		}
	}
}

func (m *Manager) View() (GroupView, error) {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()
	m.expireLocked()
	g, err := m.group()
	v := GroupView{State: "ungrouped", Rejected: m.joins.rejected, Pending: []model.JoinRequestView{}}
	if g.ID != "" {
		v.State, v.GroupID, v.Name = "grouped", g.ID, g.Name
		for _, p := range m.joins.pending {
			v.Pending = append(v.Pending, p.JoinRequestView)
		}
		slices.SortFunc(v.Pending, func(a, b model.JoinRequestView) int {
			return cmp.Or(a.ExpiresAt.Compare(b.ExpiresAt), cmp.Compare(a.RequestID, b.RequestID))
		})
	} else if o := m.joins.out; o != nil {
		v.State, v.GroupID, v.Name, v.RequestID, v.ExpiresAt = "joining", o.GroupID, o.Name, o.message.RequestID, &o.expires
	}
	return v, err
}

func (m *Manager) begin(group string) (*outgoing, error) {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()
	m.expireLocked()
	g, err := m.group()
	if err != nil {
		return nil, err
	}
	d, ok := m.joins.discovered[group]
	if !ok || m.joins.out != nil || g.ID != "" {
		return nil, conflict()
	}
	last, err := m.lastGeneration()
	if err != nil {
		return nil, err
	}
	c := m.Config.Get()
	msg := JoinMessage{RequestID: model.ID(), GroupID: group, NodeID: c.NodeID, Name: c.Name, LastGeneration: last}
	out := &outgoing{d, msg, time.Now().Add(joinTTL)}
	m.joins.out, m.joins.rejected = out, false
	return out, nil
}

func (m *Manager) Join(ctx context.Context, group string) error {
	out, err := m.begin(group)
	if err != nil {
		return err
	}
	m.changed()
	var accepted atomic.Bool
	parallel(out.targets, func(p model.Peer) {
		if _, e := m.sendJoin(ctx, p, "request", out.message); e == nil {
			accepted.Store(true)
		}
	})
	m.groupMu.Lock()
	stale := m.joins.out != out
	// A commit can finish before a slower member answers the original request.
	g, _ := m.group()
	joined := g.ID == out.GroupID
	if !stale && !accepted.Load() {
		m.joins.out = nil
		err = i18n.Err("err.peer.group_unreachable")
	}
	m.groupMu.Unlock()
	if !joined && (stale || !accepted.Load()) {
		go m.broadcastCancel(out)
	}
	m.changed()
	return err
}

func (m *Manager) broadcastCancel(out *outgoing) {
	sendGroupNotice(func(ctx context.Context) {
		parallel(out.targets, func(p model.Peer) { _, _ = m.sendJoin(ctx, p, "cancel", out.message) })
	})
}

func (m *Manager) CancelJoin(reset bool) {
	m.groupMu.Lock()
	out := m.joins.out
	m.joins.out = nil
	if reset {
		m.joins = joinState{}
	}
	m.groupMu.Unlock()
	if out != nil {
		go m.broadcastCancel(out)
	}
	m.changed()
}

func (m *Manager) ReceiveJoin(client model.Peer, action string, msg JoinMessage, loopback bool) error {
	if msg.RequestID == "" || msg.NodeID != client.ID || msg.GroupID == "" || client.ID == m.Config.Get().NodeID {
		return unauthorized()
	}
	if action == "commit" {
		return m.commit(client, msg, loopback)
	}
	m.groupMu.Lock()
	m.expireLocked()
	var cancel *outgoing
	var err error
	switch action {
	case "request":
		err = m.enqueue(client, msg)
	case "cancel":
		p := m.joins.pending[msg.RequestID]
		if p != nil && p.client.Certificate == client.Certificate && p.group == msg.GroupID {
			delete(m.joins.pending, msg.RequestID)
		}
	case "reject":
		if m.matchesLocked(client, msg) {
			cancel = m.joins.out
			m.joins.out = nil
			m.joins.rejected = true
		} else {
			err = conflict()
		}
	default:
		err = conflict()
	}
	m.groupMu.Unlock()
	if cancel != nil {
		go m.broadcastCancel(cancel)
	}
	if err == nil {
		m.changed()
	}
	return err
}

func (m *Manager) enqueue(client model.Peer, msg JoinMessage) error {
	g, err := m.group()
	if err != nil {
		return err
	}
	if g.ID != msg.GroupID || msg.Name == "" || m.Config.Get().Endpoint == "" {
		return conflict()
	}
	if v, ok := g.Members[client.ID]; ok && v.Generation > msg.LastGeneration {
		return nil
	}
	if m.joins.pending == nil {
		m.joins.pending = map[string]*pending{}
	}
	for k, p := range m.joins.pending {
		if p.NodeID == client.ID {
			if k == msg.RequestID && p.client.Certificate == client.Certificate {
				return nil
			}
			delete(m.joins.pending, k)
		}
	}
	if len(m.joins.pending) >= 16 || m.joins.pending[msg.RequestID] != nil {
		return conflict()
	}
	view := model.JoinRequestView{RequestID: msg.RequestID, NodeID: client.ID, Name: msg.Name, Endpoint: client.Endpoint, ExpiresAt: time.Now().Add(joinTTL)}
	m.joins.pending[msg.RequestID] = &pending{JoinRequestView: view, client: client, last: msg.LastGeneration, group: g.ID}
	return nil
}

func (m *Manager) matchesLocked(client model.Peer, msg JoinMessage) bool {
	o := m.joins.out
	return o != nil && o.message.RequestID == msg.RequestID && o.GroupID == msg.GroupID && slices.ContainsFunc(o.targets, func(p model.Peer) bool {
		return p.ID == client.ID && p.Certificate == client.Certificate
	})
}

func (m *Manager) commit(client model.Peer, msg JoinMessage, loopback bool) error {
	candidate := msg.Snapshot
	if candidate == nil || candidate.ID != msg.GroupID || !validSnapshot(*candidate, loopback) {
		return unauthorized()
	}
	approver := candidate.Members[client.ID]
	if approver.Status != model.Active || approver.Certificate != client.Certificate {
		return unauthorized()
	}
	_, err := m.update(false, func(g *model.GroupState) error {
		id := m.Config.Get().NodeID
		me := candidate.Members[id]
		if me.Status != model.Active || me.Certificate != m.Certificate {
			return unauthorized()
		}
		if g.ID == candidate.ID && g.Members[id].JoinID == me.JoinID {
			return nil
		}
		if g.ID != "" || !m.matchesLocked(client, msg) || me.Generation <= m.joins.out.message.LastGeneration {
			return conflict()
		}
		*g = *candidate
		return nil
	})
	return err
}

func (m *Manager) prepare(id string, reject bool) (pending, JoinMessage, error) {
	// Refresh local metadata before building a commit snapshot.
	_, err := m.update(false, func(*model.GroupState) error { return nil })
	if err != nil {
		return pending{}, JoinMessage{}, err
	}
	m.groupMu.Lock()
	defer m.groupMu.Unlock()
	m.expireLocked()
	g, err := m.group()
	if err != nil {
		return pending{}, JoinMessage{}, err
	}
	p := m.joins.pending[id]
	if p == nil || p.group != g.ID {
		return pending{}, JoinMessage{}, conflict()
	}
	msg := JoinMessage{RequestID: id, GroupID: g.ID, NodeID: m.Config.Get().NodeID}
	if reject {
		delete(m.joins.pending, id)
		return *p, msg, nil
	}
	if p.assigned.JoinID == "" {
		next := max(p.last, g.Members[p.NodeID].Generation) + 1
		if next == 0 {
			return pending{}, JoinMessage{}, conflict()
		}
		p.assigned = model.GroupMember{NodeID: p.NodeID, Name: p.Name, Endpoint: p.client.Endpoint, Certificate: p.client.Certificate,
			Generation: next, JoinID: model.ID(), Status: model.Active, MetaSeq: 1}
	}
	g.Members = maps.Clone(g.Members)
	g.Members[p.NodeID] = p.assigned
	msg.Snapshot = &g
	return *p, msg, nil
}

func (m *Manager) Decide(ctx context.Context, id string, reject bool) error {
	p, msg, err := m.prepare(id, reject)
	if err != nil {
		return err
	}
	if reject {
		m.changed()
		go sendGroupNotice(func(ctx context.Context) { _, _ = m.sendJoin(ctx, p.client, "reject", msg) })
		return nil
	}
	status, err := m.sendJoin(ctx, p.client, "commit", msg)
	if status == 409 {
		m.groupMu.Lock()
		delete(m.joins.pending, id)
		m.groupMu.Unlock()
		m.changed()
		return conflict()
	}
	if err != nil {
		return i18n.Err("err.peer.group_unknown")
	}
	_, err = m.update(true, func(g *model.GroupState) error {
		if g.ID != p.group {
			return conflict()
		}
		// The applicant committed this assignment before the acknowledgement.
		// Our pending entry may have expired during the round trip.
		delete(m.joins.pending, id)
		if newer(p.assigned, g.Members[p.NodeID]) {
			g.Members[p.NodeID] = p.assigned
		}
		return nil
	})
	return err
}
