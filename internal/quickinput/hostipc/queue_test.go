package hostipc

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
)

func TestQueueRecoveryFrameFitsMaximumEscapedInput(t *testing.T) {
	id := strings.Repeat("a", 128)
	state := &wire.QueueState{Limit: 8}
	for i := 0; i < 16; i++ {
		item := wire.QueueItem{Operation: id, Conversation: id, Kind: "create", State: "queued"}
		if i < 8 {
			item.Kind = "send"
			item.Turn = &wire.Turn{Operation: id, Conversation: id, ID: id, Delivery: "queued", Run: "queued"}
		}
		state.Entries = append(state.Entries, item)
	}
	item := state.Entries[0]
	for range 8 {
		failed := item
		failed.State = "failed"
		state.Failures = append(state.Failures, failed)
	}
	item.Text = strings.Repeat("\x00", wire.MaxInputBytes)
	message := Message{Version: Version, Session: "session-123456789", Kind: ChatResult, ChatID: "request-123456789",
		ChatReply: &ChatReply{SelectedNode: id, Response: wire.Response{Queue: state, QueueItem: &item}}}
	for range 16 * wire.MaxImages {
		message.ChatReply.ClearImageIDs = append(message.ChatReply.ClearImageIDs, id)
	}
	var frame bytes.Buffer
	if err := Write(&frame, message, false); err != nil {
		t.Fatal(err)
	}
	if frame.Len() > MaxFrameBytes+4 {
		t.Fatal("queue body recovery exceeded IPC budget")
	}
	decoded, err := Read(&frame, false)
	if err != nil || decoded.ChatReply.SelectedNode != id || decoded.ChatReply.Response.QueueItem.Text != item.Text ||
		len(decoded.ChatReply.ClearImageIDs) != len(message.ChatReply.ClearImageIDs) {
		t.Fatalf("queue recovery failed: %v", err)
	}
}

func TestFileHistoryFrameSurvivesOversizedPeerPage(t *testing.T) {
	meta := wire.Image{ID: "file_1234567890abcdef", Name: strings.Repeat("&", 200), Kind: "file", Format: "file", SHA256: strings.Repeat("a", 64)}
	row := wire.Message{Role: "user", ID: "message-1234567890"}
	for range wire.MaxImages {
		row.Blocks = append(row.Blocks, wire.Block{Type: "file", Image: &meta})
	}
	page := &wire.Page{}
	message := Message{Version: Version, Session: "session-123456789", Kind: ChatResult, ChatID: "request-123456789",
		ChatReply: &ChatReply{Selected: "selected-123456789", Response: wire.Response{Page: page}}}
	var pipe bytes.Buffer
	for range 50 {
		page.Messages = append(page.Messages, row)
	}
	if err := Write(&pipe, message, false); err != nil {
		t.Fatal(err)
	}
	if message.ChatReply.Response.Page != page {
		t.Fatal("shared history modified")
	}
	page.Messages = page.Messages[:6]
	if err := Write(&pipe, message, false); err != nil {
		t.Fatal(err)
	}
	first, err := Read(&pipe, false)
	if err != nil || first.ChatReply.Response.Error == nil || first.ChatReply.Response.Page != nil || first.ChatReply.Selected != message.ChatReply.Selected {
		t.Fatal("missing bounded response", err)
	}
	second, err := Read(&pipe, false)
	if err != nil || second.ChatReply.Response.Page == nil || len(second.ChatReply.Response.Page.Messages) != 6 {
		t.Fatal("lost next page", err)
	}
}
