package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/peer"
)

func TestSharedChatRequiresExplicitJoinAndRetainsAuthors(t *testing.T) {
	left, b, rt := pairedChatFixture(t)
	a := left.app
	target, origin := b.Chat.Target(), a.Chat.Target().Node
	remote := chatRouter{a}
	hello, err := remote.Call(t.Context(), conversation.Request{Action: "hello"})
	if err != nil || len(hello.Nodes) != 2 {
		t.Fatal(hello.Nodes, err)
	}
	for _, n := range hello.Nodes {
		if len(n.Roles) != 1 || n.Roles[0].Role != target.Role || !n.Roles[0].Default {
			t.Fatal(n)
		}
	}
	created, err := a.sendNodeChat(t.Context(), target.Node, "", model.ID(), "from A")
	if err != nil {
		t.Fatal(err)
	}
	id := created.Conversation.ID
	first := readSubmission(t, rt)
	read := conversation.Request{Action: "history", Target: target, Conversation: id}
	join := conversation.Request{Action: "enqueue", Target: target, Conversation: id, Operation: model.ID(), Text: "from B"}
	for _, action := range []string{"enqueue", "submit"} {
		join.Action = action
		if _, err = b.Chat.Call(t.Context(), join); err == nil || conversation.PublicError(err).Code != "forbidden" {
			t.Fatalf("implicit join %s: %v", action, err)
		}
	}
	join.Action, join.JoinShared = "enqueue", true
	if _, err = remote.Call(t.Context(), join); err == nil {
		t.Fatal("peer claimed local join")
	}
	reply, err := b.Chat.Call(t.Context(), join)
	if err != nil || reply.Turn == nil || reply.Turn.AuthorNode != target.Node {
		t.Fatal("explicit join", reply.Turn, err)
	}
	second := readSubmission(t, rt)
	if second.Source != "" || first.Source == "" {
		t.Fatal("lost trust boundary")
	}
	// The shared runtime uses one timeline. Both readers must see the same
	// authors even after a restart and regardless of who opened the history.
	rt.messages = []conversation.Message{
		{ID: model.ID(), Role: "user", Turn: first.ID, Blocks: []conversation.Block{{Type: "text", Text: "from A"}}},
		{ID: model.ID(), Role: "assistant", Turn: first.ID, Blocks: []conversation.Block{{Type: "text", Text: "reply"}}},
		{ID: model.ID(), Role: "user", Turn: second.ID, Blocks: []conversation.Block{{Type: "text", Text: "from B"}}},
	}
	verify := func(r conversation.Response, err error) {
		t.Helper()
		if err != nil || r.Conversation == nil || r.Page == nil || len(r.Page.Messages) != 3 {
			t.Fatal("read", r.Conversation, r.Page, err)
		}
		c, m := r.Conversation, r.Page.Messages
		if !c.Shared || c.SourceNode != origin || c.AccessClosed || c.Target != target || c.Delegated {
			t.Fatal(c)
		}
		if m[0].AuthorNode != origin || m[0].AuthorKind != "user" || m[1].AuthorRole != target.Role || m[1].AuthorKind != "assistant" || m[2].AuthorNode != target.Node {
			t.Fatal(m)
		}
		body, _ := json.Marshal(r)
		if strings.Contains(string(body), first.Source) {
			t.Fatal("leaked pairing identity")
		}
	}
	verify(remote.Call(t.Context(), read))
	verify(b.Chat.Call(t.Context(), read))
	if _, err = remote.Call(t.Context(), conversation.Request{Action: "cancel", Target: target, Conversation: id, Operation: join.Operation}); err == nil || conversation.PublicError(err).Code != "forbidden" {
		t.Fatal("A cancelled B's reply", err)
	}
	await(t, "local turn finished", func() bool {
		_, turn, e := b.Chat.OperationStatus(join.Operation)
		return e == nil && turn != nil && turn.Persistence == "saved"
	})
	if err = b.Chat.Close(); err != nil {
		t.Fatal(err)
	}
	b.Chat = conversation.New(target.Node, b.Store, rt)
	b.Chat.Start()
	verify(b.Chat.Call(t.Context(), read))
	changeIncoming(t, b, a, false, false)
	closed, err := b.Chat.Call(t.Context(), read)
	if err != nil || !closed.Conversation.AccessClosed {
		t.Fatal(closed.Conversation, err)
	}
	join.Operation = model.ID()
	if _, err = b.Chat.Call(t.Context(), join); err == nil {
		t.Fatal("joined a closed chat")
	}
	changeIncoming(t, b, a, true, false)
	verify(b.Chat.Call(t.Context(), read))
	checkReplacedPairing(t, a, b, read, join)
}

func checkReplacedPairing(t *testing.T, a, b *App, read, join conversation.Request) {
	t.Helper()
	historyScope := func() string {
		hello, err := (chatRouter{a}).Call(t.Context(), conversation.Request{Action: "hello"})
		if err != nil {
			t.Fatal(err)
		}
		for _, node := range hello.Nodes {
			if node.Node == b.Chat.Target().Node && node.HistoryScope != "" {
				return node.HistoryScope
			}
		}
		t.Fatal("missing remote history scope")
		return ""
	}
	before := historyScope()
	old := waitRelation(t, b, a, true)
	leaveGroup(t, a)
	waitRelation(t, b, a, false)
	peer := pairNodes(t, &testNode{app: b, cfg: b.Config}, &testNode{app: a, cfg: a.Config})
	if peer.PairID == old.PairID {
		t.Fatal("relationship reused")
	}
	if before == historyScope() {
		t.Fatal("history scope survived a new membership")
	}
	r, err := b.Chat.Call(t.Context(), read)
	if err != nil || r.Conversation == nil || !r.Conversation.AccessClosed || !r.Conversation.Shared {
		t.Fatal("a replacement pairing revived a shared conversation", err)
	}
	if _, err = b.peerConversation(t.Context(), peer, read); err == nil {
		t.Fatal("replacement pairing read the previous history")
	}
	join.Operation = model.ID()
	if _, err = b.Chat.Call(t.Context(), join); err == nil {
		t.Fatal("replacement pairing allowed a join")
	}
}

func TestSharedChatRelationshipAndAutomation(t *testing.T) {
	left, b, rt := pairedChatFixture(t)
	a := left.app
	target, origin := b.Chat.Target(), a.Chat.Target().Node
	_, token := grantTestAutomation(t, b, []string{"read", "execute"}, map[string][]string{"conversations": {"*"}})
	send := func(id string, join bool) bool {
		t.Helper()
		input := automation.ConversationSend{ID: id, Text: "local automation", JoinShared: join}
		return testAutomationCall(b, token, "conversations_send", operations.NewID(time.Now()), input).Error == nil
	}
	private, err := b.Chat.Call(t.Context(), conversation.Request{Action: "prepare", Target: target, Operation: model.ID()})
	if err != nil || !send(private.Conversation.ID, false) {
		t.Fatal(err)
	}
	readSubmission(t, rt)
	message := roleChatRequest(target.Node, "default", "enqueue", "", "agent_"+model.ID())
	message.DelegationDepth, message.SourceRole, message.DelegationID, message.Text = 1, conversation.DefaultRole, model.ID(), "check CI"
	remote, err := a.enqueueNodeChat(t.Context(), message, nil)
	if err != nil {
		t.Fatal(err)
	}
	readSubmission(t, rt)
	id := remote.Conversation.ID
	list := func(relation string) []conversation.Conversation {
		t.Helper()
		r, e := b.Chat.Call(t.Context(), conversation.Request{Action: "list", Target: target, RelationNode: relation})
		if e != nil {
			t.Fatal(e)
		}
		return r.Conversations
	}
	if all := list(""); len(all) != 2 {
		t.Fatal(all)
	}
	if local := list(target.Node); len(local) != 1 || local[0].Shared || local[0].ID != private.Conversation.ID {
		t.Fatal(local)
	}
	if shared := list(origin); len(shared) != 1 || shared[0].ID != id || !shared[0].Delegated || shared[0].SourceRole != target.Role {
		t.Fatal(shared)
	}
	res := testAutomationCall(b, token, "conversations_list", "", automation.ConversationList{RelationNode: origin})
	raw := string(compactResult(res.Data))
	if res.Error != nil || !strings.Contains(raw, id) || strings.Contains(raw, private.Conversation.ID) {
		t.Fatal(raw, res.Error)
	}
	if send(id, false) || !send(id, true) {
		t.Fatal("automation join contract")
	}
	readSubmission(t, rt)
	view, err := b.Chat.Call(t.Context(), conversation.Request{Action: "select", Target: target, Conversation: id})
	if err != nil || view.Turn == nil || view.Turn.AuthorKind != "automation" || view.Turn.AuthorNode != target.Node {
		t.Fatal(view.Turn, err)
	}
}

func TestLocalHelloReachabilityHint(t *testing.T) {
	left, b, _ := pairedChatFixture(t)
	a := left.app
	remoteID := b.Chat.Target().Node
	router := chatRouter{a}

	remoteChoice := func() string {
		t.Helper()
		hello, err := router.Call(t.Context(), conversation.Request{Action: "hello"})
		if err != nil {
			t.Fatalf("local hello failed: %v", err)
		}
		for _, node := range hello.Nodes {
			if node.Node == a.Chat.Target().Node && node.Reachable != "" {
				t.Fatalf("local node must omit reachable hint, got %q", node.Reachable)
			}
			if node.Node == remoteID {
				return node.Reachable
			}
		}
		t.Fatalf("remote node %s missing from hello.Nodes", remoteID)
		return ""
	}

	// 1. Network layer reports offline -> hello immediately hints "offline" without dialing.
	a.Peers.Reachability = func(context.Context, string, string) (bool, bool) { return false, true }
	if got := remoteChoice(); got != peer.ReachabilityOffline {
		t.Fatalf("reachable with offline network hint = %q, want %q", got, peer.ReachabilityOffline)
	}

	// 2. Network layer reports online -> unknown until a transport call succeeds, then "online".
	a.Peers.Reachability = func(context.Context, string, string) (bool, bool) { return true, true }
	if got := remoteChoice(); got != peer.ReachabilityUnknown {
		t.Fatalf("reachable before first call = %q, want empty", got)
	}
	if _, err := router.Call(t.Context(), conversation.Request{Action: "list", Target: b.Chat.Target()}); err != nil {
		t.Fatalf("peer list failed: %v", err)
	}
	if got := remoteChoice(); got != peer.ReachabilityOnline {
		t.Fatalf("reachable after successful call = %q, want %q", got, peer.ReachabilityOnline)
	}

	// 3. Stop peer listener -> transport failure records "unreachable" while network layer is online.
	b.Close()
	if _, err := router.Call(t.Context(), conversation.Request{Action: "list", Target: b.Chat.Target()}); err == nil {
		t.Fatal("expected peer list to fail after remote close")
	}
	if got := remoteChoice(); got != peer.ReachabilityUnreachable {
		t.Fatalf("reachable after transport failure = %q, want %q", got, peer.ReachabilityUnreachable)
	}
}
