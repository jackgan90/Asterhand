package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type cancellablePeerRuntime struct {
	automationChatRuntime
	cancelled atomic.Value
}

func (rt *cancellablePeerRuntime) Cancel(_ context.Context, _ conversation.Binding, run string) error {
	rt.cancelled.Store(run)
	return nil
}

func (rt *cancellablePeerRuntime) Observe(_ context.Context, _ conversation.Binding, run string, _ time.Time) (conversation.Observation, error) {
	if rt.cancelled.Load() == run {
		return conversation.Observation{Accepted: true, Stopped: true, Saved: true, Run: "cancelled"}, nil
	}
	return conversation.Observation{Accepted: true, Run: "running"}, nil
}

func TestAutomationNodeChatStopsOriginalTurnAndPreservesFollowingQueue(t *testing.T) {
	left, right := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	a, b := left.app, right.app
	_ = b.Chat.Close()
	rt := &cancellablePeerRuntime{}
	b.Chat = conversation.New(b.Config.Get().NodeID, b.Store, rt)
	b.Chat.Start()
	target := pairNodes(t, left, right).ID
	_, token := grantTestAutomation(t, a, []string{"read", "execute"}, map[string][]string{"node": {target}, "conversations": {"*"}})
	send := func(id, text string) nodeChatReceipt {
		t.Helper()
		v := nodeChatSendInput{Target: target, Conversation: id, Text: text}
		r := testAutomationCall(a, token, "node_chat_send", operations.NewID(time.Now()), v)
		var ref nodeChatReceipt
		if r.Error != nil || json.Unmarshal(compactResult(r.Data), &ref) != nil || ref.Turn == "" {
			t.Fatalf("send %+v", r)
		}
		return ref
	}
	accepted := func(ref nodeChatReceipt) bool {
		_, turn, err := b.Chat.OperationStatus(ref.Operation)
		return err == nil && turn != nil && turn.Delivery == "accepted" && turn.ID == ref.Turn
	}
	first := send("", "first")
	await(t, "accepted first", func() bool { return accepted(first) })
	next := send(first.Conversation, "next")
	stop := func(ref nodeChatReceipt) {
		v := nodeChatStopInput{Target: target, Conversation: ref.Conversation, Operation: ref.Operation}
		r := testAutomationCall(a, token, "node_chat_stop", operations.NewID(time.Now()), v)
		if r.Error != nil || rt.cancelled.Load() != ref.Turn {
			t.Fatalf("cancelled wrong turn %+v", r)
		}
	}
	stop(first)
	await(t, "accepted following message", func() bool { return accepted(next) })
	stop(first)
	stop(next)
}

func TestAutomationNodeChatPairedReadSendAndExactStop(t *testing.T) {
	left, right := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	a, b := left.app, right.app
	local, rt := backgroundFixture(t, b)
	b.Chat.Start()
	target := pairNodes(t, left, right).ID
	principal, token := grantTestAutomation(t, a, []string{"read", "execute"}, map[string][]string{"conversations": {"*"}, "node": {target}})
	read := func(input nodeChatReadInput) string {
		t.Helper()
		out := testAutomationCall(a, token, "node_chat_read", "", input)
		if out.Error != nil {
			t.Fatalf("%s: %+v", input.Action, out.Error)
		}
		raw := string(compactResult(out.Data))
		if strings.Contains(raw, "\"prompt\"") || strings.Contains(raw, local) {
			t.Fatal("leaked private state", raw)
		}
		return raw
	}
	if raw := read(nodeChatReadInput{Target: target, Action: "list"}); !strings.Contains(raw, `"conversations":[]`) {
		t.Fatal(raw)
	}
	op := operations.NewID(time.Now())
	input := nodeChatSendInput{Target: target, Text: "please run CI"}
	first := testAutomationCall(a, token, "node_chat_send", op, input)
	var ref nodeChatReceipt
	if first.Error != nil || json.Unmarshal(compactResult(first.Data), &ref) != nil || ref.Conversation == "" || ref.Operation == "" || ref.Target != target {
		t.Fatalf("send: %+v", first)
	}
	again := testAutomationCall(a, token, "node_chat_send", op, input)
	if again.Error != nil {
		t.Fatal(again.Error)
	}
	await(t, "remote admission", func() bool { return rt.sends.Load() == 1 })
	if rt.text.Load() != input.Text {
		t.Fatal("wrong remote body")
	}
	rec, err := a.Store.Lookup(principal.ID, a.Chat.Target().Node, op)
	if err != nil || !rec.Accepted || strings.Contains(string(rec.Result), input.Text) {
		t.Fatal("receipt", rec, err)
	}
	rec.State = "unknown"
	if repair := a.recoverNodeChat(rec); repair == nil || repair.Operation != ref.Operation || repair.Turn != ref.Turn {
		t.Fatal("missing remote evidence")
	}
	q := nodeChatReadInput{Action: "queue_item", Target: target, Conversation: ref.Conversation, Operation: ref.Operation}
	if raw := read(q); !strings.Contains(raw, "queue_item") {
		t.Fatal(raw)
	}
	q.Action = "reconcile"
	if raw := read(q); ref.Turn == "" || !strings.Contains(raw, ref.Turn) {
		t.Fatal("queued turn changed at runtime admission", raw)
	}
	q.Action, q.Operation = "history", ""
	if raw := read(q); !strings.Contains(raw, "visible") {
		t.Fatal(raw)
	}
	if err = b.Chat.AppendResult(conversation.ResultMessage{ID: model.ID(), Conversation: ref.Conversation, Turn: ref.Turn, Kind: "command", Text: "CI done"}); err != nil {
		t.Fatal(err)
	}
	q.Action = "results"
	if raw := read(q); !strings.Contains(raw, "CI done") {
		t.Fatal(raw)
	}
	input.Conversation, input.Text = ref.Conversation, "how did that go?"
	if r := testAutomationCall(a, token, "node_chat_send", operations.NewID(time.Now()), input); r.Error != nil {
		t.Fatal(r.Error)
	}
	await(t, "follow-up on the same chat", func() bool { return rt.sends.Load() == 2 })
	for _, operation := range []string{"", model.ID()} {
		v := nodeChatStopInput{Target: target, Conversation: ref.Conversation, Operation: operation}
		if r := testAutomationCall(a, token, "node_chat_stop", operations.NewID(time.Now()), v); r.Error == nil {
			t.Fatal("stopped another turn")
		}
	}
	q.Conversation = local
	if out := testAutomationCall(a, token, "node_chat_read", "", q); out.Error == nil || out.Error.Code != "forbidden" {
		t.Fatal("read unowned local conversation", out)
	}
	if rt.sends.Load() != 2 {
		t.Fatal("duplicate submission")
	}
}

func TestAutomationNodeChatRestrictsBothScopesAndOwnNode(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	node, id := model.ID(), model.ID()
	_, token := grantTestAutomation(t, a, []string{"read", "execute"}, map[string][]string{"conversations": {id}, "node": {node, a.Chat.Target().Node}})
	for _, v := range []nodeChatReadInput{
		{Action: "list", Target: node},
		{Action: "history", Conversation: model.ID(), Target: node},
		{Action: "history", Conversation: id, Target: model.ID()},
		{Action: "history", Conversation: id, Target: a.Chat.Target().Node},
		{Action: "cancel", Conversation: id, Target: node},
	} {
		if out := testAutomationCall(a, token, "node_chat_read", "", v); out.Error == nil {
			t.Fatalf("unexpected authorization %+v", v)
		}
	}
	if _, err := a.sendNodeChat(t.Context(), a.Chat.Target().Node, "", model.ID(), "hello"); err == nil {
		t.Fatal("local node accepted")
	}
	req := workspace.PlatformRequest{Tool: "node_chat_send", Turn: model.ID(), Conversation: id, OperationID: "chat_" + model.ID(), Args: workspace.PlatformArgs{"target_node_id": a.Chat.Target().Node, "text": "hello"}}
	bridge := &chatPlatformBridge{app: a}
	if _, err := bridge.Call(t.Context(), req); err == nil {
		t.Fatal("platform exposed local send")
	}
}
