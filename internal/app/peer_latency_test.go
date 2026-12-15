package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
)

func TestPeerChecksAllowSlowAuthenticatedConnections(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	var delay atomic.Int64
	slow := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/info" {
			timer := time.NewTimer(time.Duration(delay.Load()))
			defer timer.Stop()
			select {
			case <-r.Context().Done():
				return
			case <-timer.C:
			}
		}
		b.app.remote(w, r)
	}))
	slow.TLS = &tls.Config{Certificates: []tls.Certificate{b.app.Peers.TLS}, MinVersion: tls.VersionTLS13, ClientAuth: tls.RequestClientCert}
	slow.StartTLS()
	defer slow.Close()
	c := b.cfg.Get()
	c.Endpoint = slow.URL
	if err := b.cfg.Save(c); err != nil {
		t.Fatal(err)
	}
	p := pairNodes(t, a, b)
	t.Run("slow-info-still-online", func(t *testing.T) {
		delay.Store(int64(2200 * time.Millisecond))
		w := httptest.NewRecorder()
		a.app.peersAPI(w, httptest.NewRequest(http.MethodGet, "/api/peers", nil))
		var rows []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0]["online"] != true {
			t.Fatalf("slow authenticated peer reported offline: %s; error=%v", w.Body.String(), err)
		}
	})
	t.Run("metadata-callback-budget", func(t *testing.T) {
		delay.Store(int64(6 * time.Second))
		c.Name = "slow peer renamed"
		if err := b.cfg.Save(c); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		b.app.syncPeers(ctx)
		updated, err := a.app.Peers.Get(p.ID)
		if err != nil || updated.Name != c.Name {
			t.Fatalf("slow verified callback did not update metadata: name=%q error=%v", updated.Name, err)
		}
	})
}

func TestPeersAPIProbesMultiplePeersConcurrently(t *testing.T) {
	a := newNode(t, &fakeExecutor{})
	mkSlowPeer := func() {
		b := newNode(t, &fakeExecutor{})
		slow := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/info" {
				time.Sleep(1100 * time.Millisecond)
			}
			b.app.remote(w, r)
		}))
		slow.TLS = &tls.Config{Certificates: []tls.Certificate{b.app.Peers.TLS}, MinVersion: tls.VersionTLS13, ClientAuth: tls.RequestClientCert}
		slow.StartTLS()
		t.Cleanup(slow.Close)
		c := b.cfg.Get()
		c.Endpoint = slow.URL
		if err := b.cfg.Save(c); err != nil {
			t.Fatal(err)
		}
		pairNodes(t, a, b)
	}
	mkSlowPeer()
	mkSlowPeer()

	start := time.Now()
	w := httptest.NewRecorder()
	a.app.peersAPI(w, httptest.NewRequest(http.MethodGet, "/api/peers", nil))
	elapsed := time.Since(start)
	var rows []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("expected 2 peers, got %s err=%v", w.Body.String(), err)
	}
	if elapsed >= 2000*time.Millisecond {
		t.Fatalf("expected concurrent peer probes (<2s for two 1.1s peers), took %v", elapsed)
	}
}

func TestPeersAPICachedSnapshotReturnsImmediately(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	var probed atomic.Int32
	slow := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/info" {
			probed.Add(1)
			time.Sleep(3 * time.Second)
		}
		b.app.remote(w, r)
	}))
	slow.TLS = &tls.Config{Certificates: []tls.Certificate{b.app.Peers.TLS}, MinVersion: tls.VersionTLS13, ClientAuth: tls.RequestClientCert}
	slow.StartTLS()
	defer slow.Close()
	c := b.cfg.Get()
	c.Endpoint = slow.URL
	if err := b.cfg.Save(c); err != nil {
		t.Fatal(err)
	}
	p := pairNodes(t, a, b)
	probed.Store(0)

	start := time.Now()
	w := httptest.NewRecorder()
	a.app.peersAPI(w, httptest.NewRequest(http.MethodGet, "/api/peers?cached=1", nil))
	elapsed := time.Since(start)
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("cached snapshot should not wait for peer probe, took %v", elapsed)
	}
	if probed.Load() != 0 {
		t.Fatalf("cached snapshot contacted peer %d times", probed.Load())
	}
	var rows []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0]["id"] != p.ID || rows[0]["cached"] != true {
		t.Fatalf("unexpected cached peers response: %s err=%v", w.Body.String(), err)
	}
}

type countingSlowAcceptListener struct {
	net.Listener
	delay   time.Duration
	accepts atomic.Int32
	mu      sync.Mutex
	conns   []net.Conn
}

func (l *countingSlowAcceptListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.accepts.Add(1)
	l.mu.Lock()
	l.conns = append(l.conns, c)
	l.mu.Unlock()
	if l.delay > 0 {
		return &slowPairConn{Conn: c, delay: l.delay}, nil
	}
	return c, nil
}

func (l *countingSlowAcceptListener) closeAccepted() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.conns {
		c.Close()
	}
	l.conns = nil
}

func TestPeerListenerMultiplexesConcurrentRequestsOverHTTP2(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	slowLn := &countingSlowAcceptListener{Listener: ln, delay: 150 * time.Millisecond}
	srv, wrapped := b.app.newPeerServer(slowLn)
	var mu sync.Mutex
	remotes := map[string]int{}
	protos := map[int]int{}
	origHandler := srv.Handler
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		remotes[r.RemoteAddr]++
		protos[r.ProtoMajor]++
		mu.Unlock()
		origHandler.ServeHTTP(w, r)
	})
	go srv.Serve(wrapped)
	t.Cleanup(func() { srv.Close() })

	cfg := b.cfg.Get()
	cfg.Endpoint = "https://" + ln.Addr().String()
	if err := b.cfg.Save(cfg); err != nil {
		t.Fatal(err)
	}
	p := pairNodes(t, a, b)
	// Do NOT pre-warm: verify 4 concurrent cold requests coalesce into 1 TCP+TLS
	// handshake via cold-warm gating and multiplex over HTTP/2.
	slowLn.accepts.Store(0)
	mu.Lock()
	clear(remotes)
	clear(protos)
	mu.Unlock()

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var reply conversation.Response
			errs <- a.app.Peers.CallChat(t.Context(), p, conversation.Request{Target: b.app.Chat.Target(), Action: "list"}, &reply)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal("concurrent cold h2 peer call failed:", err)
		}
	}
	if got := slowLn.accepts.Load(); got != 1 {
		t.Fatalf("expected 1 cold TLS accept for 4 concurrent requests, got %d", got)
	}

	// Simulate an immediate peer restart closing the idle HTTP/2 socket, then
	// verify the next concurrent burst still coalesces into 1 fresh TLS accept.
	slowLn.closeAccepted()
	time.Sleep(50 * time.Millisecond)
	slowLn.accepts.Store(0)
	errs = make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var reply conversation.Response
			errs <- a.app.Peers.CallChat(t.Context(), p, conversation.Request{Target: b.app.Chat.Target(), Action: "list"}, &reply)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal("concurrent reconnect h2 peer call failed:", err)
		}
	}
	if got := slowLn.accepts.Load(); got != 1 {
		t.Fatalf("expected 1 TLS accept after peer disconnect for 4 concurrent requests, got %d", got)
	}

	// Prepare a real peer-owned conversation and stream a real PNG (Probe=false)
	// so receivePeerImage exercises ResponseController deadlines and ReceivePeerImage over HTTP/2.
	var prepared conversation.Response
	if err := a.app.Peers.CallChat(t.Context(), p, conversation.Request{Target: b.app.Chat.Target(), Action: "prepare", Operation: model.ID()}, &prepared); err != nil || prepared.Conversation == nil {
		t.Fatalf("prepare peer conversation over HTTP/2 failed: resp=%+v err=%v", prepared, err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	payload := pngBuf.Bytes()
	sum := sha256.Sum256(payload)
	var imgReply peerImageReply
	header := peerImageHeader{Conversation: prepared.Conversation.ID, ID: model.ID(), Name: "h2.png", Digest: hex.EncodeToString(sum[:]), Size: len(payload)}
	if err := a.app.Peers.SendChatImage(t.Context(), p, header, bytes.NewReader(payload), len(payload), &imgReply); err != nil {
		t.Fatal("SendChatImage over HTTP/2 failed:", err)
	}
	if imgReply.Error != nil || imgReply.Image.ID == "" || imgReply.Image.Size != len(payload) {
		t.Fatalf("unexpected HTTP/2 SendChatImage reply: %+v", imgReply)
	}

	mu.Lock()
	h2Count := protos[2]
	sockCount := len(remotes)
	mu.Unlock()
	if h2Count < 10 {
		t.Fatalf("expected >=10 HTTP/2.0 requests (4 cold + 4 reconnect + prepare + image upload), got %d (protos=%+v)", h2Count, protos)
	}
	if sockCount > 3 {
		t.Fatalf("expected <=3 sockets (1 cold regular + 1 reconnect regular + 1 upload), got %d", sockCount)
	}

	// Verify HTTP/1.1 fallback works against a peer server without ALPN "h2"
	// and does not serialize a second concurrent request behind a blocked first one.
	cNode := newNode(t, &fakeExecutor{})
	h1Blocked := make(chan struct{})
	h1Release := make(chan struct{})
	var h1Count atomic.Int32
	h1Srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/chat" && h1Count.Add(1) == 1 {
			close(h1Blocked)
			select {
			case <-h1Release:
			case <-r.Context().Done():
				return
			}
		}
		cNode.app.remote(w, r)
	}))
	h1Srv.TLS = &tls.Config{Certificates: []tls.Certificate{cNode.app.Peers.TLS}, MinVersion: tls.VersionTLS13, ClientAuth: tls.RequestClientCert}
	h1Srv.StartTLS()
	defer h1Srv.Close()
	cCfg := cNode.cfg.Get()
	cCfg.Endpoint = h1Srv.URL
	if err := cNode.cfg.Save(cCfg); err != nil {
		t.Fatal(err)
	}
	pH1 := pairNodes(t, a, cNode)
	firstDone := make(chan error, 1)
	go func() {
		var h1Reply conversation.Response
		firstDone <- a.app.Peers.CallChat(t.Context(), pH1, conversation.Request{Target: cNode.app.Chat.Target(), Action: "list"}, &h1Reply)
	}()
	select {
	case <-h1Blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("first HTTP/1.1 fallback request never reached server")
	}
	var secondReply conversation.Response
	secondCtx, cancelSecond := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancelSecond()
	secondErr := a.app.Peers.CallChat(secondCtx, pH1, conversation.Request{Target: cNode.app.Chat.Target(), Action: "list"}, &secondReply)
	close(h1Release)
	if secondErr != nil {
		t.Fatal("second concurrent HTTP/1.1 fallback call blocked behind first:", secondErr)
	}
	if err := <-firstDone; err != nil {
		t.Fatal("first HTTP/1.1 fallback peer call failed:", err)
	}
}

func TestPeerChatDisabledListenerReportsLocalNetworkError(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	_ = pairNodes(t, a, b)
	cfg := a.cfg.Get()
	cfg.PeerListen = ""
	if err := a.cfg.Save(cfg); err != nil {
		t.Fatal(err)
	}
	_, err := (chatRouter{a.app}).Call(t.Context(), conversation.Request{Target: b.app.Chat.Target(), Action: "list"})
	pub := conversation.PublicError(err)
	if pub == nil || pub.Code != "forbidden" || pub.MessageKey != "err.app.peer_listen_disabled" {
		t.Fatalf("expected forbidden/err.app.peer_listen_disabled when PeerListen is empty, got %+v (err=%v)", pub, err)
	}
}
