package app

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/peer"
)

const peerReadTimeout = 15 * time.Second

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
	a.Peers.Sync(ctx)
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
