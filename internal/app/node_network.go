package app

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/network"
)

func pairSourceMatches(remote, address string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	u, err := url.Parse(address)
	ip := net.ParseIP(host)
	return err == nil && ip != nil && u.Scheme == "https" && ip.Equal(net.ParseIP(u.Hostname()))
}

func (a *App) networkSwitch(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if err := read(w, r, &input); err != nil || input.Enabled == nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	out, status, err := a.switchNetwork(r.Context(), *input.Enabled, a.requestLocale(r))
	if err != nil {
		a.fail(w, r, status, err)
		return
	}
	send(w, status, out)
}

func (a *App) switchNetwork(ctx context.Context, enabled bool, locale string) (any, int, error) {
	if _, dev := devnodes.Current(); dev {
		return nil, http.StatusForbidden, i18n.Err("err.devnodes.user_settings")
	}
	status := network.Status{}
	if enabled {
		status = network.Inspect(ctx, "17433")
		if status.Endpoint == "" {
			return nil, http.StatusConflict, i18n.Err(status.MessageKey)
		}
	}
	if err := a.applyNetwork(status); err != nil {
		return nil, http.StatusConflict, err
	}
	return a.infoFor(locale), http.StatusOK, nil
}

// A dedicated context cancels any pending bind retry before replacing the listener.
func (a *App) applyNetwork(status network.Status) error {
	return a.updateNetwork(status, "")
}

// Background refresh may apply its result only if the observed listener is
// still current. A human can disable networking while Inspect is running.
func (a *App) updateNetwork(status network.Status, expected string) error {
	a.networkMu.Lock()
	defer a.networkMu.Unlock()
	if expected != "" && a.Config.Get().PeerListen != expected {
		return nil
	}
	appCtx, stopping := a.shutdown.LifetimeContext()
	if stopping || appCtx == nil || appCtx.Err() != nil {
		return i18n.Err("err.app.node_stopping")
	}
	_, err := a.Config.Update(func(c config.Config) (config.Config, error) {
		c.Endpoint, c.PeerListen = status.Endpoint, status.Listen
		return c, nil
	})
	if err != nil {
		return err
	}
	a.Peers.CancelJoin(true)
	if a.stopNetwork != nil {
		a.stopNetwork()
	}
	a.closePeerListener()
	if appCtx.Err() == nil {
		a.runNetwork(appCtx, status.Listen)
	}
	a.requestPeerSync()
	a.notifyRefresh("nodes", "settings")
	return nil
}
func (a *App) runNetwork(ctx context.Context, target string) {
	next, cancel := context.WithCancel(ctx)
	a.stopNetwork = cancel
	a.startPeerListener(next, target)
}
func (a *App) stopPeerNetwork() {
	a.networkMu.Lock()
	defer a.networkMu.Unlock()
	if a.stopNetwork != nil {
		a.stopNetwork()
	}
	a.closePeerListener()
}
func (a *App) refreshNetwork(ctx context.Context) {
	if _, dev := devnodes.Current(); dev {
		return
	}
	c := a.Config.Get()
	if !strings.HasPrefix(c.PeerListen, "100.") || !strings.HasSuffix(c.PeerListen, ":17433") {
		return
	}
	s := network.Inspect(ctx, "17433")
	if s.Listen == "" || s.Listen == c.PeerListen {
		return
	}
	_ = a.updateNetwork(s, c.PeerListen)
}
