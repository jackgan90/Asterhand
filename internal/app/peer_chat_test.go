package app

import (
	"context"
	"github.com/jackgan90/Asterhand/internal/peer"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type peerTestRuntime struct {
	automationChatRuntime
	turns chan conversation.Submission
}

func (rt *peerTestRuntime) Submit(ctx context.Context, b conversation.Binding, s conversation.Submission) (conversation.Receipt, error) {
	rt.turns <- s
	return rt.automationChatRuntime.Submit(ctx, b, s)
}

func pairedChatFixture(t *testing.T) (*testNode, *App, *peerTestRuntime) {
	t.Helper()
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	rt := &peerTestRuntime{turns: make(chan conversation.Submission, 12)}
	rt.messages = []conversation.Message{
		{ID: "native-message-before", Turn: "test-turn-0000000001", Role: "assistant", Blocks: []conversation.Block{{Type: "text", Text: "checking..."}, {Type: "tool", Text: "private log"}}},
		{ID: "native-message-000002", Role: "assistant", Truncated: true, Blocks: []conversation.Block{{Type: "text", Text: "rece"}}},
	}
	rt.segments = map[string]string{"native-message-000002": "received"}
	_ = b.app.Chat.Close()
	b.app.Chat = conversation.New(b.cfg.Get().NodeID, b.app.Store, rt)
	b.app.Chat.Start()
	pairNodes(t, a, b)
	return a, b.app, rt
}

func readSubmission(t *testing.T, rt *peerTestRuntime) conversation.Submission {
	t.Helper()
	select {
	case sub := <-rt.turns:
		return sub
	case <-time.After(5 * time.Second):
		t.Fatal("no submitted turn")
		return conversation.Submission{}
	}
}

func changeIncoming(t *testing.T, b, a *App, chat, exec bool) {
	t.Helper()
	p, err := b.Peers.Get(a.Chat.Target().Node)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Peers.SetPermissions(p.ID, p.Revision, peer.Access{Chat: chat, Execute: exec}); err != nil {
		t.Fatal(err)
	}
}

func TestPeerDirectChatUsesTargetModelAndLiveDirectionalGrants(t *testing.T) {
	originNode, b, rt := pairedChatFixture(t)
	a := originNode.app
	ctx := t.Context()
	caller := chatRouter{a}
	target := b.Chat.Target()
	hello, err := caller.Call(ctx, conversation.Request{Action: "hello"})
	if err != nil || len(hello.Nodes) != 2 {
		t.Fatal("paired destinations", hello.Nodes, err)
	}
	hello, err = caller.Call(ctx, conversation.Request{Action: "peer_hello", Target: target})
	if err != nil || !hello.CanSend || hello.Target != target || len(hello.Nodes) != 0 {
		t.Fatal("wrong model", hello, err)
	}
	private, err := b.Chat.Call(ctx, conversation.Request{Action: "create", Target: target, Operation: model.ID()})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"select", "history", "results", "reconcile", "cancel", "activities"} {
		if _, err = caller.Call(ctx, conversation.Request{Target: target, Action: action, Conversation: private.Conversation.ID}); err == nil {
			t.Fatal("read another conversation", action)
		}
	}
	send, err := a.sendNodeChat(ctx, target.Node, "", model.ID(), "remember my progress")
	if err != nil {
		t.Fatal(err)
	}
	id := send.Conversation.ID
	first := readSubmission(t, rt)
	if ok, exec := b.checkChatTurn(first.Source, first.Grant); !ok || exec || first.Text != "remember my progress" {
		t.Fatal("default chat", first)
	}
	changeIncoming(t, b, a, true, true)
	if _, exec := b.checkChatTurn(first.Source, first.Grant); exec {
		t.Fatal("retroactive elevation")
	}
	if _, err = a.sendNodeChat(ctx, target.Node, id, model.ID(), "start CI"); err != nil {
		t.Fatal(err)
	}
	second := readSubmission(t, rt)
	if ok, exec := b.checkChatTurn(second.Source, second.Grant); !ok || !exec {
		t.Fatal("missing execution grant", second)
	}
	changeIncoming(t, b, a, true, false)
	if _, exec := b.checkChatTurn(second.Source, second.Grant); exec {
		t.Fatal("stale grant")
	}
	history := conversation.Request{Action: "history", Conversation: id, Target: target}
	page, err := caller.Call(ctx, history)
	if err != nil || page.Page == nil || len(page.Page.Messages) != 2 || len(page.Page.Messages[0].Blocks) != 1 {
		t.Fatal("malformed tool blocks should not accompany visible text", page.Page, err)
	}
	p, err := b.Peers.Get(a.Chat.Target().Node)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := b.agentAnswer(ctx, p, target, id, &conversation.Turn{ID: "test-turn-0000000001", AssistantMessage: "native-message-000002"})
	if err != nil || answer != "received" {
		t.Fatalf("expected complete final answer, got %q: %v", answer, err)
	}
	changeIncoming(t, b, a, false, false)
	if _, err = caller.Call(ctx, history); err == nil {
		t.Fatal("access after chat disabled")
	}
	if _, err = a.sendNodeChat(ctx, target.Node, id, model.ID(), "denied"); err == nil {
		t.Fatal("sent despite disabled chat")
	}
}

func TestPeerDelegationDepthOverWire(t *testing.T) {
	origin, b, rt := pairedChatFixture(t)
	changeIncoming(t, b, origin.app, true, true)
	delegationID := model.ID()
	message := nodeChatRequest(b.Chat.Target().Node, "enqueue", "", model.ID())
	message.Text, message.DelegationDepth, message.SourceRole, message.DelegationID = "hello", 1, conversation.DefaultRole, delegationID
	reply, err := origin.app.enqueueNodeChat(t.Context(), message, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sub := readSubmission(t, rt); sub.DelegationDepth != 1 || sub.Grant == "" || sub.SourceRole != conversation.DefaultRole {
		t.Fatalf("explicit depth lost: %+v", sub)
	}
	// Follow-up from same delegation source succeeds; different source role is rejected.
	message.Conversation = reply.Conversation.ID
	message.Operation = model.ID()
	if _, err = origin.app.enqueueNodeChat(t.Context(), message, nil); err != nil {
		t.Fatal(err)
	}
	if sub := readSubmission(t, rt); sub.DelegationDepth != 1 {
		t.Fatalf("follow-up delegation lost: %+v", sub)
	}
	spoof := message
	spoof.Operation, spoof.SourceRole = model.ID(), "r_0123456789abcdef"
	if _, err = origin.app.enqueueNodeChat(t.Context(), spoof, nil); err == nil {
		t.Fatal("accepted follow-up from mismatched source role")
	}
	// Depth 0 must not carry SourceRole/DelegationID, and depth 2 is invalid.
	badZero := message
	badZero.Operation, badZero.DelegationDepth = model.ID(), 0
	if badZero.Validate() == nil {
		t.Fatal("accepted depth 0 with delegation source metadata")
	}
	message.Operation, message.DelegationDepth = model.ID(), 2
	if message.Validate() == nil {
		t.Fatal("accepted more than one delegation")
	}
}

func TestPeerAgentRepliesContinueAfterInterveningChat(t *testing.T) {
	originNode, b, rt := pairedChatFixture(t)
	a := originNode.app
	changeIncoming(t, b, a, true, true)
	origin, _ := backgroundFixture(t, a)
	original := model.ID()
	value, err := a.chatNodeSend(t.Context(), workspace.PlatformRequest{Conversation: origin, Turn: original, OperationID: model.ID(), Args: workspace.PlatformArgs{"target_node_id": b.Chat.Target().Node, "text": "run engine CI"}})
	if err != nil {
		t.Fatal(err)
	}
	remote := value.(map[string]any)["conversation_id"].(string)
	launch := readSubmission(t, rt)
	if launch.DelegationDepth != 1 || launch.Grant == "" {
		t.Fatal("unmarked agent message")
	}
	guard := model.ID()
	b.chatLaunching.Store(guard, true)
	defer b.chatLaunching.Delete(guard)
	if err = b.Store.AddChatWatch(remote, guard, chatWork{ID: guard, Conversation: remote, Turn: launch.ID, Kind: "command"}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"what did we study?", "run another check"} {
		if _, err = a.sendNodeChat(t.Context(), b.Chat.Target().Node, remote, model.ID(), text); err != nil {
			t.Fatal(err)
		}
		sub := readSubmission(t, rt)
		if sub.Text != text || sub.DelegationDepth != 0 {
			t.Fatal("second request changed", sub)
		}
	}
	await(t, "agent acknowledgement", func() bool {
		page, _ := a.Chat.Results(origin, 0, 0)
		return len(page.Items) == 1 && strings.Contains(page.Items[0].Text, "received")
	})
	// A is stopped when B publishes the result. Only the durable bookmark
	// can deliver it after restart, without submitting a fourth turn.
	originNode.close()
	event := conversation.ResultMessage{Conversation: remote, Turn: launch.ID, Kind: "command", ID: guard, Text: "engine CI passed"}
	for range 2 {
		if err = b.Chat.AppendResult(event); err != nil {
			t.Fatal(err)
		}
	}
	if err = b.Store.RemoveChatWatch(guard); err != nil {
		t.Fatal(err)
	}
	originNode.start(t, &fakeExecutor{})
	a = originNode.app
	await(t, "original request receives late reply exactly once", func() bool {
		page, _ := a.Chat.Results(origin, 0, 0)
		return len(page.Items) == 2 && page.Items[1].Turn == original && strings.Contains(page.Items[1].Text, "engine CI passed")
	})
	if rt.sends.Load() != 3 {
		t.Fatal("agent loop or repeat")
	}
}
