package app

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/store"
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

func TestConcurrentPairingConvergesOnOneRequest(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	if a.cfg.Get().NodeID > b.cfg.Get().NodeID {
		a, b = b, a
	}
	both := make(chan struct{})
	var starts atomic.Int32
	for _, n := range []*testNode{a, b} {
		n.app.Peers.OpenWindow()
		pairingProxy(t, n, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v2/pair/start" {
				if starts.Add(1) == 2 {
					close(both)
				}
				select {
				case <-both:
				case <-r.Context().Done():
					return
				}
			}
			n.app.remote(w, r)
		})
	}
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = a.app.Peers.Begin(t.Context(), b.cfg.Get().Endpoint) })
	wg.Go(func() { _, _ = b.app.Peers.Begin(t.Context(), a.cfg.Get().Endpoint) })
	wg.Wait()
	v, _ := a.app.Peers.Pending()
	w, _ := b.app.Peers.Pending()
	if v.ID == "" || !v.Outgoing || w.Outgoing || v.ID != w.ID || v.Number != w.Number || v.Approved || w.Approved {
		t.Fatal("no common comparison")
	}
	if _, err := b.app.Peers.Approve(t.Context(), w.ID, false); err != nil {
		t.Fatal(err)
	}
	if done, err := a.app.Peers.Approve(t.Context(), v.ID, false); err != nil || !done.Paired {
		t.Fatal("did not pair after comparison", err)
	}
}

func TestPairConfirmationAfterReceiverResetAllowsFreshComparison(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	a.app.Peers.OpenWindow()
	b.app.Peers.OpenWindow()
	v, err := a.app.Peers.Begin(t.Context(), b.cfg.Get().Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	b.app.Peers.ResetPairing()
	if _, err := a.app.Peers.Approve(t.Context(), v.ID, false); err == nil {
		t.Fatal("expired request remained active")
	}
	a.app.Peers.OpenWindow()
	b.app.Peers.OpenWindow()
	retry, err := a.app.Peers.Begin(t.Context(), b.cfg.Get().Endpoint)
	if err != nil || retry.ID == v.ID || retry.Approved {
		t.Fatal("fresh comparison unavailable", err)
	}
}

func TestPairConfirmationRecoveryAfterAcknowledgementLoss(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	var confirmations atomic.Int32
	pairingProxy(t, b, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/pair/confirm" && confirmations.Add(1) == 2 {
			// Persist the commit but lose its acknowledgement.
			b.app.remote(httptest.NewRecorder(), r)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		b.app.remote(w, r)
	})
	a.app.Peers.OpenWindow()
	b.app.Peers.OpenWindow()
	req, err := a.app.Peers.Begin(t.Context(), b.cfg.Get().Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.app.Peers.Approve(t.Context(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	waiting, err := a.app.Peers.Approve(t.Context(), req.ID, false)
	if err != nil || !waiting.Finalizing || waiting.Paired {
		t.Fatal("unknown acknowledgement reported completed", err)
	}
	if _, err := a.app.Peers.Get(b.cfg.Get().NodeID); err != store.ErrNotFound {
		t.Fatal("published pending peer", err)
	}
	before, err := b.app.Peers.Get(a.cfg.Get().NodeID)
	if err != nil {
		t.Fatal(err)
	}
	b.app.Peers.ResetPairing()
	a.app.Peers.CloseWindow()
	recovered, err := peer.Open(a.cfg, a.app.Store)
	if err != nil {
		t.Fatal(err)
	}
	v, _ := recovered.Pending()
	if v.ID != req.ID || !v.Finalizing {
		t.Fatal("missing recovery record")
	}
	result, err := recovered.Approve(t.Context(), req.ID, false)
	if err != nil || !result.Paired || result.Finalizing {
		t.Fatal("failed to recover", err)
	}
	after, err := b.app.Peers.Get(a.cfg.Get().NodeID)
	if err != nil || after.PairID != before.PairID || after.Revision != before.Revision {
		t.Fatal("repeated commit changed relationship", err)
	}
	var sealed string
	if err := a.app.Store.Get("pair-finalizing", "outgoing", &sealed); err != store.ErrNotFound {
		t.Fatal("stale recovery record")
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
