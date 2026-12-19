package peer

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
)

type Summary struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name"`
	InGroup  bool   `json:"in_group"`
	GroupID  string `json:"group_id,omitempty"`
	Name     string `json:"name,omitempty"`
	Online   int    `json:"online,omitempty"`
}

type discovery struct {
	Summary
	targets []model.Peer
}

func (m *Manager) Summary() (Summary, error) {
	c := m.Config.Get()
	g, err := m.group()
	return Summary{NodeID: c.NodeID, NodeName: c.Name, InGroup: g.ID != "", GroupID: g.ID, Name: g.Name}, err
}

// Only the public summary uses first contact. Never follow redirects or
// transfer trust from a host name to a different certificate.
func (m *Manager) candidate(ctx context.Context, address string) (discovery, error) {
	ctx, cancel := context.WithTimeout(ctx, TLSHandshakeTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return discovery{}, err
	}
	if !network.AllowsCandidate(ctx, m.Config.Get().PeerListen, address) {
		return discovery{}, unauthorized()
	}
	req, err := m.groupRequest(ctx, "GET", address+"/v4/group/discover", nil)
	if err != nil {
		return discovery{}, err
	}
	var remote model.Peer
	tr := &http.Transport{TLSHandshakeTimeout: TLSHandshakeTimeout, TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{m.TLS}, CurvePreferences: PeerCurvePreferences(),
		InsecureSkipVerify: true, // verify the self-signed identity below
		VerifyConnection: func(state tls.ConnectionState) error {
			p, e := ClientIdentity(&state)
			if e == nil {
				remote = p
			}
			return e
		},
	}}
	defer tr.CloseIdleConnections()
	res, err := tr.RoundTrip(req)
	if err != nil {
		return discovery{}, err
	}
	defer res.Body.Close()
	var d discovery
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&d.Summary) != nil ||
		remote.ID != d.NodeID || remote.ID == m.Config.Get().NodeID {
		return discovery{}, unauthorized()
	}
	remote.Endpoint, remote.Name = address, d.NodeName
	d.targets = []model.Peer{remote}
	return d, nil
}

func (m *Manager) Discover(ctx context.Context) ([]Summary, error) {
	cfg := m.Config.Get()
	devices, err := m.Candidates(ctx, cfg.PeerListen)
	if err != nil {
		return nil, err
	}
	results := make(map[string]discovery)
	var mu sync.Mutex
	parallel(devices, func(device network.Device) {
		if !device.Online {
			return
		}
		d, e := m.candidate(ctx, device.Endpoint)
		if e != nil || !d.InGroup || d.GroupID == "" || !validGroupName(d.Name) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if previous, ok := results[d.GroupID]; ok {
			if d.NodeID < previous.NodeID {
				previous.Summary = d.Summary
			}
			previous.targets = append(previous.targets, d.targets...)
			d = previous
		}
		d.Online = len(d.targets)
		results[d.GroupID] = d
	})
	rows := make([]Summary, 0, len(results))
	for _, d := range results {
		rows = append(rows, d.Summary)
	}
	slices.SortFunc(rows, func(a, b Summary) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.GroupID, b.GroupID))
	})
	m.groupMu.Lock()
	defer m.groupMu.Unlock()
	if cfg.Endpoint != m.Config.Get().Endpoint || ctx.Err() != nil {
		return nil, conflict()
	}
	m.joins.discovered = results
	return rows, nil
}

func (m *Manager) sendJoin(ctx context.Context, p model.Peer, action string, msg JoinMessage) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if !network.AllowsCandidate(ctx, m.Config.Get().PeerListen, p.Endpoint) {
		return 0, unauthorized()
	}
	c, err := m.client(p)
	if err != nil {
		return 0, err
	}
	defer c.CloseIdleConnections()
	c.Timeout = 45 * time.Second
	c.Transport.(*http.Transport).ResponseHeaderTimeout = c.Timeout
	req, err := m.groupRequest(ctx, "POST", p.Endpoint+"/v4/group/join/"+action, msg)
	if err != nil {
		return 0, err
	}
	res, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return res.StatusCode, conflict()
	}
	return 200, nil
}
