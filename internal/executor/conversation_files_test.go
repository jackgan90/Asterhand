package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/color"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
)

func TestNativeMixedFileExchange(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("requires locked native runtime")
	}
	node, entry := resolvePinnedRuntimeForPreflight(t)
	mock := &scriptedBatchMock{}
	server := newScriptedBatchServer(mock)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	p := startChatModel(t, t.TempDir(), node, entry, server.URL, true, true)
	defer p.close()
	binding := conversation.Binding{Runtime: "openclaw", Generation: chatBindingID(), Key: model.ID()}
	if err := p.call(ctx, chatCommand{Action: "create", Binding: binding}, &binding); err != nil {
		t.Fatal(err)
	}
	images, err := clawImages(ctx, conversation.Submission{Images: []conversation.InputImage{
		testInputImage(color.NRGBA{R: 111, A: 123})}})
	if err != nil {
		t.Fatal(err)
	}
	cmd := chatCommand{Action: "submit", Binding: binding, Run: model.ID(), Attachments: images, Text: "图文与附件一起发送",
		Files: []conversation.InputFile{{ID: "file_" + model.ID(), Name: "附件.zip", Size: 31}}}
	started := time.Now().UnixMilli()
	if err := p.call(ctx, cmd, &conversation.Receipt{}); err != nil {
		t.Fatal(err)
	}
	if obs := waitNativeTurn(t, ctx, p, binding, cmd.Run, started); obs.Run != "completed" {
		t.Fatal(obs.Run)
	}
	var page conversation.Page
	if err := p.call(ctx, chatCommand{Action: "history", Binding: binding}, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 2 {
		t.Fatal("missing history")
	}
	m := page.Messages[0]
	if len(m.Blocks) != 3 || m.Blocks[0].Type != "image" || m.Blocks[1].Type != "file" || m.Blocks[2].Text != cmd.Text {
		t.Fatalf("mixed attachment history: %+v", m)
	}
	assertNativeMessage(t, ctx, p, binding, m.ID, cmd.Text)
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.requests) != 1 || !bytes.Contains(mock.requests[0], []byte(base64.StdEncoding.EncodeToString(images[0].Content))) ||
		!bytes.Contains(mock.requests[0], []byte(cmd.Files[0].ID)) {
		t.Fatal("missing pixels or file metadata")
	}
}

// The pinned Gateway receives only the display description, even for an MP4.
// The bridge projects a placeholder for the local manifest. A native message
// alone must not authorize a download or expose the private envelope as text.
func TestNativeFileExchange(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("requires locked native runtime")
	}
	node, entry := resolvePinnedRuntimeForPreflight(t)
	root := t.TempDir()
	mock := &scriptedBatchMock{}
	server := newScriptedBatchServer(mock)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	binding := conversation.Binding{Runtime: "openclaw", Generation: chatBindingID(), Key: model.ID()}
	turns := []chatCommand{
		{Action: "submit", Run: model.ID(), Files: []conversation.InputFile{
			{ID: "file_" + model.ID(), Name: "录屏 (60 fps).mp4", Size: 83<<20 + 147},
		}},
		{Action: "submit", Run: model.ID(), Files: []conversation.InputFile{
			{ID: "file_" + model.ID(), Name: "空文件.log", Size: 0},
			{ID: "file_" + model.ID(), Name: "archive.zip", Size: 1536},
		}, Text: "文件说明\n" + strings.Repeat("多字节文本", 750) + "全文结束"},
	}
	for pass := 0; pass < 2; pass++ {
		p := startNativeChatFixture(t, root, node, entry, server.URL, true)
		defer p.close()
		if pass == 0 {
			if err := p.call(ctx, chatCommand{Action: "create", Binding: binding}, &binding); err != nil {
				t.Fatal(err)
			}
			for _, cmd := range turns {
				cmd.Binding = binding
				started := time.Now().UnixMilli()
				if err := p.call(ctx, cmd, &conversation.Receipt{}); err != nil {
					t.Fatal(err)
				}
				if obs := waitNativeTurn(t, ctx, p, binding, cmd.Run, started); obs.Run != "completed" {
					t.Fatalf("file turn ended in %s", obs.Run)
				}
			}
		}
		assertNativeFileHistory(t, ctx, p, binding, turns)
		if err := p.close(); err != nil {
			t.Fatal(err)
		}
	}

	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.requests) != len(turns) {
		t.Fatalf("model calls %d, expected %d", len(mock.requests), len(turns))
	}
	for i, req := range mock.requests {
		assertNativeFileInput(t, req, turns[i])
	}
}

func assertNativeFileInput(t *testing.T, body json.RawMessage, cmd chatCommand) {
	t.Helper()
	var request mediaModelRequest
	if err := json.Unmarshal(body, &request); err != nil {
		t.Fatal(err)
	}
	var text string
	for _, row := range request.Messages {
		if row.Role != "user" {
			continue
		}
		if json.Unmarshal(row.Content, &text) == nil {
			continue
		}
		var parts []struct{ Type, Text string }
		if err := json.Unmarshal(row.Content, &parts); err != nil {
			t.Fatal(err)
		}
		text = ""
		for _, part := range parts {
			if part.Type != "text" {
				t.Fatalf("unexpected model input part %s", part.Type)
			}
			text += part.Text
		}
	}
	metadata, err := json.Marshal(cmd.Files)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, cmd.Run) || !strings.Contains(text, "metadata only") ||
		!strings.Contains(text, string(metadata)) || !strings.Contains(text, cmd.Text) ||
		strings.Contains(text, "data:video/") {
		t.Fatalf("missing or changed file metadata or user text in %d-byte model input", len(text))
	}
}

func assertNativeFileHistory(t *testing.T, ctx context.Context, p *chatProcess, binding conversation.Binding, turns []chatCommand) {
	t.Helper()
	var page conversation.Page
	if err := p.call(ctx, chatCommand{Action: "history", Binding: binding}, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != len(turns)*2 {
		t.Fatalf("native history has %d messages", len(page.Messages))
	}
	for i, cmd := range turns {
		msg := page.Messages[i*2]
		if msg.Role != "user" || msg.Turn != cmd.Run || len(msg.Blocks) == 0 || msg.Blocks[0].Type != "file" || msg.Blocks[0].Image != nil {
			t.Fatalf("invalid file placeholder on turn %d: %+v", i, msg)
		}
		if cmd.Text == "" {
			if len(msg.Blocks) != 1 || msg.Truncated {
				t.Fatalf("file-only envelope leaked: %+v", msg)
			}
		} else if len(msg.Blocks) != 2 || msg.Blocks[1].Type != "text" || !msg.Blocks[1].Truncated ||
			!strings.HasPrefix(msg.Blocks[1].Text, "文件说明\n") {
			t.Fatalf("invalid truncated text preview on turn %d: %+v", i, msg)
		}
		assertNativeMessage(t, ctx, p, binding, msg.ID, cmd.Text)
	}
}
