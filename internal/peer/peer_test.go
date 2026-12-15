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

func TestPairProbeHonorsCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	const address = "https://127.0.0.1:17433"
	if _, err := candidate(ctx, address); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled probe reported as certificate failure", err)
	}
	m := manager(t)
	m.OpenWindow()
	if _, err := m.Begin(ctx, address); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled start reported as identity failure", err)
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
			if err := m.NotifyMetadata(t.Context(), p, struct{}{}); err != nil {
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

func TestRejectCannotDiscardAnInFlightCommitAfterExpiry(t *testing.T) {
	m := manager(t)
	p := &pendingPair{view: PairView{ID: model.ID(), Outgoing: true, Approved: true, Expires: time.Now().Add(time.Minute)}}
	m.pair.current = p
	if err := m.beginFinalization(p); err != nil {
		t.Fatal(err)
	}
	p.view.Expires, p.sending = time.Now().Add(-time.Second), true
	view, err := m.Approve(t.Context(), p.view.ID, true)
	if err != nil || !view.Finalizing || m.pair.current != p {
		t.Fatal("reject dropped the outstanding commit", err)
	}
	var saved string
	if err := m.Store.Get("pair-finalizing", "outgoing", &saved); err != nil {
		t.Fatal("missing saved finalization", err)
	}
	p.sending = false
	if _, err = m.Approve(t.Context(), p.view.ID, true); err != nil || m.pair.current != nil {
		t.Fatal("cannot abandon an expired idle request", err)
	}
}

func TestOnlyOriginalOutgoingHandshakeMayFinishAfterWindowExpiry(t *testing.T) {
	m, other := manager(t), manager(t)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{other.TLS}}
	server.StartTLS()
	defer server.Close()
	reply := other.Self()
	reply.Endpoint = server.URL
	c, err := client(model.Peer{ID: reply.ID, Certificate: other.Certificate, Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseIdleConnections()
	resp, err := c.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	hello := PairHello{ID: model.ID(), Node: m.Self()}
	expired := time.Now().Add(-time.Second)
	m.pair.until = expired
	if _, err = m.Receive(resp.TLS, PairHello{ID: model.ID(), Node: reply}, expired); err == nil {
		t.Fatal("expired window accepted an incoming handshake")
	}
	for _, reset := range []func(){m.CloseWindow, m.ResetPairing, m.OpenWindow} {
		m.pair.starting = &hello
		reset()
		if _, err := m.compare(resp.TLS, hello, reply, true, time.Time{}); err == nil {
			t.Fatal("ignored explicit closure or replacement of the original window")
		}
	}
	m.pair.until, m.pair.starting = expired, &hello
	if v, err := m.compare(resp.TLS, hello, reply, true, time.Time{}); err != nil || v.ID != hello.ID || v.Number == "" {
		t.Fatal("original response lost at natural expiry", err)
	}
}

func TestExpiredOrMismatchedPairConfirmationFails(t *testing.T) {
	m := manager(t)
	m.pair.current = &pendingPair{view: PairView{ID: "test", Expires: time.Now().Add(time.Minute), Approved: true}, proof: "proof"}
	if ok, err := m.Finish(PairDecision{ID: "test", Proof: "other"}); ok || err == nil {
		t.Fatal("unbound confirmation accepted")
	}
	m.pair.current.view.Expires = time.Now().Add(-time.Second)
	if ok, err := m.Finish(PairDecision{ID: "test", Proof: "proof"}); ok || err == nil {
		t.Fatal("expired confirmation accepted")
	}
}
func TestDirectionalPermissionsAndRevocation(t *testing.T) {
	m := manager(t)
	p := model.Peer{ID: model.ID(), Chat: true, Revision: model.ID(), OutboundToken: model.ID(), InboundHash: model.Digest([]byte("incoming"))}
	if err := m.Save(p); err != nil {
		t.Fatal(err)
	}
	var stored model.Peer
	if err := m.Store.Get("peer", p.ID, &stored); err != nil || stored.OutboundToken == p.OutboundToken {
		t.Fatal("outbound token not sealed", err)
	}
	if err := m.Permissions(p.ID, p.Revision, false, true, false); err != nil {
		t.Fatal(err)
	}
	next, err := m.Authenticate("incoming")
	if err != nil || next.Execute || next.Chat {
		t.Fatal("execute must require chat")
	}
	if m.Permissions(p.ID, p.Revision, true, true, false) == nil {
		t.Fatal("stale grant")
	}
	if err := m.Permissions(p.ID, next.Revision, false, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Authenticate("incoming"); err == nil {
		t.Fatal("revoked token accepted")
	}
}

func TestPairCommitReplayOnlyAcknowledgesTheOriginalActivePair(t *testing.T) {
	m := manager(t)
	d := PairDecision{ID: model.ID(), From: model.ID(), Proof: model.ID(), Commit: true}
	p := &pendingPair{view: PairView{ID: d.ID, Expires: time.Now().Add(time.Minute), Approved: true}, target: model.Peer{ID: d.From, Chat: true, Revision: model.ID()}, proof: d.Proof}
	m.pair.current = p
	d.CheckOnly = true
	if ok, err := m.Finish(d); ok || err == nil {
		t.Fatal("status check created a pairing")
	}
	d.CheckOnly = false
	if ok, err := m.Finish(d); !ok || err != nil {
		t.Fatal("failed confirmation", err)
	}
	m.ResetPairing()
	d.CheckOnly = true
	if ok, err := m.Finish(d); !ok || err != nil {
		t.Fatal("lost completion after closing window", err)
	}
	if err := m.Permissions(d.From, p.target.Revision, false, false, true); err != nil {
		t.Fatal(err)
	}
	if ok, err := m.Finish(d); ok || err == nil {
		t.Fatal("replayed a revoked pairing")
	}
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

	if _, err := candidate(t.Context(), server.URL); err != nil {
		t.Fatal("candidate probe failed:", err)
	}
	if curves := <-offered; !slices.Equal(curves, want) {
		t.Fatalf("candidate ClientHello curves = %v, want %v", curves, want)
	}

	p := model.Peer{ID: m.Config.Get().NodeID, Endpoint: server.URL, Certificate: m.Certificate}
	regular, err := client(p)
	if err != nil {
		t.Fatal(err)
	}
	defer regular.CloseIdleConnections()
	pair, err := pairClient(p)
	if err != nil {
		t.Fatal(err)
	}
	defer pair.CloseIdleConnections()

	for name, c := range map[string]*http.Client{"regular": regular, "pair": pair} {
		cfg := c.Transport.(*http.Transport).TLSClientConfig
		if cfg.MinVersion != tls.VersionTLS13 || !slices.Equal(cfg.CurvePreferences, want) {
			t.Fatalf("%s TLS config: min=%#x curves=%v", name, cfg.MinVersion, cfg.CurvePreferences)
		}
	}
	if regular.Timeout != 25*time.Second || pair.Timeout != pairExchangeTimeout {
		t.Fatalf("timeouts regular=%s pair=%s want 25s/%s", regular.Timeout, pair.Timeout, pairExchangeTimeout)
	}

	resp, err := pair.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if curves := <-offered; !slices.Equal(curves, want) {
		t.Fatalf("pairClient ClientHello curves = %v, want %v", curves, want)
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
