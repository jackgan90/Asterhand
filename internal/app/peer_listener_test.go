package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/testutil/runtimefixture"
)

func newRawTestApp(t *testing.T, peerListen string) (*App, *config.Manager) {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "workspace")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := config.Open(filepath.Join(base, "home"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.Get()
	cfg.WebListen = "127.0.0.1:0"
	if peerListen != "" {
		cfg.PeerListen = peerListen
	}
	if err = c.Save(cfg); err != nil {
		t.Fatal(err)
	}
	runtimefixture.Configure(t, c)
	a, err := New(c, &fakeExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	return a, c
}

func authedAPIRequest(t *testing.T, a *App, method, path string, body []byte, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Host = a.Address()
	req.AddCookie(cookie)
	if method != http.MethodGet {
		req.Header.Set("Origin", "http://"+a.Address())
		req.Header.Set("X-Asterhand-CSRF", csrf)
	}
	rec := httptest.NewRecorder()
	a.local(rec, req)
	return rec
}

func TestFreshNodeDefaultsToLocalOnlyWithoutPeerListener(t *testing.T) {
	a, c := newRawTestApp(t, "")
	if c.Get().PeerListen != "" {
		t.Fatalf("expected fresh config PeerListen to default to empty, got %q", c.Get().PeerListen)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = a.Close() })

	if _, err := a.Start(ctx); err != nil {
		t.Fatalf("expected local-only node Start to succeed: %v", err)
	}
	if a.PeerAddress() != "" {
		t.Fatalf("expected empty PeerAddress in disabled mode, got %q", a.PeerAddress())
	}

	cookie, csrf := loginTestSession(t, a)
	infoRec := authedAPIRequest(t, a, http.MethodGet, "/api/info", nil, cookie, csrf)
	if infoRec.Code != 200 {
		t.Fatalf("GET /api/info failed: %d %s", infoRec.Code, infoRec.Body.String())
	}
	var info map[string]any
	if err := json.Unmarshal(infoRec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info["peer_listen_state"] != peerListenStateDisabled {
		t.Fatalf("expected peer_listen_state=disabled, got %v", info["peer_listen_state"])
	}
	if info["network_warning"] != "" || info["network_warning_key"] != "" {
		t.Fatalf("expected no network warning in local-only mode, got key=%v warn=%v", info["network_warning_key"], info["network_warning"])
	}
	if info["restart_required"] != false {
		t.Fatalf("expected restart_required=false, got %v", info["restart_required"])
	}

	// The obsolete standalone diagnostic endpoint must stay retired.
	netRec := authedAPIRequest(t, a, http.MethodGet, "/api/network", nil, cookie, csrf)
	if netRec.Code != http.StatusNotFound {
		t.Fatalf("obsolete endpoint returned %d", netRec.Code)
	}

	// /api/group/discover and /api/group/join return 409 peer_listen_disabled cleanly.
	invRec := authedAPIRequest(t, a, http.MethodPost, "/api/group/discover", nil, cookie, csrf)
	if invRec.Code != 409 || !bytes.Contains(invRec.Body.Bytes(), []byte("err.app.peer_listen_disabled")) {
		t.Fatalf("expected 409 err.app.peer_listen_disabled from /api/group/discover, got %d %s", invRec.Code, invRec.Body.String())
	}
	pairRec := authedAPIRequest(t, a, http.MethodPost, "/api/group/join", []byte(`{"code":"abc"}`), cookie, csrf)
	if pairRec.Code != 409 || !bytes.Contains(pairRec.Body.Bytes(), []byte("err.app.peer_listen_disabled")) {
		t.Fatalf("expected 409 err.app.peer_listen_disabled from /api/group/join, got %d %s", pairRec.Code, pairRec.Body.String())
	}
}

func TestDegradedPeerListenerDoesNotBlockStartAndRecoversInBackground(t *testing.T) {
	a, _ := newRawTestApp(t, "127.0.0.1:0")
	var attempts atomic.Int32
	a.peerRetryBase = 15 * time.Millisecond
	a.peerRetryMax = 30 * time.Millisecond
	a.peerListenFunc = func(_ context.Context, networkName, address string) (net.Listener, error) {
		n := attempts.Add(1)
		if n <= 2 {
			return nil, errors.New("synthetic bind unavailable")
		}
		return net.Listen("tcp", "127.0.0.1:0")
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = a.Close() })

	if _, err := a.Start(ctx); err != nil {
		t.Fatalf("expected degraded peer listener not to block Start: %v", err)
	}
	// Local web listener must be immediately reachable on Start return.
	res, err := http.Get("http://" + a.Address() + "/health")
	if err != nil {
		t.Fatalf("local web health check failed while peer listener degraded: %v", err)
	}
	res.Body.Close()

	// Verify initial degraded state if still before recovery, or at least verify recovery completes.
	cookie, csrf := loginTestSession(t, a)
	await(t, "peer listener recovers in background", func() bool {
		return a.PeerAddress() != "" && attempts.Load() >= 3
	})

	infoRec := authedAPIRequest(t, a, http.MethodGet, "/api/info", nil, cookie, csrf)
	if infoRec.Code != 200 {
		t.Fatalf("GET /api/info after recovery failed: %d", infoRec.Code)
	}
	var info map[string]any
	if err := json.Unmarshal(infoRec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info["peer_listen_state"] != peerListenStateListening {
		t.Fatalf("expected peer_listen_state=listening after recovery, got %v", info["peer_listen_state"])
	}
	if info["restart_required"] != false {
		t.Fatalf("expected restart_required=false after recovery, got %v", info["restart_required"])
	}

	// Verify the recovered TLS peer server actually accepts TLS 1.3 connections.
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(a.Peers.Certificate))
	conn, err := tls.Dial("tcp", a.PeerAddress(), &tls.Config{
		RootCAs:    pool,
		ServerName: a.Config.Get().NodeID,
		MinVersion: tls.VersionTLS13,
	})
	if err != nil {
		t.Fatalf("TLS dial to recovered peer listener failed: %v", err)
	}
	conn.Close()

	addr := a.PeerAddress()
	cancel()
	if err := a.Close(); err != nil {
		t.Fatalf("Close failed after recovery: %v", err)
	}
	if c2, dErr := net.DialTimeout("tcp", addr, 500*time.Millisecond); dErr == nil {
		c2.Close()
		t.Fatalf("recovered peer listener survived Close: %s", addr)
	}
}

func TestDegradedPeerListenerReportsStatusAndClosesCleanlyDuringBackoff(t *testing.T) {
	a, _ := newRawTestApp(t, "127.0.0.1:0")
	a.peerRetryBase = 500 * time.Millisecond
	a.peerRetryMax = 500 * time.Millisecond
	a.peerListenFunc = func(_ context.Context, networkName, address string) (net.Listener, error) {
		return nil, errors.New("synthetic bind refused")
	}

	ctx, cancel := context.WithCancel(context.Background())
	if _, err := a.Start(ctx); err != nil {
		cancel()
		t.Fatalf("expected Start to succeed while peer listener degraded: %v", err)
	}

	cookie, csrf := loginTestSession(t, a)
	infoRec := authedAPIRequest(t, a, http.MethodGet, "/api/info", nil, cookie, csrf)
	var info map[string]any
	if err := json.Unmarshal(infoRec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info["peer_listen_state"] != peerListenStateDegraded {
		t.Fatalf("expected peer_listen_state=degraded, got %v", info["peer_listen_state"])
	}
	if info["network_warning_key"] != "status.network.peer_listen_degraded" {
		t.Fatalf("expected status.network.peer_listen_degraded, got %v", info["network_warning_key"])
	}
	if info["restart_required"] != false {
		t.Fatalf("expected restart_required=false while degraded on matching config, got %v", info["restart_required"])
	}
	if info["peer_listen_error"] != "synthetic bind refused" {
		t.Fatalf("expected peer_listen_error preserved, got %v", info["peer_listen_error"])
	}

	invRec := authedAPIRequest(t, a, http.MethodPost, "/api/group/discover", nil, cookie, csrf)
	if invRec.Code != 503 || !bytes.Contains(invRec.Body.Bytes(), []byte("err.app.peer_listen_unavailable")) {
		t.Fatalf("expected 503 err.app.peer_listen_unavailable from /api/group/discover, got %d %s", invRec.Code, invRec.Body.String())
	}
	pairRec := authedAPIRequest(t, a, http.MethodPost, "/api/group/join", []byte(`{"code":"abc"}`), cookie, csrf)
	if pairRec.Code != 503 || !bytes.Contains(pairRec.Body.Bytes(), []byte("err.app.peer_listen_unavailable")) {
		t.Fatalf("expected 503 err.app.peer_listen_unavailable from /api/group/join, got %d %s", pairRec.Code, pairRec.Body.String())
	}

	// Cancel and Close during backoff sleep must finish promptly.
	done := make(chan error, 1)
	go func() {
		cancel()
		done <- a.Close()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Close returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close hung while peer listener retry loop was in backoff")
	}
}

func TestNetworkSwitchDisablesListeningImmediatelyAndAfterRestart(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	other := newNode(t, &fakeExecutor{})
	p := pairNodes(t, n, other)
	old := n.cfg.Get()
	cookie, csrf := loginTestSession(t, n.app)
	res := authedAPIRequest(t, n.app, http.MethodPost, "/api/network/switch", []byte(`{"enabled":false}`), cookie, csrf)
	if res.Code != 200 || n.cfg.Get().PeerListen != "" || n.app.PeerAddress() != "" {
		t.Fatalf("disable network: %d %s", res.Code, res.Body.String())
	}
	if err := n.app.updateNetwork(network.Status{Listen: old.PeerListen, Endpoint: old.Endpoint}, old.PeerListen); err != nil || n.cfg.Get().PeerListen != "" {
		t.Fatal("background refresh re-enabled disabled listener", err)
	}
	if _, err := n.app.Peers.Refresh(t.Context(), p.ID); err == nil {
		t.Fatal("network disabled but probe contacted the peer")
	}
	rec := authedAPIRequest(t, n.app, http.MethodGet, "/api/peers", nil, cookie, csrf)
	var rows []struct{ Online bool }
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Online {
		t.Fatal("peer must be offline", rec.Body.String())
	}
	n.close()
	a, err := New(n.cfg, &fakeExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = a.Close() })
	if _, err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	info := a.infoFor("")
	if info["peer_listen_state"] != peerListenStateDisabled || info["restart_required"] != false || info["network_warning_key"] != "" {
		t.Fatalf("unexpected info after restarting in local-only mode: %+v", info)
	}
}

func TestLeadingZeroPortAllowsDiscoveryAndInFlightRetryCancelsOnClose(t *testing.T) {
	// 1. Leading-zero port like 127.0.0.1:017433 must not false-trigger
	// restart_required or block /api/group/discover.
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probeLn.Addr().(*net.TCPAddr).Port
	probeLn.Close()

	portStr := strconv.Itoa(port)
	leadingAddr := "127.0.0.1:0" + portStr
	a, c := newRawTestApp(t, leadingAddr)
	cfg := c.Get()
	cfg.Endpoint = "https://127.0.0.1:" + portStr
	if err := c.Save(cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := a.Start(ctx); err != nil {
		cancel()
		t.Fatalf("Start failed with leading-zero port %s: %v", leadingAddr, err)
	}
	cookie, csrf := loginTestSession(t, a)
	infoRec := authedAPIRequest(t, a, http.MethodGet, "/api/info", nil, cookie, csrf)
	var info map[string]any
	_ = json.Unmarshal(infoRec.Body.Bytes(), &info)
	if info["restart_required"] != false {
		cancel()
		_ = a.Close()
		t.Fatalf("expected restart_required=false for leading-zero port, got %+v", info)
	}
	invRec := authedAPIRequest(t, a, http.MethodPost, "/api/group/discover", nil, cookie, csrf)
	if invRec.Code != 200 {
		cancel()
		_ = a.Close()
		t.Fatalf("expected 200 from /api/group/discover with leading-zero port, got %d %s", invRec.Code, invRec.Body.String())
	}
	cancel()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. Retry bind in flight must observe ctx cancellation and exit Close() promptly.
	a2, _ := newRawTestApp(t, "127.0.0.1:0")
	a2.peerRetryBase = 10 * time.Millisecond
	a2.peerRetryMax = 10 * time.Millisecond
	var calls atomic.Int32
	inRetryBind := make(chan struct{})
	a2.peerListenFunc = func(listenCtx context.Context, _, _ string) (net.Listener, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("initial port busy")
		}
		select {
		case <-inRetryBind:
		default:
			close(inRetryBind)
		}
		<-listenCtx.Done()
		return nil, listenCtx.Err()
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	if _, err := a2.Start(ctx2); err != nil {
		cancel2()
		t.Fatalf("Start failed: %v", err)
	}
	select {
	case <-inRetryBind:
	case <-time.After(3 * time.Second):
		cancel2()
		_ = a2.Close()
		t.Fatal("retry bind never started")
	}
	done := make(chan error, 1)
	go func() {
		cancel2()
		done <- a2.Close()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Close failed during in-flight retry bind: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close hung on in-flight retry bind despite context cancellation")
	}

	// 3. Hostname loopback listener (e.g. --peer localhost:<port>) with remote
	// endpoint must not bypass restart/loopback guards on /api/group/join.
	a3, c3 := newRawTestApp(t, "localhost:"+portStr)
	cfg3 := c3.Get()
	cfg3.Endpoint = "https://100.121.127.89:17433"
	if err := c3.Save(cfg3); err != nil {
		t.Fatal(err)
	}
	ctx3, cancel3 := context.WithCancel(context.Background())
	if _, err := a3.Start(ctx3); err != nil {
		cancel3()
		t.Fatalf("Start failed with localhost listener: %v", err)
	}
	cookie3, csrf3 := loginTestSession(t, a3)
	pairRec3 := authedAPIRequest(t, a3, http.MethodPost, "/api/group/join", []byte(`{"code":"abc"}`), cookie3, csrf3)
	if pairRec3.Code != 409 || !bytes.Contains(pairRec3.Body.Bytes(), []byte("err.app.listen_pending_restart")) {
		cancel3()
		_ = a3.Close()
		t.Fatalf("expected 409 listen_pending_restart for localhost listener pair, got %d %s", pairRec3.Code, pairRec3.Body.String())
	}
	cancel3()
	if err := a3.Close(); err != nil {
		t.Fatal(err)
	}

	// 4. Wildcard empty-host listener (e.g. --peer :<port>) must match and allow /api/group/discover.
	probeWild, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	wildPort := strconv.Itoa(probeWild.Addr().(*net.TCPAddr).Port)
	probeWild.Close()
	a4, c4 := newRawTestApp(t, ":"+wildPort)
	// Exercise the real wildcard listener and discovery route without querying
	// a developer's tailnet. Reaching Candidates proves the listen guard passed.
	var discoveries atomic.Int32
	a4.Peers.Candidates = func(_ context.Context, listen string) ([]network.Device, error) {
		if listen != ":"+wildPort {
			t.Errorf("unexpected discovery listener %q", listen)
		}
		discoveries.Add(1)
		return nil, nil
	}
	cfg4 := c4.Get()
	cfg4.Endpoint = "https://192.168.1.23:" + wildPort
	if err := c4.Save(cfg4); err != nil {
		t.Fatal(err)
	}
	ctx4, cancel4 := context.WithCancel(context.Background())
	if _, err := a4.Start(ctx4); err != nil {
		cancel4()
		t.Fatalf("Start failed with wildcard listener: %v", err)
	}
	cookie4, csrf4 := loginTestSession(t, a4)
	invRec4 := authedAPIRequest(t, a4, http.MethodPost, "/api/group/discover", nil, cookie4, csrf4)
	if invRec4.Code != 200 || discoveries.Load() != 1 {
		cancel4()
		_ = a4.Close()
		t.Fatalf("expected 200 and one discovery with wildcard :%s listener, got %d %s, calls=%d", wildPort, invRec4.Code, invRec4.Body.String(), discoveries.Load())
	}
	cancel4()
	if err := a4.Close(); err != nil {
		t.Fatal(err)
	}
}
