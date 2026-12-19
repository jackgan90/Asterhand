package app

import (
	"crypto/tls"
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
	if l.accepted.Add(1) == 1 {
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

func slowGroupEndpoint(t *testing.T, n *testNode, path string) <-chan tls.CurveID {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv, wrapped := n.app.newPeerServer(&delayedPairListener{Listener: ln})
	curves := make(chan tls.CurveID, 4)
	handler := srv.Handler
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil && r.URL.Path == path {
			curves <- r.TLS.CurveID
		}
		handler.ServeHTTP(w, r)
	})
	go srv.Serve(wrapped)
	t.Cleanup(func() { srv.Close() })
	cfg := n.cfg.Get()
	cfg.Endpoint = "https://" + ln.Addr().String()
	if err := n.cfg.Save(cfg); err != nil {
		t.Fatal(err)
	}
	return curves
}

func TestJoinAcrossSlowTLSConnections(t *testing.T) {
	if testing.Short() {
		t.Skip("exercises actual peer handshake deadlines")
	}
	t.Parallel()
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	discover := slowGroupEndpoint(t, a, "/v4/group/discover")
	commit := slowGroupEndpoint(t, b, "/v4/group/join/commit")
	pairNodes(t, a, b)
	for path, curves := range map[string]<-chan tls.CurveID{"discover": discover, "commit": commit} {
		if len(curves) != 1 {
			t.Fatalf("expected one %s", path)
		}
		if curve := <-curves; curve != tls.X25519 {
			t.Fatalf("%s negotiated curve %v, want %v", path, curve, tls.X25519)
		}
	}
	for _, nodes := range [][2]*testNode{{a, b}, {b, a}} {
		if p, err := nodes[0].app.Peers.Get(nodes[1].cfg.Get().NodeID); err != nil || !p.Chat || p.Execute {
			t.Fatal("unexpected trust after join", err)
		}
	}
}

func TestPeerListenerNegotiatesCompactCurveForDefaultTLSClient(t *testing.T) {
	t.Parallel()
	b := newNode(t, &fakeExecutor{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv, wrapped := b.app.newPeerServer(ln)
	go srv.Serve(wrapped)
	t.Cleanup(func() { srv.Close() })

	conn, err := (&tls.Dialer{
		Config: &tls.Config{
			MinVersion:         tls.VersionTLS13,
			InsecureSkipVerify: true,
		},
	}).DialContext(t.Context(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if curve := conn.(*tls.Conn).ConnectionState().CurveID; curve != tls.X25519 {
		t.Fatalf("server negotiated curve %v with default Go client, want %v", curve, tls.X25519)
	}
}
