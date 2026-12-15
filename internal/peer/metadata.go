package peer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/store"
)

const ProtocolVersion = 2

// Info is the entire public response to an authenticated metadata check.
// These grants describe the remote node's policy toward us, never ours toward it.
type Info struct {
	NodeID   string `json:"node_id"`
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Protocol int    `json:"protocol"`
	Chat     bool   `json:"allow_chat"`
	Execute  bool   `json:"allow_execute"`
}

type Observation struct {
	Info    Info   `json:"info"`
	Checked string `json:"checked"`
}

type pairedObservation struct {
	PairID string `json:"pair_id"`
	Observation
}

type refreshCall struct {
	done        chan struct{}
	observation Observation
	err         error
}

type refreshGroup struct {
	mu      sync.Mutex
	ongoing map[[4]string]*refreshCall
}

func (g *refreshGroup) join(ctx context.Context, key [4]string, run func() (Observation, error)) (Observation, error) {
	g.mu.Lock()
	if other := g.ongoing[key]; other != nil {
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return Observation{}, ctx.Err()
		case <-other.done:
			return other.observation, other.err
		}
	}
	if g.ongoing == nil {
		g.ongoing = make(map[[4]string]*refreshCall)
	}
	call := &refreshCall{done: make(chan struct{})}
	g.ongoing[key] = call
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.ongoing, key)
		close(call.done)
		g.mu.Unlock()
	}()
	call.observation, call.err = run()
	return call.observation, call.err
}

func (m *Manager) CachedInfo(p model.Peer) (Observation, bool) {
	var cached pairedObservation
	if p.Revoked || p.PairID == "" || m.Store.Get("peer-info", p.ID, &cached) != nil {
		return Observation{}, false
	}
	if cached.PairID != p.PairID || cached.Info.NodeID != p.ID || cached.Info.Protocol != ProtocolVersion {
		return Observation{}, false
	}
	return cached.Observation, true
}

// Refresh verifies both identity and the advertised destination before replacing
// metadata. Remote observations cannot alter local credentials, trust or grants.
func (m *Manager) Refresh(ctx context.Context, id, address string) (Observation, error) {
	if m.Config.Get().PeerListen == "" {
		return Observation{}, i18n.Err("err.app.peer_listen_disabled")
	}
	p, err := m.Get(id)
	if err != nil {
		return Observation{}, err
	}
	if p.Revoked {
		return Observation{}, i18n.Err("err.app.peer_revoked")
	}
	candidate := p
	if address != "" {
		candidate.Endpoint = strings.TrimRight(address, "/")
	}
	key := [4]string{p.ID, p.PairID, p.Endpoint, candidate.Endpoint}
	return m.refresh.join(ctx, key, func() (Observation, error) {
		return m.verifyUpdate(ctx, p, candidate)
	})
}
func (m *Manager) verifyUpdate(ctx context.Context, p, candidate model.Peer) (Observation, error) {
	listener := m.Config.Get().PeerListen
	if !network.AllowsCandidate(ctx, listener, candidate.Endpoint) {
		return Observation{}, i18n.Err("err.peer.invalid_node_identity")
	}
	info, err := m.observe(ctx, candidate, p.Endpoint)
	if err != nil {
		return Observation{}, err
	}
	advertised := strings.TrimRight(info.Endpoint, "/")
	if advertised != strings.TrimRight(candidate.Endpoint, "/") {
		if !network.AllowsCandidate(ctx, listener, advertised) {
			return Observation{}, i18n.Err("err.peer.invalid_node_identity")
		}
		candidate.Endpoint = advertised
		info, err = m.observe(ctx, candidate, p.Endpoint)
		if err != nil {
			return Observation{}, err
		}
		if strings.TrimRight(info.Endpoint, "/") != advertised {
			return Observation{}, i18n.Err("err.peer.address_changed_during_verify")
		}
	}
	name := info.Name
	if m.Config.Get().PeerListen != listener {
		return Observation{}, i18n.Err("err.peer.identity_changed")
	}
	err = m.Store.Modify("peer", p.ID, func(raw []byte) (any, error) {
		var current model.Peer
		if err := json.Unmarshal(raw, &current); err != nil {
			return nil, err
		}
		if current.Revoked || current.PairID != p.PairID || current.Certificate != p.Certificate || current.InboundHash != p.InboundHash {
			return nil, i18n.Err("err.peer.identity_changed")
		}
		if current.Endpoint != p.Endpoint && current.Endpoint != advertised {
			return nil, i18n.Err("err.peer.address_changed_during_verify")
		}
		if current.Name == name && current.Endpoint == advertised {
			return nil, store.ErrUnchanged
		}
		current.Name, current.Endpoint = name, advertised
		return current, nil
	})
	if errors.Is(err, store.ErrUnchanged) {
		err = nil
	}
	if err != nil {
		return Observation{}, err
	}
	observed := Observation{Info: info, Checked: model.Now()}
	// Cached grants are display-only. A cache write failure does not undo a verified refresh.
	_ = m.Store.Put("peer-info", p.ID, pairedObservation{PairID: p.PairID, Observation: observed})
	return observed, nil
}

func (m *Manager) NotifyMetadata(ctx context.Context, p model.Peer, input any) error {
	return m.pairedJSON(ctx, p, http.MethodPost, "/v1/metadata", input, nil)
}

func (m *Manager) observe(ctx context.Context, p model.Peer, currentEndpoint string) (Info, error) {
	var info Info
	request := m.pairedJSON
	if p.Endpoint != currentEndpoint {
		// Probe a changed address without replacing the trusted connection pool.
		request = Call
	}
	if err := request(ctx, p, http.MethodGet, "/v1/info", nil, &info); err != nil {
		return Info{}, err
	}
	if info.NodeID != p.ID || info.Protocol != ProtocolVersion || strings.TrimSpace(info.Name) == "" || len(info.Name) > 80 || len(info.Endpoint) > 2048 || info.Execute && !info.Chat {
		return Info{}, i18n.Err("err.peer.metadata_mismatch")
	}
	if err := endpoint(info.Endpoint); err != nil {
		return Info{}, err
	}
	return info, nil
}
