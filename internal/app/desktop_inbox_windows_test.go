//go:build windows

package app

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func (r *pendingApprovalRuntime) CurrentWorkspace() *workspace.Service { return r.files }

// Exercise a real pair, TLS transport and desktop watcher. Hold the inbox
// beyond the former 3 s cutoff, and hold approval hints even longer.
func TestTraySlowPeerDoesNotDelayOtherDesktopReads(t *testing.T) {
	a, b, decision := setupPeerApproval(t, "user")
	if !b.HasPendingApprovals() || a.HasPendingApprovals() {
		t.Fatal("only the executing device has a local approval before polling")
	}
	p, err := a.Peers.Get(decision.Target.Node)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan string, 2)
	mail, review := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inbox := r.URL.Path == "/v2/chat"
		gate := review
		if inbox {
			gate = mail
		}
		if calls.Add(1) <= 2 {
			started <- r.URL.Path
		}
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		case <-ctx.Done():
			return
		}
		if !inbox {
			b.remote(w, r)
			return
		}
		latest := wire.Conversation{Target: decision.Target, ID: decision.Conversation, ActivitySeq: 1, Unread: true}
		send(w, http.StatusOK, wire.Response{Target: wire.Target{Node: decision.Target.Node}, Inbox: &wire.Inbox{UnreadCount: 1, Latest: &latest}})
	}))
	server.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, Certificates: []tls.Certificate{b.Peers.TLS}}
	server.StartTLS()
	defer server.Close()
	defer cancel()
	p.Endpoint = server.URL
	if err := a.Store.Put("peer", p.ID, p); err != nil {
		t.Fatal(err)
	}
	a.Input.SetApprovalNotifier(func() {})
	defer a.Input.SetApprovalNotifier(nil)
	await(t, "both polls started", func() bool { return len(started) == 2 })
	if <-started == <-started {
		t.Fatal("same request scheduled twice")
	}
	desktop := desktopChatRouter{a}
	list := wire.Request{Action: "pending_approvals", Target: a.Chat.Target()}
	fast, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if _, err := desktop.Call(fast, list); err != nil || fast.Err() != nil || calls.Load() != 2 {
		t.Fatal("local desktop read waited for, or duplicated, background calls", err)
	}
	time.Sleep(3200 * time.Millisecond)
	close(mail)
	await(t, "inbox published with approvals still waiting", func() bool {
		count, _ := a.Input.InboxStatus()
		return count == 1
	})
	close(review)
	await(t, "approval published", func() bool {
		items, err := desktop.Call(t.Context(), list)
		return err == nil && len(items.PendingApprovals) == 1 && items.PendingApprovals[0].Approval == decision.ApprovalID && items.PendingApprovals[0].Details == nil
	})
	if !a.HasPendingApprovals() {
		t.Fatal("missing paired approval in tray")
	}
	if _, err := desktop.Call(t.Context(), decision); err != nil {
		t.Fatal(err)
	}
	if a.HasPendingApprovals() || b.HasPendingApprovals() {
		t.Fatal("tray still offers a resolved approval")
	}
	if result, err := desktop.Call(t.Context(), list); err != nil || len(result.PendingApprovals) != 0 {
		t.Fatal("resolved ticket remained visible", err)
	}
}
