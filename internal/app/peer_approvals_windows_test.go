//go:build windows

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type pendingApprovalRuntime struct {
	alternateWorkspaceRuntime
	cancelled atomic.Value
}

func (rt *pendingApprovalRuntime) Cancel(_ context.Context, _ conversation.Binding, run string) error {
	rt.cancelled.Store(run)
	return nil
}

func (*pendingApprovalRuntime) Observe(context.Context, conversation.Binding, string, time.Time) (conversation.Observation, error) {
	return conversation.Observation{Accepted: true, Run: "running"}, nil
}

func changeRemoteApproval(t *testing.T, a, b *App, allow bool) model.Peer {
	t.Helper()
	in, err := b.Peers.Get(a.Chat.Target().Node)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"id": in.ID, "revision": in.Revision,
		"allow_chat": true, "allow_execute": true, "allow_approve": allow})
	w := httptest.NewRecorder()
	b.peersAPI(w, httptest.NewRequest("POST", "/api/peers", bytes.NewReader(raw)))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	p, err := b.Peers.Get(in.ID)
	if err != nil || p.Approve != allow || p.Revision == in.Revision {
		t.Fatalf("permission not updated: allow=%v, err=%v", p.Approve, err)
	}
	return p
}

func setupPeerApproval(t *testing.T, author string) (*App, *App, wire.Request) {
	t.Helper()
	return setupPeerApprovalWithRuntime(t, author, &pendingApprovalRuntime{})
}

func setupPeerApprovalWithRuntime(t *testing.T, author string, rt *pendingApprovalRuntime) (*App, *App, wire.Request) {
	t.Helper()
	left, right := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	a, b := left.app, right.app
	_ = b.Chat.Close()
	files, err := b.chatRuntime.Workspace()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = files.RuntimeStopped() })
	if err := files.Configure(true, "policy"); err != nil {
		t.Fatal(err)
	}
	rt.files = files
	b.Chat = conversation.New(b.Config.Get().NodeID, b.Store, rt)
	b.Chat.Start()
	target := pairNodes(t, left, right).ID
	in := changeRemoteApproval(t, a, b, true)
	msg := nodeChatRequest(target, "enqueue", "", model.ID())
	msg.Text, msg.Automation = "fixture", author == "automation"
	if author == "agent" {
		msg.DelegationDepth = 1
		msg.SourceRole = conversation.DefaultRole
		msg.DelegationID = model.ID()
	}
	reply, err := a.enqueueNodeChat(t.Context(), msg, nil)
	if err != nil {
		t.Fatal(err)
	}
	await(t, "human turn", func() bool { return rt.sends.Load() == 1 })
	scope := workspace.Scope{Conversation: reply.Conversation.ID, Turn: reply.Turn.ID, Policy: "policy",
		Source: in.ID + "." + in.PairID, Grant: in.ExecutionGrant(), DelegationDepth: msg.DelegationDepth}
	if err := files.AcquireTurnScope(scope); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = files.ReleaseTurn(scope.Turn, true) })
	call := model.ID()
	if _, err := files.Begin(workspace.Begin{ID: call, Scope: scope, Tool: "exec_command", Summary: "inspect", Fingerprint: "fixture"}); err != nil {
		t.Fatal(err)
	}
	ext := t.TempDir()
	res, err := files.StartExec(t.Context(), workspace.ExecStartRequest{CallID: call, Command: `Get-ChildItem "` + ext + `"`,
		Escalated: true, EscalationReason: "Inspect folder", ExternalPaths: []string{ext}})
	if err != nil || res.Status != "approval_required" {
		t.Fatal(res.Status, err)
	}
	return a, b, wire.Request{Action: "approve_tool", Target: b.Chat.Target(), Conversation: scope.Conversation,
		Operation: msg.Operation, ApprovalID: res.ApprovalID, Decision: "deny"}
}

func TestPeerApprovalHumanDesktopOnly(t *testing.T) {
	a, b, r := setupPeerApproval(t, "user")
	ctx := t.Context()
	desktop := desktopChatRouter{a}
	list := wire.Request{Action: "pending_approvals", Target: a.Chat.Target()}
	inbox, err := desktop.Call(ctx, list)
	if err != nil || len(inbox.PendingApprovals) != 1 {
		t.Fatalf("missing navigation: %+v %v", inbox.PendingApprovals, err)
	}
	hint := inbox.PendingApprovals[0]
	if hint.Details != nil || hint.SourceNode != list.Target.Node || hint.Operation != r.Operation ||
		hint.Target != r.Target || hint.Approval != r.ApprovalID || hint.Conversation != r.Conversation {
		t.Fatalf("wrong navigation: %+v", hint)
	}
	detail := wire.Request{Action: "approval_details", Target: b.Chat.Target(), Conversation: r.Conversation}
	view, err := desktop.Call(ctx, detail)
	if err != nil || len(view.PendingApprovals) != 1 {
		t.Fatalf("missing card: %+v %v", view.PendingApprovals, err)
	}
	card := view.PendingApprovals[0].Details
	if card == nil || card.CanSession || card.CanAlways || card.CommandPreview == "" || card.Reason == "" || card.ID != r.ApprovalID {
		t.Fatalf("invalid remote choices: %+v", card)
	}
	for _, req := range []wire.Request{detail, r, {Action: "pending_approvals", Target: b.Chat.Target()}} {
		if _, err := (chatRouter{a}).Call(ctx, req); err == nil {
			t.Fatalf("ordinary route accepted %s", req.Action)
		}
	}
	for _, edit := range []func(*wire.Request){
		func(q *wire.Request) { q.Operation = model.ID() }, func(q *wire.Request) { q.Conversation = model.ID() },
		func(q *wire.Request) { q.ApprovalID = model.ID() }, func(q *wire.Request) { q.Decision = "allow_session" },
		func(q *wire.Request) { q.Decision = "allow_always" }, func(q *wire.Request) { q.Operation = "" },
	} {
		bad := r
		edit(&bad)
		if _, err := desktop.Call(ctx, bad); err == nil {
			t.Fatal("accepted mismatched decision")
		}
	}
	if _, err := desktop.Call(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := desktop.Call(ctx, r); err == nil {
		t.Fatal("duplicate remote decision accepted")
	}
	if _, err := (desktopChatRouter{b}).Call(ctx, r); err == nil {
		t.Fatal("duplicate local decision accepted")
	}
	if inbox, err = desktop.Call(ctx, list); err != nil || len(inbox.PendingApprovals) != 0 {
		t.Fatal("resolved ticket remained visible", err)
	}
}

func TestPeerApprovalTogglePreservesLocalTicket(t *testing.T) {
	a, b, r := setupPeerApproval(t, "user")
	before, _ := b.Peers.Get(a.Chat.Target().Node)
	for _, enable := range []bool{false, true} {
		p := changeRemoteApproval(t, a, b, enable)
		if p.ExecutionGrant() != before.ExecutionGrant() {
			t.Fatal("approval setting changed execution grant")
		}
		if _, err := (desktopChatRouter{a}).Call(t.Context(), r); err == nil {
			t.Fatal("old remote card still actionable")
		}
	}
	if _, err := (desktopChatRouter{b}).Call(t.Context(), r); err != nil {
		t.Fatal("local decision failed", err)
	}
}

func TestPeerApprovalExcludesDelegationAndAutomation(t *testing.T) {
	for _, author := range []string{"agent", "automation"} {
		t.Run(author, func(t *testing.T) {
			a, b, r := setupPeerApproval(t, author)
			desktop := desktopChatRouter{a}
			if inbox, err := desktop.Call(t.Context(), wire.Request{Target: a.Chat.Target(), Action: "pending_approvals"}); err != nil || len(inbox.PendingApprovals) > 0 {
				t.Fatal("non-human operation exposed", err)
			}
			if _, err := desktop.Call(t.Context(), r); err == nil {
				t.Fatal("remote decision accepted")
			}
			if _, err := (desktopChatRouter{b}).Call(t.Context(), r); err != nil {
				t.Fatal("local decision failed", err)
			}
		})
	}
}

func TestPeerApprovalConcurrentLocalAndRemoteDecideOnce(t *testing.T) {
	a, b, r := setupPeerApproval(t, "user")
	errs := make(chan error, 2)
	for _, node := range []*App{a, b} {
		go func() {
			q := r
			if node == a {
				q.Decision = "allow_once"
			}
			_, err := (desktopChatRouter{node}).Call(t.Context(), q)
			errs <- err
		}()
	}
	if x, y := <-errs, <-errs; (x == nil) == (y == nil) {
		t.Fatalf("expected exactly one decision: %v %v", x, y)
	}
}

func TestPeerApprovalDifferentPairedDesktopCannotSeeOrDecide(t *testing.T) {
	a, b, r := setupPeerApproval(t, "user")
	third := newNode(t, &fakeExecutor{})
	pairNodes(t, third, &testNode{app: b, cfg: b.Config})
	changeRemoteApproval(t, third.app, b, true)
	other := desktopChatRouter{third.app}
	detail := wire.Request{Action: "approval_details", Target: r.Target, Conversation: r.Conversation}
	for _, query := range []wire.Request{detail, {Action: "pending_approvals", Target: third.app.Chat.Target()}} {
		if inbox, err := other.Call(t.Context(), query); err != nil || len(inbox.PendingApprovals) != 0 {
			t.Fatal("another pairing saw an approval", err)
		}
	}
	if _, err := other.Call(t.Context(), r); err == nil {
		t.Fatal("another pairing decided the ticket")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	desktop := desktopChatRouter{a}
	if _, err := desktop.Call(ctx, r); err == nil || wire.PublicError(err).Code != "unknown" {
		t.Fatalf("disconnected decision: %v", err)
	}
	if view, err := desktop.Call(t.Context(), detail); err != nil || len(view.PendingApprovals) != 1 {
		t.Fatal("interrupted decision retried during read", err)
	}
	r.Decision = "allow_once"
	if _, err := desktop.Call(t.Context(), r); err != nil {
		t.Fatal(err)
	}
}

func TestGroupRejoinInvalidatesRealPendingApproval(t *testing.T) {
	rt := &pendingApprovalRuntime{}
	a, b, r := setupPeerApprovalWithRuntime(t, "user", rt)
	files := b.chatRuntime.CurrentWorkspace()
	left := &testNode{app: a, cfg: a.Config}
	third := newNode(t, &fakeExecutor{})
	pairNodes(t, left, third)
	waitRelation(t, b, third.app, true)
	old := waitRelation(t, b, a, true)
	connectB := offline(t, b)
	removeMember(t, third.app, a)
	waitUngrouped(t, a)
	pairNodes(t, third, left)
	offline(t, third.app)
	pending := files.PendingApprovals(r.Conversation, "")
	if len(pending) != 1 || pending[0].Approval.ID != r.ApprovalID || rt.cancelled.Load() != nil {
		t.Fatal("expected the original pending ticket and active turn before reconnect")
	}
	connectB()
	next := waitRelation(t, b, a, true)
	if next.PairID == old.PairID || next.ExecutionGrant() == old.ExecutionGrant() || next.Execute || next.Approve {
		t.Fatal("grant carried over")
	}
	if len(files.PendingApprovals(r.Conversation, "")) != 0 {
		t.Fatal("old approval still pending after replacement")
	}
	op, err := files.Operation(pending[0].ID)
	if err != nil || op.Approval == nil || op.Approval.Status != "cancelled" || op.Detail != "not_authorized" {
		t.Fatal("approval was not actively revoked", err, op.Detail)
	}
	await(t, "old generation cancelled", func() bool { return rt.cancelled.Load() == pending[0].Scope.Turn })
	changeRemoteApproval(t, a, b, true)
	for _, node := range []*App{a, b} {
		if _, err := (desktopChatRouter{node}).Call(t.Context(), r); err == nil {
			t.Fatal("old approval accepted")
		}
	}
}
