package app

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/peer"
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

func (a *App) receivePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	if status, err := a.checkPeerListenerReady(); err != nil {
		a.fail(w, r, status, err)
		return
	}
	switch r.URL.Path {
	case "/v2/pair/start":
		_, window := a.Peers.Pending()
		if !time.Now().Before(window) {
			a.fail(w, r, 409, i18n.Err("err.peer.pair_window"))
			return
		}
		var input peer.PairHello
		if err := read(w, r, &input); err != nil {
			a.fail(w, r, 400, err)
			return
		}
		if !pairSourceMatches(r.RemoteAddr, input.Node.Endpoint) || !network.AllowsCandidate(r.Context(), a.PeerAddress(), input.Node.Endpoint) {
			a.fail(w, r, 403, i18n.Err("err.peer.invalid_node_identity"))
			return
		}
		reply, err := a.Peers.Receive(r.TLS, input, window)
		if err != nil {
			a.fail(w, r, 409, err)
			return
		}
		send(w, 200, reply)
	case "/v2/pair/confirm":
		var input peer.PairDecision
		if err := read(w, r, &input); err != nil {
			a.fail(w, r, 400, err)
			return
		}
		ready, err := a.Peers.Finish(input)
		if err != nil {
			a.fail(w, r, 409, err)
			return
		}
		send(w, 200, ready)
		if ready && input.Commit {
			a.notifyRefresh()
		}
	default:
		http.NotFound(w, r)
	}
}

func (a *App) pairAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	if r.URL.Path == "/api/network/switch" {
		a.networkSwitch(w, r)
		return
	}
	if status, err := a.checkPeerListenerReady(); err != nil {
		a.fail(w, r, status, err)
		return
	}
	var input struct {
		ID       string `json:"id"`
		Endpoint string `json:"endpoint"`
		Reject   bool   `json:"reject"`
	}
	var err error
	var result any
	switch r.URL.Path {
	case "/api/pair/window":
		var state struct {
			Close bool `json:"close"`
		}
		if r.ContentLength != 0 {
			if e := read(w, r, &state); e != nil {
				a.fail(w, r, 400, e)
				return
			}
		}
		if state.Close {
			a.Peers.CloseWindow()
		} else {
			a.Peers.OpenWindow()
		}
		p, until := a.Peers.Pending()
		result = map[string]any{"until": until, "pending": p}
	case "/api/pair/candidates":
		if a.Peers.WindowOpen() {
			result, err = network.Candidates(r.Context(), a.PeerAddress())
		} else {
			result = []network.Device{}
		}
	case "/api/pair/status":
		p, _ := a.Peers.Pending()
		result = p
		if p.Outgoing && p.Approved && !p.Paired {
			result, err = a.Peers.Approve(r.Context(), p.ID, false)
		}
	case "/api/pair", "/api/pair/decision":
		if err = read(w, r, &input); err != nil {
			a.fail(w, r, 400, err)
			return
		}
		if r.URL.Path == "/api/pair/decision" {
			result, err = a.Peers.Approve(r.Context(), input.ID, input.Reject)
		} else {
			result, err = a.Peers.Begin(r.Context(), input.Endpoint)
		}
	}
	if err != nil {
		a.fail(w, r, 409, pairRequestError(err))
		return
	}
	send(w, 200, result)
}

// The shared peer client includes the endpoint and raw transport error in
// connect_failed. Keep any specific rejection inside it, but never forward
// the transport's diagnostic arguments to the pairing dialog.
func pairRequestError(err error) error {
	var connect *i18n.KeyedError
	failed := errors.As(err, &connect) && connect.Key == "err.peer.connect_failed"
	if failed {
		err = connect.Cause
	}
	if _, _, ok := i18n.ErrorDetails(err); ok {
		return err
	}
	var cert *tls.CertificateVerificationError
	var header tls.RecordHeaderError
	var networkErr net.Error
	isNetwork := errors.As(err, &networkErr)
	switch {
	case errors.As(err, &cert):
		return i18n.Err("err.peer.invalid_cert")
	case errors.Is(err, context.DeadlineExceeded) || isNetwork && networkErr.Timeout():
		return i18n.Err("err.peer.pair_timeout")
	case failed || isNetwork || errors.As(err, &header) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return i18n.Err("err.peer.pair_unreachable")
	}
	return err
}

func (a *App) networkSwitch(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if err := read(w, r, &input); err != nil || input.Enabled == nil {
		w.WriteHeader(400)
		return
	}
	if _, dev := devnodes.Current(); dev {
		a.fail(w, r, 403, i18n.Err("err.devnodes.user_settings"))
		return
	}
	status := network.Status{}
	if *input.Enabled {
		status = network.Inspect(r.Context(), "17433")
		if status.Endpoint == "" {
			a.fail(w, r, 409, i18n.Err(status.MessageKey))
			return
		}
	}
	if err := a.applyNetwork(status); err != nil {
		a.fail(w, r, 409, err)
		return
	}
	send(w, 200, a.infoFor(a.requestLocale(r)))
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
	if a.ctx == nil || a.ctx.Err() != nil {
		return i18n.Err("err.app.node_stopping")
	}
	_, err := a.Config.Update(func(c config.Config) (config.Config, error) {
		c.Endpoint, c.PeerListen = status.Endpoint, status.Listen
		return c, nil
	})
	if err != nil {
		return err
	}
	a.Peers.ResetPairing()
	if a.stopNetwork != nil {
		a.stopNetwork()
	}
	a.closePeerListener()
	if a.ctx.Err() == nil {
		a.runNetwork(a.ctx, status.Listen)
	}
	a.requestPeerSync()
	a.notifyRefresh()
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
