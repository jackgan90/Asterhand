package app

import (
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func TestNodeChatReceiptScopeSurvivesEarlyFailure(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	node, conv := model.ID(), model.ID()
	p, token := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, map[string][]string{"node": {node}, "conversations": {conv}})
	for op, v := range map[string]any{
		"node_chat_send":         nodeChatSendInput{Target: node, Conversation: conv, Text: "test"},
		"node_chat_stop":         nodeChatStopInput{Target: node, Conversation: conv, Operation: model.ID()},
		"node_chat_image_upload": nodeChatImageUploadInput{Target: node, Conversation: conv},
	} {
		id := operations.NewID(time.Now())
		r := testAutomationCall(a, token, op, id, v)
		rec, err := a.Store.Lookup(p.ID, a.Chat.Target().Node, id)
		if err != nil || rec.Target != node || rec.ConversationScope != conv {
			t.Fatalf("%s missing scope: %v / %v", op, r.Error, err)
		}
		rec.State, rec.Result = "prepared", nil
		if err = authorizeReceipt(nil, p, rec); err != nil {
			t.Fatalf("%s prepared: %v", op, err)
		}
		rec.ConversationScope = model.ID()
		if err = authorizeReceipt(nil, p, rec); err == nil {
			t.Fatalf("%s accepted wrong conversation", op)
		}
		rec.ConversationScope = ""
		if err = authorizeReceipt(nil, p, rec); err == nil {
			t.Fatalf("%s accepted unknown legacy conversation", op)
		}
	}
}

func TestRemoteQuotedCommandUsesLocalFormatter(t *testing.T) {
	left, b, rt := pairedChatFixture(t)
	target := b.Chat.Target().Node
	_, token := grantTestAutomation(t, left.app, []string{"read", "execute"}, map[string][]string{"node": {target}, "conversations": {"*"}})
	req := nodeChatSendInput{Target: target, Mode: "quoted_command", Text: "/literal"}
	r := testAutomationCall(left.app, token, "node_chat_send", operations.NewID(time.Now()), req)
	if r.Error != nil {
		t.Fatal(r.Error)
	}
	if sub := readSubmission(t, rt); sub.Text != automation.QuoteCommand(req.Text) {
		t.Fatal(sub.Text)
	}
}

func TestPeerRetryIsBounded(t *testing.T) {
	var r replyRetry
	for _, seconds := range []int{4, 8, 16, 30, 30} {
		now := time.Now()
		r = r.later(now)
		if r.next.Sub(now) != time.Duration(seconds)*time.Second {
			t.Fatal(r)
		}
	}
}
