package app

import (
	"context"
	"crypto/tls"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/peer"
)

const (
	peerListenStateDisabled  = "disabled"
	peerListenStateListening = "listening"
	peerListenStateDegraded  = "degraded"

	defaultPeerRetryBase = 2 * time.Second
	defaultPeerRetryMax  = 30 * time.Second
)

func (a *App) listenPeerTCP(ctx context.Context, target string) (net.Listener, error) {
	if a.peerListenFunc != nil {
		return a.peerListenFunc(ctx, "tcp", target)
	}
	var lc net.ListenConfig
	return lc.Listen(ctx, "tcp", target)
}

func (a *App) peerRetryBounds() (time.Duration, time.Duration) {
	base := a.peerRetryBase
	if base <= 0 {
		base = defaultPeerRetryBase
	}
	maxDelay := a.peerRetryMax
	if maxDelay <= 0 {
		maxDelay = defaultPeerRetryMax
	}
	if maxDelay < base {
		maxDelay = base
	}
	return base, maxDelay
}

func (a *App) newPeerServer(remote net.Listener) (*http.Server, net.Listener) {
	// net/http also uses the shortest header/read/write timeout for TLS.
	srv := &http.Server{
		Handler:           a.shutdown.WrapHTTP(a.remote),
		ReadHeaderTimeout: peer.TLSHandshakeTimeout,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    16 * 1024,
	}
	tlsListener := tls.NewListener(remote, &tls.Config{
		Certificates:     []tls.Certificate{a.Peers.TLS},
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: peer.PeerCurvePreferences(),
		NextProtos:       []string{"h2", "http/1.1"},
		ClientAuth:       tls.RequestClientCert,
	})
	return srv, tlsListener
}

func (a *App) startPeerListener(ctx context.Context, configured string) {
	target := strings.TrimSpace(configured)
	a.peerListenMu.Lock()
	a.peerListenTarget = target
	a.peerClosed = false
	a.peerAddress = ""
	a.peerListenErr = ""
	if target == "" {
		a.peerListenState = peerListenStateDisabled
		a.peerListenMu.Unlock()
		return
	}
	a.peerListenMu.Unlock()

	remote, err := a.listenPeerTCP(ctx, target)
	if err == nil {
		if a.attachPeerListener(ctx, remote, false) {
			return
		}
		_ = remote.Close()
		return
	}

	a.peerListenMu.Lock()
	if a.peerClosed || ctx.Err() != nil {
		a.peerListenMu.Unlock()
		return
	}
	a.peerListenState = peerListenStateDegraded
	a.peerListenErr = err.Error()
	a.peerListenMu.Unlock()

	log.Printf("%s", i18n.T(i18n.Effective(), "err.app.peer_listen_degraded_log", map[string]string{
		"addr": target,
		"err":  err.Error(),
	}))
	a.shutdown.Add(1)
	go func() {
		defer a.shutdown.DoneTask()
		a.peerListenRetryLoop(ctx, target)
	}()
}

// attachPeerListener installs remote as the active peer server unless the node
// is already closing. When inlineServe is true, Serve runs on the caller's
// goroutine (used by the retry loop); otherwise it spawns a tracked worker.
func (a *App) attachPeerListener(ctx context.Context, remote net.Listener, inlineServe bool) bool {
	if ctx.Err() != nil || a.Stopping() {
		return false
	}
	srv, tlsListener := a.newPeerServer(remote)
	addr := remote.Addr().String()

	a.peerListenMu.Lock()
	if a.peerClosed || ctx.Err() != nil {
		a.peerListenMu.Unlock()
		return false
	}
	a.peerServer = srv
	target := a.peerListenTarget
	a.peerAddress = addr
	a.peerListenState = peerListenStateListening
	a.peerListenErr = ""
	a.peerListenMu.Unlock()

	serve := func() bool {
		err := srv.Serve(tlsListener)
		a.peerListenMu.Lock()
		if a.peerServer != srv || a.peerClosed || ctx.Err() != nil {
			a.peerListenMu.Unlock()
			return false
		}
		a.peerServer = nil
		a.peerAddress = ""
		a.peerListenState = peerListenStateDegraded
		a.peerListenErr = err.Error()
		a.peerListenMu.Unlock()
		_ = srv.Close()
		a.notifyRefresh("nodes")
		return true
	}
	if inlineServe {
		log.Printf("%s", i18n.T(i18n.Effective(), "err.app.peer_listen_recovered_log", map[string]string{"addr": addr}))
		a.requestPeerSync()
		a.notifyRefresh("nodes")
		return serve()
	}

	a.shutdown.Add(1)
	go func() {
		defer a.shutdown.DoneTask()
		if serve() {
			a.peerListenRetryLoop(ctx, target)
		}
	}()
	return true
}

func (a *App) peerListenRetryLoop(ctx context.Context, target string) {
	delay, maxDelay := a.peerRetryBounds()
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if a.Stopping() {
			return
		}
		remote, err := a.listenPeerTCP(ctx, target)
		if err == nil {
			if !a.attachPeerListener(ctx, remote, true) {
				_ = remote.Close()
				return
			}
			// Serve only returns when this listener exits. Retry if it was
			// unexpected, without spawning a new worker or nesting retries.
			delay, _ = a.peerRetryBounds()
			continue
		}
		a.peerListenMu.Lock()
		if !a.peerClosed && ctx.Err() == nil {
			a.peerListenErr = err.Error()
		}
		a.peerListenMu.Unlock()

		if delay < maxDelay {
			delay *= 2
			if delay > maxDelay {
				delay = maxDelay
			}
		}
	}
}

func (a *App) closePeerListener() {
	a.peerListenMu.Lock()
	a.peerClosed = true
	srv := a.peerServer
	a.peerServer = nil
	a.peerAddress = ""
	a.peerListenState = peerListenStateDisabled
	a.peerListenErr = ""
	a.peerListenMu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

func (a *App) PeerAddress() string {
	a.peerListenMu.Lock()
	defer a.peerListenMu.Unlock()
	return a.peerAddress
}

func (a *App) peerListenSnapshot() (addr, target, state, errMsg string) {
	a.peerListenMu.Lock()
	defer a.peerListenMu.Unlock()
	return a.peerAddress, a.peerListenTarget, a.peerListenState, a.peerListenErr
}

func (a *App) peerListenRestartRequired(configured string) bool {
	addr, target, state, _ := a.peerListenSnapshot()
	cfg := strings.TrimSpace(configured)
	switch state {
	case peerListenStateDisabled:
		return cfg != ""
	case peerListenStateListening:
		if cfg == "" {
			return true
		}
		return !network.ListenerMatches(cfg, addr)
	case peerListenStateDegraded:
		if cfg == "" {
			return true
		}
		if cfg == target {
			return false
		}
		return !network.ListenerMatches(cfg, target)
	default:
		if cfg == "" {
			return false
		}
		return !network.ListenerMatches(cfg, addr)
	}
}

func (a *App) peerNetworkWarningKey(endpoint, configured string) string {
	if a.peerListenRestartRequired(configured) {
		return "status.network.restart_required"
	}
	addr, _, state, _ := a.peerListenSnapshot()
	switch state {
	case peerListenStateDegraded:
		return "status.network.peer_listen_degraded"
	case peerListenStateDisabled:
		if strings.TrimSpace(endpoint) != "" {
			return "status.network.peer_listen_disabled"
		}
		return ""
	case peerListenStateListening:
		return network.ConnectionWarningKey(endpoint, configured, addr)
	default:
		if strings.TrimSpace(configured) == "" && strings.TrimSpace(endpoint) == "" {
			return ""
		}
		return network.ConnectionWarningKey(endpoint, configured, addr)
	}
}

func (a *App) checkPeerListenerReady() (int, error) {
	c := a.Config.Get()
	if a.peerListenRestartRequired(c.PeerListen) {
		return http.StatusConflict, i18n.Err("err.app.listen_pending_restart")
	}
	_, _, state, _ := a.peerListenSnapshot()
	switch state {
	case peerListenStateDisabled:
		return http.StatusConflict, i18n.Err("err.app.peer_listen_disabled")
	case peerListenStateDegraded:
		return http.StatusServiceUnavailable, i18n.Err("err.app.peer_listen_unavailable")
	default:
		return 0, nil
	}
}
