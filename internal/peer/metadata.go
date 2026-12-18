package peer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/store"
)

const (
	ProtocolVersion          = 3
	MaxInfoRoles             = 32
	MaxInfoHistoryRoles      = 64
	MaxInfoRolesBytes        = 16 * 1024
	MaxInfoHistoryRolesBytes = 16 * 1024
)

// Info is the entire public response to an authenticated metadata check.
// These grants describe the remote node's policy toward us, never ours toward it.
type Info struct {
	NodeID        string            `json:"node_id"`
	Name          string            `json:"name"`
	Endpoint      string            `json:"endpoint"`
	Protocol      int               `json:"protocol"`
	Chat          bool              `json:"allow_chat"`
	Execute       bool              `json:"allow_execute"`
	Roles         []wire.RoleChoice `json:"roles,omitempty"`
	HistoryRoles  []wire.RoleChoice `json:"history_roles,omitempty"`
	RolesRevision string            `json:"roles_revision,omitempty"`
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
	if cached.PairID != p.PairID || cached.Info.NodeID != p.ID || cached.Info.Protocol != ProtocolVersion || validateInfoRoles(cached.Info.Roles) != nil || validateHistoryRoles(cached.Info.HistoryRoles) != nil {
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
	if info.NodeID != p.ID || info.Protocol != ProtocolVersion || strings.TrimSpace(info.Name) == "" || len(info.Name) > 80 || len(info.Endpoint) > 2048 || len(info.RolesRevision) > 128 || info.Execute && !info.Chat {
		return Info{}, i18n.Err("err.peer.metadata_mismatch")
	}
	if err := validateInfoRoles(info.Roles); err != nil {
		return Info{}, err
	}
	if err := validateHistoryRoles(info.HistoryRoles); err != nil {
		return Info{}, err
	}
	if err := endpoint(info.Endpoint); err != nil {
		return Info{}, err
	}
	return info, nil
}

func validateInfoRoles(roles []wire.RoleChoice) error {
	if len(roles) == 0 || len(roles) > MaxInfoRoles {
		return i18n.Err("err.peer.metadata_mismatch")
	}
	seen := make(map[string]bool, len(roles))
	defaults := 0
	for _, r := range roles {
		if !wire.ValidRoleID(r.Role) || seen[r.Role] {
			return i18n.Err("err.peer.metadata_mismatch")
		}
		seen[r.Role] = true
		if r.Default {
			if r.Role != wire.DefaultRole {
				return i18n.Err("err.peer.metadata_mismatch")
			}
			defaults++
		}
		if !validPeerDisplayText(r.Name, 120) || !validPeerDisplayText(r.Description, 500) {
			return i18n.Err("err.peer.metadata_mismatch")
		}
		if r.Role != wire.DefaultRole && strings.TrimSpace(r.Name) == "" {
			return i18n.Err("err.peer.metadata_mismatch")
		}
	}
	if defaults != 1 {
		return i18n.Err("err.peer.metadata_mismatch")
	}
	raw, err := json.Marshal(roles)
	if err != nil || len(raw) > MaxInfoRolesBytes {
		return i18n.Err("err.peer.metadata_mismatch")
	}
	return nil
}

func validateHistoryRoles(roles []wire.RoleChoice) error {
	if len(roles) == 0 {
		return nil
	}
	if len(roles) > MaxInfoHistoryRoles {
		return i18n.Err("err.peer.metadata_mismatch")
	}
	seen := make(map[string]bool, len(roles))
	for _, r := range roles {
		if !wire.ValidRoleID(r.Role) || r.Role == wire.DefaultRole || r.Default || seen[r.Role] {
			return i18n.Err("err.peer.metadata_mismatch")
		}
		seen[r.Role] = true
		if !validPeerDisplayText(r.Name, 120) || !validPeerDisplayText(r.Description, 500) || strings.TrimSpace(r.Name) == "" {
			return i18n.Err("err.peer.metadata_mismatch")
		}
	}
	raw, err := json.Marshal(roles)
	if err != nil || len(raw) > MaxInfoHistoryRolesBytes {
		return i18n.Err("err.peer.metadata_mismatch")
	}
	return nil
}

func validPeerDisplayText(s string, maxBytes int) bool {
	if len(s) > maxBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || isBidiControlRune(r) {
			return false
		}
	}
	return true
}

func isBidiControlRune(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C
}
