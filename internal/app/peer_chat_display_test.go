package app

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestPeerChatToolHistoryGroupsSurvivePairedReads(t *testing.T) {
	left, b, rt := pairedChatFixture(t)
	a := left.app
	changeIncoming(t, b, a, true, true)
	turn := model.ID()
	rt.messages = []conversation.Message{{ID: model.ID(), Role: "user", Blocks: []conversation.Block{{Type: "text", Text: "news"}}}}
	var ids []string
	for batch, count := range []int{2, 2, 3, 2} {
		m := conversation.Message{ID: model.ID(), Turn: turn, Role: "assistant"}
		for range count {
			tool := &wire.ToolActivity{ID: model.ID(), Turn: turn, Tool: "web_fetch", State: "completed", Summary: "news.example/private/path?q=private"}
			if batch == 0 {
				tool.Tool, tool.Summary = "web_search", `"今日热点 G20"`
			}
			if len(ids) == 3 {
				tool.State = "failed"
			}
			ids = append(ids, tool.ID)
			m.Blocks = append(m.Blocks, conversation.Block{Type: "tool", Tool: tool})
		}
		rt.messages = append(rt.messages, m)
	}
	rt.messages = append(rt.messages, conversation.Message{ID: model.ID(), Role: "assistant", Blocks: []conversation.Block{{Type: "text", Text: "reply"}}})
	reply, err := a.sendNodeChat(t.Context(), b.Chat.Target().Node, "", model.ID(), "news")
	if err != nil {
		t.Fatal(err)
	}
	readSubmission(t, rt)
	req := conversation.Request{Action: "history", Target: b.Chat.Target(), Conversation: reply.Conversation.ID}
	for range 2 {
		history, err := (chatRouter{a}).Call(t.Context(), req)
		if err != nil || history.Page == nil || len(history.Page.Messages) != 6 {
			t.Fatal("missing peer messages", history.Page, err)
		}
		n := 0
		for i, m := range history.Page.Messages {
			if m.ID != rt.messages[i].ID || len(m.Blocks) != len(rt.messages[i].Blocks) {
				t.Fatal("lost timeline order or blocks", m)
			}
			for _, block := range m.Blocks {
				if block.Type == "text" {
					continue
				}
				tool := block.Tool
				if tool == nil || tool.ID != ids[n] || (tool.State == "failed") != (n == 3) {
					t.Fatal("lost tool state or identity", tool)
				}
				expected := "news.example"
				if n == 3 {
					expected = ""
				} // Failed fetches share no attempted host.
				if n < 2 && (tool.Tool != "web_search" || tool.Summary != `"今日热点 G20"`) ||
					n >= 2 && (tool.Tool != "web_fetch" || tool.Summary != expected) {
					t.Fatal("unexpected tool summary", tool)
				}
				n++
			}
		}
		if n != 9 {
			t.Fatal("wrong number of calls", n)
		}
	}
	if !strings.Contains(rt.messages[2].Blocks[0].Tool.Summary, "/private/") || rt.sends.Load() != 1 {
		t.Fatal("reading remote history changed the original or re-sent input")
	}
}

func TestPeerChatDisplayPreservesTextAndOnlySharesReadOnlyTools(t *testing.T) {
	activity := wire.ToolActivity{
		ID: model.ID(), Turn: model.ID(), Tool: "exec_command", State: "awaiting_approval", Sequence: 11,
		Summary: "private-command", Detail: "private-detail", ApprovalMode: "private-mode",
		Progress: []wire.ToolStep{{Text: "private-progress"}},
		Approval: &wire.ToolApproval{ID: "private-approval", CommandPreview: "private-preview", Status: "pending"},
	}
	mixed := conversation.Message{ID: model.ID(), Role: "assistant", Turn: activity.Turn, Blocks: []conversation.Block{
		{Type: "text", ID: "segment-a", Text: "before"},
		{Type: "tool", Tool: &activity, Text: "private-output", Image: &wire.Image{}},
		{Type: "text", ID: "segment-b", Truncated: true},
	}}
	page := &conversation.Page{Next: 42, Cursor: "cursor", HasMore: true, Messages: []conversation.Message{
		{Role: "assistant"}, {Role: "assistant", Blocks: []conversation.Block{{Type: "text", Text: " "}}},
		{Role: "tool", Blocks: []conversation.Block{{Type: "text", Text: "private-result"}}},
		{Role: "assistant", Blocks: []conversation.Block{{Type: "image", Image: &wire.Image{}}}},
		{Role: "assistant", Blocks: []conversation.Block{{Type: "tool", Text: "private-raw"}}},
		{Role: "user", Blocks: []conversation.Block{{Type: "tool", Tool: &activity}}},
		{Role: "assistant", Truncated: true, Blocks: []conversation.Block{{Type: "text"}}},
		mixed,
	}}
	other := activity
	other.Turn, other.ID = model.ID(), model.ID()
	items := &wire.ToolActivityPage{Workspace: "private-workspace", ExecutionMode: "private-mode", Authorized: true,
		Next: 12, Items: []wire.ToolActivity{activity, other}}
	resp := conversation.Response{Page: page, Live: &mixed, Turn: &conversation.Turn{ID: activity.Turn}, Activities: items}
	filterPeerDisplay(&resp)
	if resp.Page.Next != 42 || resp.Page.Cursor != "cursor" || !resp.Page.HasMore || len(resp.Page.Messages) != 2 ||
		!resp.Page.Messages[0].Truncated || !reflect.DeepEqual(*resp.Live, resp.Page.Messages[1]) {
		t.Fatalf("incorrect visible messages %+v", resp.Page)
	}
	blocks := resp.Live.Blocks
	if len(blocks) != 3 || blocks[0] != mixed.Blocks[0] || blocks[2] != mixed.Blocks[2] || blocks[1].Tool == nil {
		t.Fatal("lost segment or changed order", blocks)
	}
	want := wire.ToolActivity{ID: activity.ID, Turn: activity.Turn, Tool: "exec_command", State: "awaiting_approval", Sequence: 11}
	if !reflect.DeepEqual(*blocks[1].Tool, want) || !reflect.DeepEqual(resp.Activities, &wire.ToolActivityPage{Next: 12, Items: []wire.ToolActivity{want}}) {
		t.Fatalf("activity projection: %+v, %+v", blocks[1].Tool, resp.Activities)
	}
	data, err := json.Marshal(resp)
	if err != nil || strings.Contains(string(data), "private-") || len(page.Messages) != 8 || items.Items[0].Approval == nil {
		t.Fatal("private fields escaped or original activity changed", err)
	}
	resp.Live = &conversation.Message{Role: "assistant"}
	resp.Turn = nil
	filterPeerDisplay(&resp)
	if resp.Live != nil || resp.Activities != nil {
		t.Fatal("empty live message or unscoped activities")
	}
}

func TestPeerChatToolNamesAndSummaries(t *testing.T) {
	for _, state := range []string{"queued", "started", "failed", "denied", "cancelled", "completed"} {
		tool, ok := peerTool(wire.ToolActivity{ID: model.ID(), Tool: "web_fetch", State: state, Summary: "news.example/topic"})
		if !ok || tool.State != state || (tool.Summary == "news.example") != (state == "completed") {
			t.Errorf("wrong web_fetch projection: %+v", tool)
		}
	}
	for _, name := range append(workspace.AssistantToolNames(), "ls", "read", "write", "edit", "apply_patch") {
		tool, ok := peerTool(wire.ToolActivity{ID: model.ID(), Tool: name, State: "completed", Summary: "C:/private/notes.md"})
		if !ok || tool.Tool != name || tool.Summary != "" {
			t.Fatalf("unexpected projection of %q: %+v", name, tool)
		}
	}
	for _, tc := range []struct{ name, summary, want string }{
		{"web_search", `"game engine 2026"`, `"game engine 2026"`},
		{"web_search", `"C:/private/file"`, ""},
		{"web_search", `"https://example.org/?q=user"`, ""},
		{"web_search", `"one` + "\n" + `two"`, ""},
		{"web_fetch", "example.org:443/path?key=X#part", "example.org"},
		{"web_fetch", "user@host.example/private", ""},
		{"web_fetch", "127.0.0.1/private", ""},
		{"web_fetch", "workstation.INTERNAL/reports", ""},
		{"web_fetch", "pc.Team.TS.net/summary", ""},
		{"web_fetch", "printer.LAN", ""},
		{"web_fetch", "pc.home.arpa", ""},
		{"web_fetch", "dashboard.corp", ""},
		{"web_fetch", "news.events.net", "news.events.net"},
		{"memory_search", `"private memory"`, ""},
	} {
		if got := peerToolSummary(tc.name, tc.summary); got != tc.want {
			t.Errorf("unexpected summary for %q: %q", tc.name, got)
		}
	}
}
