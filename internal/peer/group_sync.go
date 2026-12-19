package peer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
)

type Gone struct {
	Code       string `json:"code"`
	GroupID    string `json:"group_id"`
	NodeID     string `json:"node_id"`
	Generation uint64 `json:"generation,omitempty"`
}

func (g *Gone) Error() string { return g.Code }

func unauthorized() error { return i18n.Err("err.peer.invalid_node_identity") }

func validSnapshot(g model.GroupState, loopback bool) bool {
	if g.ID == "" || !validGroupName(g.Name) || g.NameSeq == 0 || g.NameUpdatedBy == "" {
		return false
	}
	for id, v := range g.Members {
		if id == "" || id != v.NodeID || v.Certificate == "" || v.JoinID == "" || v.Generation == 0 || v.MetaSeq == 0 ||
			v.Status != model.Active && v.Status != model.Removed || endpoint(v.Endpoint) != nil || !loopback && network.LoopbackEndpoint(v.Endpoint) {
			return false
		}
	}
	return true
}

// Called under groupMu against exactly the snapshot that will be merged.
// A known member may have rejoined while we were offline, so no PairID gate.
func AuthenticateGroupSync(g, in model.GroupState, self string, client model.Peer, group string, gen uint64, sourceOK bool) error {
	if group == "" || gen == 0 || client.ID == "" || client.Certificate == "" || client.ID == self {
		return unauthorized()
	}
	if g.ID != group {
		return &Gone{Code: "left_group", GroupID: group, NodeID: self}
	}
	known, ok := g.Members[client.ID]
	if ok {
		if known.Certificate != client.Certificate {
			return unauthorized()
		}
		if known.Status == model.Removed && gen <= known.Generation {
			return &Gone{Code: "member_removed", GroupID: group, NodeID: client.ID, Generation: known.Generation}
		}
	}
	sender := in.Members[client.ID]
	if in.ID != group || sender.Generation != gen || sender.Certificate != client.Certificate {
		return unauthorized()
	}
	if !ok {
		me, proof := g.Members[self], in.Members[self]
		if !sourceOK || sender.Status != model.Active || proof.NodeID != self || proof.JoinID != me.JoinID || proof.Certificate != me.Certificate {
			return unauthorized()
		}
	}
	return nil
}

func (m *Manager) ReceiveSync(client model.Peer, group string, gen uint64, sourceOK, loopback bool, in model.GroupState) (model.GroupState, error) {
	return m.update(false, func(g *model.GroupState) error {
		if err := AuthenticateGroupSync(*g, in, m.Config.Get().NodeID, client, group, gen, sourceOK); err != nil {
			return err
		}
		if !validSnapshot(in, loopback) {
			return unauthorized()
		}
		merge(g, in)
		return nil
	})
}

func (m *Manager) applyReply(sent model.GroupState, target model.GroupMember, reply model.GroupState, gone *Gone) error {
	_, err := m.update(false, func(g *model.GroupState) error {
		id := m.Config.Get().NodeID
		me, other := g.Members[id], g.Members[target.NodeID]
		if g.ID != sent.ID || me.Generation != sent.Members[id].Generation || me.JoinID != sent.Members[id].JoinID ||
			other.Generation != target.Generation || other.JoinID != target.JoinID || other.Status != model.Active {
			return conflict()
		}
		if gone == nil {
			if reply.ID != g.ID || !validSnapshot(reply, network.LoopbackEndpoint(target.Endpoint)) {
				return unauthorized()
			}
			merge(g, reply)
			return nil
		}
		if gone.GroupID != g.ID {
			return unauthorized()
		}
		switch {
		case gone.Code == "left_group" && gone.NodeID == other.NodeID:
			other.Status = model.Removed
			g.Members[other.NodeID] = other
		case gone.Code == "member_removed" && gone.NodeID == id && gone.Generation >= me.Generation:
			me.Status = model.Removed
			g.Members[id] = me
		default:
			return unauthorized()
		}
		return nil
	})
	return err
}

func (m *Manager) groupRequest(ctx context.Context, method, url string, input any) (*http.Request, error) {
	endpoint := m.Config.Get().Endpoint
	if endpoint == "" {
		return nil, i18n.Err("err.app.peer_listen_disabled")
	}
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Asterhand-Endpoint", endpoint)
	return req, nil
}

func (m *Manager) syncOne(ctx context.Context, g model.GroupState, target model.GroupMember) error {
	cfg := m.Config.Get()
	if !network.AllowsCandidate(ctx, cfg.PeerListen, target.Endpoint) {
		return unauthorized()
	}
	c, err := m.client(memberPeer(target))
	if err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	req, err := m.groupRequest(ctx, "POST", target.Endpoint+"/v4/group/sync", g)
	if err != nil {
		return err
	}
	req.Header.Set("X-Asterhand-Group", g.ID)
	req.Header.Set("X-Asterhand-Generation", strconv.FormatUint(g.Members[cfg.NodeID].Generation, 10))
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	d := json.NewDecoder(io.LimitReader(res.Body, 2<<20))
	var reply model.GroupState
	switch res.StatusCode {
	case 410:
		var gone Gone
		if err = d.Decode(&gone); err != nil {
			return err
		}
		return m.applyReply(g, target, reply, &gone)
	case 200:
		if err = d.Decode(&reply); err != nil {
			return err
		}
		return m.applyReply(g, target, reply, nil)
	}
	return unauthorized()
}

func memberPeer(v model.GroupMember) model.Peer {
	return model.Peer{ID: v.NodeID, Name: v.Name, Endpoint: v.Endpoint, Certificate: v.Certificate}
}

func parallel[T any](items []T, run func(T)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	for _, item := range items {
		slots <- struct{}{}
		wg.Go(func() { defer func() { <-slots }(); run(item) })
	}
	wg.Wait()
}

func (m *Manager) exchange(ctx context.Context, g model.GroupState, targets map[string]model.GroupMember, refresh bool) {
	var list []model.GroupMember
	for id, v := range targets {
		if id != m.Config.Get().NodeID && v.Status == model.Active {
			list = append(list, v)
		}
	}
	parallel(list, func(v model.GroupMember) {
		if m.syncOne(ctx, g, v) == nil && refresh {
			_, _ = m.Refresh(ctx, v.NodeID)
		}
	})
}

func (m *Manager) Sync(ctx context.Context) {
	g, err := m.update(false, func(*model.GroupState) error { return nil })
	if err == nil && g.ID != "" {
		m.exchange(ctx, g, g.Members, true)
	}
}
