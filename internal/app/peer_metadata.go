package app

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/peer"
)

const (
	peerReadTimeout         = 15 * time.Second
	peerMetadataSendTimeout = 25 * time.Second
)

type peerMetadata struct {
	NodeID   string `json:"node_id"`
	Endpoint string `json:"endpoint"`
}

func (a *App) requestPeerSync() {
	select {
	case a.peerSync <- struct{}{}:
	default:
	}
}

func (a *App) peerSyncLoop(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		a.refreshNetwork(ctx)
		a.syncPeers(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-a.peerSync:
		}
	}
}

func (a *App) syncPeers(ctx context.Context) {
	c := a.Config.Get()
	if c.Endpoint == "" || !network.ListenerMatches(c.PeerListen, a.PeerAddress()) {
		return
	}
	if p, _ := a.Peers.Pending(); p.Finalizing {
		if v, e := a.Peers.Approve(ctx, p.ID, false); e == nil && v.Paired {
			a.notifyRefresh()
		}
	}
	peers, err := a.Peers.List()
	if err != nil {
		return
	}
	for _, p := range peers {
		if ctx.Err() != nil || c.PeerListen != a.Config.Get().PeerListen {
			return
		}
		if p.Revoked || !network.AllowsCandidate(ctx, c.PeerListen, p.Endpoint) {
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, peerMetadataSendTimeout)
		// Unsupported older peers keep their current state; the next cycle retries.
		_ = a.Peers.NotifyMetadata(callCtx, p, peerMetadata{NodeID: c.NodeID, Endpoint: c.Endpoint})
		cancel()
	}
}

func (a *App) receiveMetadata(w http.ResponseWriter, r *http.Request, p model.Peer) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input peerMetadata
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, 400, err)
		return
	}
	if !pairSourceMatches(r.RemoteAddr, input.Endpoint) || input.NodeID != p.ID || input.Endpoint == "" || len(input.Endpoint) > 2048 {
		a.fail(w, r, 403, i18n.Err("err.app.metadata_origin_mismatch"))
		return
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip != nil && !ip.IsLoopback() && network.LoopbackEndpoint(input.Endpoint) {
		a.fail(w, r, 400, i18n.Err("err.app.metadata_loopback_forbidden"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), peerReadTimeout)
	defer cancel()
	if _, err := a.Peers.Refresh(ctx, p.ID, input.Endpoint); err != nil {
		a.fail(w, r, 409, err)
		return
	}
	send(w, 200, map[string]bool{"updated": true})
}

// Paired node views expose the other device's last observed grants to us.
// Do not reuse them for admission, which belongs to the receiving device.
func pairedNodeView(p model.Peer, observed peer.Observation, cached bool, online any) map[string]any {
	roles := wire.PublishedRoles()
	if len(observed.Info.Roles) > 0 {
		roles = append(wire.Roles(nil), observed.Info.Roles...)
	}
	view := map[string]any{"node_id": p.ID, "roles": roles, "name": p.Name, "online": online, "cached": cached}
	if observed.Checked == "" {
		return view
	}
	view["checked_at"] = observed.Checked
	view["protocol"] = observed.Info.Protocol
	view["allow_chat"] = observed.Info.Chat
	view["allow_execute"] = observed.Info.Execute
	if observed.Info.RolesRevision != "" {
		view["roles_revision"] = observed.Info.RolesRevision
	}
	if checked, err := time.Parse(time.RFC3339Nano, observed.Checked); err == nil {
		view["age_seconds"] = max(0, int64(time.Since(checked).Seconds()))
	}
	return view
}
