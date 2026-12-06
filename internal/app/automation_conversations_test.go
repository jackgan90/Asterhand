package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

type automationChatRuntime struct {
	sends    atomic.Int32
	text     atomic.Value
	messages []conversation.Message
	segments map[string]string
}

func (*automationChatRuntime) Describe() (conversation.Descriptor, error) {
	return conversation.Descriptor{ID: "fixture", Binding: "fixture-v1", CanSend: true, Capabilities: conversation.Capabilities{History: true, Streaming: true, Cancellation: true, DurableReceipts: true}}, nil
}
func (*automationChatRuntime) Create(_ context.Context, b conversation.Binding) (conversation.Binding, error) {
	b.Session, b.Lifecycle = "session-"+b.Key, "one"
	return b, nil
}
func (f *automationChatRuntime) Submit(_ context.Context, _ conversation.Binding, s conversation.Submission) (conversation.Receipt, error) {
	f.text.Store(s.Text)
	f.sends.Add(1)
	return conversation.Receipt{Accepted: true, UserMessage: "native-message-000001"}, nil
}
func (*automationChatRuntime) Observe(context.Context, conversation.Binding, string, time.Time) (conversation.Observation, error) {
	return conversation.Observation{Accepted: true, Stopped: true, Saved: true, Run: "completed", UserMessage: "native-message-000001", AssistantMessage: "native-message-000002"}, nil
}
func (f *automationChatRuntime) History(context.Context, conversation.Binding, int, string) (conversation.Page, error) {
	if f.messages != nil {
		return conversation.Page{Messages: f.messages}, nil
	}
	return conversation.Page{Messages: []conversation.Message{{ID: "native-message-000001", Role: "user", Blocks: []conversation.Block{{Type: "text", Text: strings.Repeat("visible", 1000)}}}}}, nil
}
func (f *automationChatRuntime) Message(_ context.Context, _ conversation.Binding, id string, _ int) (conversation.Fragment, error) {
	if text, ok := f.segments[id]; ok {
		return conversation.Fragment{Message: id, Text: text}, nil
	}
	return conversation.Fragment{Message: "native-message-000001", Text: strings.Repeat("visible", 1000)}, nil
}
func (*automationChatRuntime) Cancel(context.Context, conversation.Binding, string) error { return nil }
func (*automationChatRuntime) Close() error                                               { return nil }

func TestAutomationConversationSharesHumanHistoryAndNeverResends(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	a.Chat.Close()
	runtime := &automationChatRuntime{}
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, runtime)
	a.Chat.Start()
	human, err := a.Chat.Call(context.Background(), conversation.Request{Action: "create", Target: a.Chat.Target(), Operation: model.ID()})
	if err != nil {
		t.Fatal(err)
	}
	id := human.Conversation.ID
	_, token := grantTestAutomation(t, a, []string{"read", "execute"}, map[string][]string{"conversations": {id}})
	op := operations.NewID(time.Now())
	args := automation.ConversationSend{ID: id, Role: "default", Text: "/literal", Mode: "quoted_command"}
	for range 2 {
		reply := testAutomationCall(a, token, "conversations_send", op, args)
		if reply.Error != nil {
			t.Fatal(reply)
		}
	}
	await(t, "native send", func() bool { return runtime.sends.Load() == 1 })
	if runtime.text.Load() != automation.QuoteCommand(args.Text) {
		t.Fatal("send escaped differently from human semantics")
	}
	reply := testAutomationCall(a, token, "messages_list", "", automation.MessagesList{Conversation: id, Role: "default"})
	if reply.Error != nil {
		t.Fatal(reply)
	}
	var listed struct {
		Page conversation.Page `json:"page"`
	}
	_ = json.Unmarshal(compactResult(reply.Data), &listed)
	if len(listed.Page.Messages) != 1 || !listed.Page.Messages[0].Truncated {
		t.Fatal("list did not expose a bounded complete index", reply)
	}
	reply = testAutomationCall(a, token, "messages_get", "", automation.MessageInput{Conversation: id, Role: "default", Message: "native-message-000001"})
	if reply.Error != nil {
		t.Fatal(reply)
	}
	if !strings.Contains(string(compactResult(reply.Data)), strings.Repeat("visible", 1000)) {
		t.Fatal("full visible message lost")
	}
	if strings.Contains(string(compactResult(reply.Data)), "\"prompt\"") {
		t.Fatal("internal prompt leaked")
	}
	if reply = testAutomationCall(a, token, "conversations_get", "", automation.ConversationID{ID: model.ID(), Role: "default"}); reply.Error == nil {
		t.Fatal("ungranted conversation exposed")
	}
	if runtime.sends.Load() != 1 {
		t.Fatal("read or replay resent a message")
	}
}

func TestAutomationConversationListFiltersEmptyAndIncludesTitles(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	a.Chat.Close()
	rt := &automationChatRuntime{}
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	a.Chat.Start()

	emptyRes, err := a.Chat.Call(context.Background(), conversation.Request{Action: "create", Target: a.Chat.Target(), Operation: model.ID()})
	if err != nil {
		t.Fatal(err)
	}
	activeRes, err := a.Chat.Call(context.Background(), conversation.Request{Action: "create", Target: a.Chat.Target(), Operation: model.ID()})
	if err != nil {
		t.Fatal(err)
	}
	_, token := grantTestAutomation(t, a, []string{"read", "execute"}, map[string][]string{"conversations": {"*"}})
	sendReply := testAutomationCall(a, token, "conversations_send", operations.NewID(time.Now()), automation.ConversationSend{
		ID: activeRes.Conversation.ID, Role: "default", Text: "梳理本周项目进度",
	})
	if sendReply.Error != nil {
		t.Fatal(sendReply.Error)
	}
	await(t, "accepted send", func() bool { return rt.sends.Load() == 1 })

	defaultList := testAutomationCall(a, token, "conversations_list", "", automation.ConversationList{})
	if defaultList.Error != nil {
		t.Fatal(defaultList.Error)
	}
	var listed struct {
		Items []conversation.Conversation `json:"items"`
	}
	_ = json.Unmarshal(compactResult(defaultList.Data), &listed)
	if len(listed.Items) != 1 || listed.Items[0].ID != activeRes.Conversation.ID || listed.Items[0].Title != "梳理本周项目进度" {
		t.Fatalf("unexpected default conversations_list output: %+v", listed.Items)
	}

	fullList := testAutomationCall(a, token, "conversations_list", "", automation.ConversationList{IncludeEmpty: true})
	if fullList.Error != nil {
		t.Fatal(fullList.Error)
	}
	var all struct {
		Items []conversation.Conversation `json:"items"`
	}
	_ = json.Unmarshal(compactResult(fullList.Data), &all)
	if len(all.Items) != 2 {
		t.Fatalf("include_empty=true expected 2 items, got %+v (empty=%s)", all.Items, emptyRes.Conversation.ID)
	}
}

func TestAutomationConversationListLimit200WithTitlesPaginatesUnderByteBudget(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	a.Chat.Close()
	rt := &automationChatRuntime{}
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	a.Chat.Start()

	const totalConvs = 200
	longTitle := strings.Repeat("优化聊天历史标题长度上限", 4) // 44 CJK runes (~132 UTF-8 bytes)
	createdIDs := make(map[string]bool, totalConvs)
	for range totalConvs {
		res, err := a.Chat.Call(context.Background(), conversation.Request{Action: "create", Target: a.Chat.Target(), Operation: model.ID()})
		if err != nil {
			t.Fatal(err)
		}
		op := model.ID()
		_, err = a.Chat.Call(context.Background(), conversation.Request{
			Action:       "submit",
			Target:       a.Chat.Target(),
			Conversation: res.Conversation.ID,
			Operation:    op,
			Text:         longTitle,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = a.Chat.Call(context.Background(), conversation.Request{
			Action:       "reconcile",
			Target:       a.Chat.Target(),
			Conversation: res.Conversation.ID,
			Operation:    op,
		})
		if err != nil {
			t.Fatal(err)
		}
		createdIDs[res.Conversation.ID] = true
	}

	_, token := grantTestAutomation(t, a, []string{"read"}, map[string][]string{"conversations": {"*"}})
	seen := make(map[string]bool, totalConvs)
	cursor := ""
	pages := 0
	for {
		pages++
		reply := testAutomationCall(a, token, "conversations_list", "", automation.ConversationList{Limit: 200, Cursor: cursor})
		if reply.Error != nil {
			t.Fatalf("page %d failed with %+v", pages, reply.Error)
		}
		raw, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) > automation.MaxResponse {
			t.Fatalf("page %d exceeded MaxResponse: %d > %d", pages, len(raw), automation.MaxResponse)
		}
		var body struct {
			Items []conversation.Conversation `json:"items"`
			Next  string                      `json:"next"`
		}
		if err := json.Unmarshal(compactResult(reply.Data), &body); err != nil {
			t.Fatal(err)
		}
		for _, item := range body.Items {
			if seen[item.ID] {
				t.Fatalf("duplicate item across cursor boundary: %s", item.ID)
			}
			seen[item.ID] = true
		}
		if body.Next == "" {
			break
		}
		cursor = body.Next
		if pages > 10 {
			t.Fatalf("pagination did not terminate within expected pages: seen=%d", len(seen))
		}
	}
	if pages < 2 {
		t.Fatalf("expected byte budget to split 200 long-titled conversations across pages, got %d page", pages)
	}
	if len(seen) != totalConvs {
		t.Fatalf("expected all %d conversations across pages, got %d", totalConvs, len(seen))
	}
}
