package peer

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

func conflict() error { return i18n.Err("err.peer.group_conflict") }

func validGroupName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= 80
}

func deriveRelationID(group, a, b string) string {
	return model.Hash([3]string{group, min(a, b), max(a, b)})
}

func newer(a, b model.GroupMember) bool {
	if a.Generation != b.Generation {
		return a.Generation > b.Generation
	}
	if a.Status != b.Status {
		return a.Status == model.Removed
	}
	return cmp.Or(cmp.Compare(a.JoinID, b.JoinID), cmp.Compare(a.MetaSeq, b.MetaSeq),
		cmp.Compare(a.Name, b.Name), cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Certificate, b.Certificate)) > 0
}

func merge(g *model.GroupState, other model.GroupState) {
	if g.ID != other.ID {
		return
	}
	if cmp.Or(cmp.Compare(other.NameSeq, g.NameSeq), cmp.Compare(other.NameUpdatedBy, g.NameUpdatedBy), cmp.Compare(other.Name, g.Name)) > 0 {
		g.Name, g.NameSeq, g.NameUpdatedBy = other.Name, other.NameSeq, other.NameUpdatedBy
	}
	for id, v := range other.Members {
		if newer(v, g.Members[id]) {
			g.Members[id] = v
		}
	}
}

func project(group string, self, v model.GroupMember, old model.Peer) model.Peer {
	if self.Status != model.Active || v.Status != model.Active {
		if old.ID != "" && !old.Revoked {
			old.Chat, old.Execute, old.Approve, old.Revoked = false, false, false, true
			old.Revision, old.ExecuteGrant = model.ID(), model.ID()
		}
		return old
	}
	relation := deriveRelationID(group, self.JoinID, v.JoinID)
	if old.Revoked || old.PairID != relation {
		old = model.Peer{GroupID: group, PairID: relation, ID: v.NodeID, Certificate: v.Certificate,
			Chat: true, Revision: model.ID(), ExecuteGrant: model.ID()}
	}
	old.Name, old.Endpoint = v.Name, v.Endpoint
	return old
}

func (m *Manager) group() (model.GroupState, error) {
	var g model.GroupState
	err := m.Store.Get(store.BucketGroup, "current", &g)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return g, err
}

func (m *Manager) lastGeneration() (uint64, error) {
	var seq model.GroupSequence
	err := m.Store.Get(store.BucketGroupSeq, "self", &seq)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return seq.LastGeneration, err
}

func (m *Manager) changed() {
	if m.OnChange != nil {
		m.OnChange()
	}
}

func (m *Manager) invalidate(p model.Peer) {
	m.chat.mu.Lock()
	if c := m.chat.clients[p.ID]; c != nil && c.key[0] == p.PairID {
		m.chat.forget(p.ID)
	}
	m.chat.mu.Unlock()
	if m.OnAccess != nil {
		m.OnAccess(p, Access{})
	}
}

func sendGroupNotice(send func(context.Context)) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	send(ctx)
}

// update is the only group writer. Each call owns its decoded snapshot.
// Keep the pre-change targets even if the change removes us or a recipient.
func (m *Manager) update(push bool, change func(*model.GroupState) error) (model.GroupState, error) {
	m.groupMu.Lock()
	m.expireLocked()
	g, err := m.group()
	if err != nil {
		m.groupMu.Unlock()
		return g, err
	}
	before := g
	before.Members = maps.Clone(g.Members)
	cfg := m.Config.Get()
	id := cfg.NodeID
	if err = change(&g); err != nil {
		m.groupMu.Unlock()
		return g, err
	}
	self := g.Members[id]
	if (self.Status == model.Active || push && before.Members[id].Status == model.Active) && (cfg.Name != self.Name || cfg.Endpoint != "" && cfg.Endpoint != self.Endpoint) {
		self.Name = cfg.Name
		if cfg.Endpoint != "" {
			self.Endpoint = cfg.Endpoint
		}
		self.MetaSeq++
		g.Members[id] = self
	}
	if before.ID == g.ID && before.Name == g.Name && before.NameSeq == g.NameSeq &&
		before.NameUpdatedBy == g.NameUpdatedBy && maps.Equal(before.Members, g.Members) {
		m.groupMu.Unlock()
		return g, nil
	}
	invalid, err := m.Store.SaveGroupAndPeers(g, id, func(old model.Peer, v model.GroupMember) model.Peer {
		return project(g.ID, self, v, old)
	})
	if err == nil {
		m.joins.out = nil
		m.joins.rejected = false
		if self.Status == model.Removed {
			m.joins = joinState{}
		}
		for key, p := range m.joins.pending {
			v := g.Members[p.NodeID]
			if v.Status == model.Active && v.JoinID != before.Members[p.NodeID].JoinID {
				delete(m.joins.pending, key)
			}
		}
	}
	m.groupMu.Unlock()
	if err != nil {
		return g, err
	}
	for _, p := range invalid {
		m.invalidate(p)
	}
	m.changed()
	if push && cfg.Endpoint != "" && (m.Ready == nil || m.Ready()) {
		go sendGroupNotice(func(ctx context.Context) { m.exchange(ctx, g, before.Members, false) })
	}
	return g, nil
}

func (m *Manager) Create(name string) error {
	name = strings.TrimSpace(name)
	_, err := m.update(false, func(g *model.GroupState) error {
		c := m.Config.Get()
		if !validGroupName(name) {
			return i18n.Err("err.peer.group_name")
		}
		if g.ID != "" || m.joins.out != nil || c.Endpoint == "" {
			return conflict()
		}
		last, err := m.lastGeneration()
		if err != nil {
			return err
		}
		if last+1 == 0 {
			return conflict()
		}
		*g = model.GroupState{ID: "grp_" + model.Digest([]byte(model.ID()))[:16], Name: name, NameSeq: 1, NameUpdatedBy: c.NodeID,
			Members: map[string]model.GroupMember{c.NodeID: {NodeID: c.NodeID, Name: c.Name, Endpoint: c.Endpoint, Certificate: m.Certificate,
				JoinID: model.ID(), Generation: last + 1, Status: model.Active, MetaSeq: 1}}}
		return nil
	})
	return err
}

func (m *Manager) Rename(group, name string) error {
	name = strings.TrimSpace(name)
	_, err := m.update(true, func(g *model.GroupState) error {
		if !validGroupName(name) {
			return i18n.Err("err.peer.group_name")
		}
		if g.ID == "" || g.ID != group || g.NameSeq+1 == 0 {
			return conflict()
		}
		g.Name, g.NameUpdatedBy = name, m.Config.Get().NodeID
		g.NameSeq++
		return nil
	})
	return err
}

// Remove uses the revision shown when the user selected the member.
// An empty target means the caller is leaving.
func (m *Manager) Remove(group, target, revision string) error {
	_, err := m.update(true, func(g *model.GroupState) error {
		if g.ID == "" || g.ID != group {
			return conflict()
		}
		if target == "" {
			target = m.Config.Get().NodeID
		} else {
			p, e := m.Get(target)
			if e != nil || p.Revoked || p.Revision != revision {
				return conflict()
			}
		}
		v := g.Members[target]
		if v.Status != model.Active {
			return conflict()
		}
		v.Status = model.Removed
		g.Members[target] = v
		return nil
	})
	return err
}
