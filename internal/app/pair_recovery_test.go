package app

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
)

func pairingProxy(t *testing.T, n *testNode, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{n.app.Peers.TLS}, MinVersion: tls.VersionTLS13, ClientAuth: tls.RequestClientCert}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	c := n.cfg.Get()
	c.Endpoint = srv.URL
	if err := n.cfg.Save(c); err != nil {
		t.Fatal(err)
	}
}

func dropFirstJoinAcknowledgement(t *testing.T, b *testNode) *atomic.Int32 {
	t.Helper()
	var commits atomic.Int32
	pairingProxy(t, b, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v4/group/join/commit" && commits.Add(1) == 1 {
			rec := httptest.NewRecorder()
			b.app.remote(rec, r)
			if rec.Code != 200 {
				t.Error(rec.Code)
			}
			panic(http.ErrAbortHandler)
		}
		b.app.remote(w, r)
	})
	return &commits
}

func TestJoinCommitRecoveryAfterAcknowledgementLoss(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	commits := dropFirstJoinAcknowledgement(t, b)
	id := requestJoin(t, a, b)
	if err := a.app.Peers.Decide(t.Context(), id, false); err == nil {
		t.Fatal("missing unknown result")
	}
	if _, err := a.app.Peers.Get(b.cfg.Get().NodeID); err == nil {
		t.Fatal("published before confirmation")
	}
	first, err := b.app.Peers.Get(a.cfg.Get().NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.app.Peers.Decide(t.Context(), id, false); err != nil {
		t.Fatal(err)
	}
	other, err := a.app.Peers.Get(b.cfg.Get().NodeID)
	if err != nil || first.PairID != other.PairID || commits.Load() != 2 {
		t.Fatal("not idempotent", err)
	}
}

func TestJoinLateRequestPreservesUnconfirmedApproval(t *testing.T) {
	a, b, c := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	pairNodes(t, a, b)
	cancelled := make(chan struct{}, 1)
	pairingProxy(t, a, func(w http.ResponseWriter, r *http.Request) {
		a.app.remote(w, r)
		if r.URL.Path == "/v4/group/join/cancel" {
			cancelled <- struct{}{}
		}
	})
	slow, release := context.WithCancel(t.Context())
	defer release()
	pairingProxy(t, b, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v4/group/join/request" {
			rec := httptest.NewRecorder()
			b.app.remote(rec, r)
			<-slow.Done()
			w.WriteHeader(rec.Code)
			return
		}
		b.app.remote(w, r)
	})
	commits := dropFirstJoinAcknowledgement(t, c)
	c.app.Peers.Candidates = func(context.Context, string) ([]network.Device, error) {
		return []network.Device{{Endpoint: a.cfg.Get().Endpoint, Online: true}, {Endpoint: b.cfg.Get().Endpoint, Online: true}}, nil
	}
	rows, err := c.app.Peers.Discover(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Online != 2 {
		t.Fatal("discovery", rows, err)
	}
	done := make(chan error, 1)
	go func() { done <- c.app.Peers.Join(t.Context(), rows[0].GroupID) }()
	var id string
	await(t, "both members received request", func() bool {
		x, _ := a.app.Peers.View()
		y, _ := b.app.Peers.View()
		if len(x.Pending) != 1 || len(y.Pending) != 1 {
			return false
		}
		id = x.Pending[0].RequestID
		return id == y.Pending[0].RequestID && x.Pending[0].Endpoint == c.cfg.Get().Endpoint
	})
	if err := a.app.Peers.Decide(t.Context(), id, false); err == nil {
		t.Fatal("first acknowledgement should be lost")
	}
	first, err := c.app.Peers.Get(a.cfg.Get().NodeID)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-cancelled:
		t.Fatal("late request cancelled an already committed join")
	case <-time.After(250 * time.Millisecond):
	}
	view, err := a.app.Peers.View()
	if err != nil || len(view.Pending) != 1 || view.Pending[0].RequestID != id {
		t.Fatal("lost retryable approval", err)
	}
	if err := a.app.Peers.Decide(t.Context(), id, false); err != nil {
		t.Fatal(err)
	}
	if p := waitRelation(t, a.app, c.app, true); p.PairID != first.PairID || commits.Load() != 2 {
		t.Fatal("retry changed relationship")
	}
	waitRelation(t, b.app, c.app, true)
}

func TestJoinRequestArrivingAfterMembershipSync(t *testing.T) {
	a, b, c := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	pairNodes(t, a, b)
	slow, release := context.WithCancel(t.Context())
	defer release()
	var arrived atomic.Bool
	pairingProxy(t, b, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v4/group/join/request" {
			arrived.Store(true)
			<-slow.Done()
		}
		b.app.remote(w, r)
	})
	c.app.Peers.Candidates = func(context.Context, string) ([]network.Device, error) {
		return []network.Device{{Endpoint: a.cfg.Get().Endpoint, Online: true}, {Endpoint: b.cfg.Get().Endpoint, Online: true}}, nil
	}
	rows, err := c.app.Peers.Discover(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Online != 2 {
		t.Fatal("discovery", rows, err)
	}
	done := make(chan error, 1)
	go func() { done <- c.app.Peers.Join(t.Context(), rows[0].GroupID) }()
	var id string
	await(t, "A received request while B is delayed", func() bool {
		view, _ := a.app.Peers.View()
		if !arrived.Load() || len(view.Pending) != 1 {
			return false
		}
		id = view.Pending[0].RequestID
		return true
	})
	if err := a.app.Peers.Decide(t.Context(), id, false); err != nil {
		t.Fatal(err)
	}
	waitRelation(t, b.app, c.app, true)
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if view, err := b.app.Peers.View(); err != nil || len(view.Pending) != 0 {
		t.Fatal("late request recreated a pending approval for a member", err)
	}

	// A new request at the same generation as B's tombstone must still reach B.
	leaveGroup(t, c.app)
	waitRelation(t, b.app, c.app, false)
	rejoin := requestJoin(t, b, c)
	if view, err := b.app.Peers.View(); err != nil || len(view.Pending) != 1 || view.Pending[0].RequestID != rejoin {
		t.Fatal("same-generation rejoin was ignored", err)
	}
}

func TestOrdinaryNodesUseSeparateBrowserSessions(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	one, _ := loginTestSession(t, a.app)
	two, _ := loginTestSession(t, b.app)
	if one.Name == two.Name {
		t.Fatal("cookie name collision")
	}
}

func TestPeerServeFailureAndSecondFailureBothRecover(t *testing.T) {
	a, _ := newRawTestApp(t, "127.0.0.1:0")
	a.peerRetryBase, a.peerRetryMax = 100*time.Millisecond, 100*time.Millisecond
	listeners := make(chan net.Listener, 3)
	a.peerListenFunc = func(ctx context.Context, network, address string) (net.Listener, error) {
		var lc net.ListenConfig
		l, err := lc.Listen(ctx, network, address)
		if err == nil {
			listeners <- l
		}
		return l, err
	}
	if _, err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	for range 2 {
		l := <-listeners
		await(t, "listening", func() bool { return a.PeerAddress() == l.Addr().String() })
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		await(t, "degraded", func() bool {
			addr, _, state, _ := a.peerListenSnapshot()
			return addr == "" && state == peerListenStateDegraded
		})
	}
	await(t, "recovered", func() bool { return a.PeerAddress() != "" })
}

type startupReadRuntime struct {
	automationChatRuntime
	ready atomic.Bool
}

func (rt *startupReadRuntime) PrepareRead(context.Context, conversation.Binding) (bool, error) {
	return rt.ready.Load(), nil
}
func TestPeerHistoryStartupReportedAsConnecting(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	_ = b.app.Chat.Close()
	rt := &startupReadRuntime{}
	b.app.Chat = conversation.New(b.cfg.Get().NodeID, b.app.Store, rt)
	b.app.Chat.Start()
	pairNodes(t, a, b)
	send, err := a.app.sendNodeChat(t.Context(), b.cfg.Get().NodeID, "", model.ID(), "hello")
	if err != nil {
		t.Fatal(err)
	}
	caller := chatRouter{a.app}
	req := conversation.Request{Target: b.app.Chat.Target(), Action: "history", Conversation: send.Conversation.ID}
	await(t, "startup state", func() bool {
		resp, e := caller.Call(t.Context(), req)
		return e != nil && resp.Connection == "connecting" && conversation.PublicError(e).MessageKey == "err.conv.runtime.starting_draft_kept"
	})
	rt.ready.Store(true)
	page, err := caller.Call(t.Context(), req)
	if err != nil || page.Page == nil || len(page.Page.Messages) != 1 || rt.sends.Load() != 1 {
		t.Fatal("history did not resume cleanly", err)
	}
}
