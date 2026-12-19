package peer

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

func TestDiscoveryProbeHonorsCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	const address = "https://127.0.0.1:17433"
	if _, err := manager(t).candidate(ctx, address); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled probe reported as certificate failure", err)
	}
}

func TestPeerChatImageReadsReuseOnlyCurrentPairConnection(t *testing.T) {
	m := manager(t)
	var calls atomic.Int32
	remotes := make(chan string, 4)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		remotes <- r.RemoteAddr
		w.WriteHeader(http.StatusOK)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{m.TLS}}
	server.StartTLS()
	defer server.Close()
	p := model.Peer{ID: m.Config.Get().NodeID, Endpoint: server.URL, Certificate: m.Certificate, PairID: model.ID()}
	for i := range 3 {
		if i == 2 {
			if err := m.pairedJSON(t.Context(), p, "GET", "/v1/info", nil, nil); err != nil {
				t.Fatal(err)
			}
			p.PairID = model.ID()
		}
		if err := m.CallChat(t.Context(), p, map[string]string{"action": "image_read"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 4 {
		t.Fatal("each read must reach the peer")
	}
	first := <-remotes
	if first != <-remotes || first != <-remotes || first == <-remotes {
		t.Fatal("expected connection reuse only within a pairing")
	}
}

func TestChatUploadsHaveSeparateReusableDeadlines(t *testing.T) {
	m := manager(t)
	p := model.Peer{ID: m.Config.Get().NodeID, Endpoint: m.Config.Get().Endpoint, Certificate: m.Certificate, PairID: model.ID()}
	clients := func(p model.Peer) *peerClients {
		t.Helper()
		c, err := m.clientsFor(p)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := clients(p)
	regular := first.regular.Transport.(*http.Transport)
	upload := first.upload.Transport.(*http.Transport)
	if regular == upload || regular.ResponseHeaderTimeout != 20*time.Second ||
		upload.ResponseHeaderTimeout != 90*time.Second || first.upload.Timeout != upload.ResponseHeaderTimeout {
		t.Fatalf("regular headers %s, upload headers %s, upload total %s", regular.ResponseHeaderTimeout, upload.ResponseHeaderTimeout, first.upload.Timeout)
	}
	other := p
	other.ID, other.PairID = model.ID(), model.ID()
	if clients(other) == first || clients(p) != first {
		t.Fatal("changing targets must preserve distinct per-peer clients")
	}
	p.Endpoint = "https://127.0.0.1:17434"
	if clients(p) == first {
		t.Fatal("client for a stale endpoint reused")
	}
}

func manager(t *testing.T) *Manager {
	t.Helper()
	c, err := config.Open(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.Get()
	cfg.PeerListen = "127.0.0.1:17433"
	cfg.Endpoint = "https://127.0.0.1:17433"
	if err = c.Save(cfg); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(c.Home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	m, err := Open(c, s)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPeerTLSUsesCompactCurvesForTailscaleMTU(t *testing.T) {
	want := []tls.CurveID{tls.X25519, tls.CurveP256}
	got := PeerCurvePreferences()
	if !slices.Equal(got, want) {
		t.Fatalf("PeerCurvePreferences() = %v, want %v", got, want)
	}
	got[0] = tls.CurveP521
	if !slices.Equal(PeerCurvePreferences(), want) {
		t.Fatal("PeerCurvePreferences must return a fresh copy")
	}

	m := manager(t)
	var negotiated atomic.Uint32
	offered := make(chan []tls.CurveID, 4)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			negotiated.Store(uint32(r.TLS.CurveID))
		}
		w.WriteHeader(http.StatusOK)
	}))
	server.TLS = &tls.Config{
		Certificates: []tls.Certificate{m.TLS},
		MinVersion:   tls.VersionTLS13,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			offered <- slices.Clone(hello.SupportedCurves)
			return nil, nil
		},
	}
	server.StartTLS()
	defer server.Close()

	p := model.Peer{ID: m.Config.Get().NodeID, Endpoint: server.URL, Certificate: m.Certificate}
	regular, err := m.client(p)
	if err != nil {
		t.Fatal(err)
	}
	defer regular.CloseIdleConnections()
	for name, c := range map[string]*http.Client{"regular": regular} {
		cfg := c.Transport.(*http.Transport).TLSClientConfig
		if cfg.MinVersion != tls.VersionTLS13 || !slices.Equal(cfg.CurvePreferences, want) {
			t.Fatalf("%s TLS config: min=%#x curves=%v", name, cfg.MinVersion, cfg.CurvePreferences)
		}
	}
	if regular.Timeout != 25*time.Second {
		t.Fatal(regular.Timeout)
	}
	resp, err := regular.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if curves := <-offered; !slices.Equal(curves, want) {
		t.Fatalf("ClientHello curves = %v, want %v", curves, want)
	}
	if tls.CurveID(negotiated.Load()) != tls.X25519 {
		t.Fatalf("negotiated curve = %v, want %v", tls.CurveID(negotiated.Load()), tls.X25519)
	}
}

func TestPairedJSONHeaderGateBoundsWaitToClientTimeout(t *testing.T) {
	m := manager(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stopAccept := make(chan struct{})
	var connsMu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			connsMu.Lock()
			conns = append(conns, c)
			connsMu.Unlock()
		}
	}()
	t.Cleanup(func() {
		close(stopAccept)
		ln.Close()
		connsMu.Lock()
		for _, c := range conns {
			c.Close()
		}
		connsMu.Unlock()
	})
	_ = stopAccept

	p := model.Peer{ID: m.Config.Get().NodeID, Endpoint: "https://" + ln.Addr().String(), Certificate: m.Certificate, PairID: model.ID()}
	c, err := m.clientsFor(p)
	if err != nil {
		t.Fatal(err)
	}
	c.regular.Timeout = 250 * time.Millisecond

	start := time.Now()
	errs := make(chan error, 3)
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- m.CallChat(t.Context(), p, map[string]string{"action": "list"}, nil)
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	close(errs)
	for err := range errs {
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded from bounded gate+request timeout, got %v", err)
		}
	}
	if elapsed >= 700*time.Millisecond {
		t.Fatalf("concurrent callers stacked past single client timeout: took %v (timeout=250ms)", elapsed)
	}
}
