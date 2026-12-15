package app

import (
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Delay the first TLS record after net/http has installed its handshake deadline.
type delayedPairListener struct {
	net.Listener
	accepted atomic.Int32
}

func (l *delayedPairListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	switch l.accepted.Add(1) {
	case 1, 2: // certificate discovery and the pinned start request
		return &slowPairConn{Conn: c, delay: 8 * time.Second}, nil
	case 3: // confirmation
		return &slowPairConn{Conn: c, delay: 11 * time.Second}, nil
	}
	return c, nil
}

type slowPairConn struct {
	net.Conn
	once  sync.Once
	delay time.Duration
}

func (c *slowPairConn) Read(p []byte) (int, error) {
	c.once.Do(func() { time.Sleep(c.delay) })
	return c.Conn.Read(p)
}

func TestPairAcrossSlowTLSConnections(t *testing.T) {
	if testing.Short() {
		t.Skip("exercises actual peer handshake deadlines")
	}
	t.Parallel()
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv, wrapped := b.app.newPeerServer(&delayedPairListener{Listener: ln})
	confirmations := make(chan string, 2)
	handler := srv.Handler
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/pair/confirm" {
			confirmations <- r.RemoteAddr
		}
		handler.ServeHTTP(w, r)
	})
	go srv.Serve(wrapped)
	t.Cleanup(func() { srv.Close() })
	cfg := b.cfg.Get()
	cfg.Endpoint = "https://" + ln.Addr().String()
	if err := b.cfg.Save(cfg); err != nil {
		t.Fatal(err)
	}
	a.app.Peers.OpenWindow()
	b.app.Peers.OpenWindow()
	v, err := a.app.Peers.Begin(t.Context(), cfg.Endpoint)
	if err != nil {
		t.Fatal("start", err)
	}
	incoming, _ := b.app.Peers.Pending()
	if incoming.ID != v.ID || len(v.Number) != 6 || incoming.Number != v.Number {
		t.Fatal("comparison mismatch")
	}
	if _, err := b.app.Peers.Approve(t.Context(), incoming.ID, false); err != nil {
		t.Fatal("accept", err)
	}
	if paired, err := a.app.Peers.Approve(t.Context(), v.ID, false); err != nil || !paired.Paired {
		t.Fatal("confirm", err)
	}
	if len(confirmations) != 2 || <-confirmations != <-confirmations {
		t.Fatal("prepare and commit did not use the same TLS connection")
	}
	for _, nodes := range [][2]*testNode{{a, b}, {b, a}} {
		if p, err := nodes[0].app.Peers.Get(nodes[1].cfg.Get().NodeID); err != nil || !p.Chat || p.Execute {
			t.Fatal("unexpected trust after pairing", err)
		}
	}
}
