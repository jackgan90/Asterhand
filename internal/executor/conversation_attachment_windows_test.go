//go:build windows

package executor

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// Use the real conversation archive, admission and multi-role transport. Only
// model responses are scripted. The command unpacks a synthetic ZIP we own.
func TestNativeWorkspaceAttachment(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("requires the pinned Windows chat runtime")
	}
	mock, server := newNativeExecMockServer()
	defer server.Close()
	chat, files := nativeAttachmentFixture(t, server.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	call := func(req conversation.Request) conversation.Response {
		t.Helper()
		req.Target = chat.Target()
		out, err := chat.Call(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", req.Action, err)
		}
		return out
	}
	conv := call(conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	var archive bytes.Buffer
	payload := []byte{0, 1, 128, 254, 255, 0, 17, 29}
	z := zip.NewWriter(&archive)
	member, err := z.Create("sample.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = member.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	data := base64.StdEncoding.EncodeToString(archive.Bytes())
	upload := call(conversation.Request{Action: "file_upload", Transfer: &conversation.ImageTransfer{
		Name: "project.zip", Size: archive.Len(), Data: data, Final: true,
	}}).Media
	rel := "attachments/" + upload.ID + "/project.zip"
	mock.reset([]nativeToolStep{
		{"materialize_attachment", map[string]any{"attachment_id": upload.ID}},
		{"exec_command", map[string]any{"command": "tar.exe -xf '" + rel + "'"}},
	})
	op := model.ID()
	call(conversation.Request{Action: "enqueue", Conversation: conv, Operation: op, ImageIDs: []string{upload.ID},
		Text: "请把压缩包提取到工作区，并解压。", DraftRevision: 1})
	for {
		q := call(conversation.Request{Action: "queue"}).Queue
		if q.Paused || ctx.Err() != nil {
			t.Fatalf("attachment turn did not finish: %+v", q)
		}
		if len(q.Entries) == 0 && q.Active == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	inputs := mock.snapshotInputs()
	if len(inputs) != 3 || !bytes.Contains(inputs[0], []byte(upload.ID)) ||
		!bytes.Contains(inputs[0], []byte(`"materialize_attachment"`)) || bytes.Contains(inputs[0], []byte(data)) {
		t.Fatalf("expected file metadata followed by two tool results, got %d model requests", len(inputs))
	}
	result := lastAttachmentToolResult(t, inputs[1])
	var got struct {
		Path, SHA256 string
		Size         int
	}
	if json.Unmarshal([]byte(result), &got) != nil || got.Path != rel || got.Size != archive.Len() ||
		got.SHA256 != model.Digest(archive.Bytes()) || bytes.Contains(inputs[1], []byte(data)) {
		t.Fatalf("invalid attachment result: %s", result)
	}
	path := filepath.Join(files.Root(), filepath.FromSlash(rel))
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, archive.Bytes()) {
		t.Fatalf("ZIP differs from upload: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(files.Root(), "sample.bin")); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("sandboxed extraction failed: %v, result=%s", err, lastAttachmentToolResult(t, inputs[2]))
	}
	if err := os.WriteFile(path, []byte("edited workspace copy"), 0600); err != nil {
		t.Fatal(err)
	}
	original := call(conversation.Request{Action: "file_read", Conversation: conv,
		Transfer: &conversation.ImageTransfer{ID: upload.ID, Variant: "file"}}).Media
	if !original.Done || original.Data != data {
		t.Fatal("workspace modification changed the archived ZIP")
	}
}

func lastAttachmentToolResult(t *testing.T, body json.RawMessage) string {
	t.Helper()
	var req mediaModelRequest
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		row := req.Messages[i]
		if row.Role == "tool" {
			var text string
			if json.Unmarshal(row.Content, &text) != nil {
				return string(row.Content)
			}
			return text
		}
	}
	t.Fatal("missing tool result")
	return ""
}

func nativeAttachmentFixture(t *testing.T, endpoint string) (*conversation.Service, *workspace.Service) {
	t.Helper()
	node, entry := resolvePinnedRuntimeForPreflight(t)
	home := t.TempDir()
	manager, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	records, err := store.Open(filepath.Join(home, "chat.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { records.Close() })
	rt := NewConversationRuntime(manager)
	chat := conversation.New(manager.Get().NodeID, records, queueNativeRuntime{rt})
	t.Cleanup(func() { chat.Close() })
	chat.EnableImages(filepath.Join(home, "conversations", "images"))
	rt.OpenAttachment = chat.OpenAttachment
	files, err := rt.Workspace()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(files.Root())
	const epoch = 1
	if _, err := writeRoleMap(root, epoch, manager.Get()); err != nil {
		t.Fatal(err)
	}
	role := config.DefaultRoleID
	access, err := workspace.ServeMulti(epoch, map[string]workspace.RoleEndpoint{
		role: {RoleID: role, AgentID: OpenClawAgentID(role), WorkspaceID: files.ID(), Service: files},
	})
	if err != nil {
		t.Fatal(err)
	}
	process := launchNativeWorkspaceFixture(t, root, node, entry, endpoint, "fixture/chat", false, files, access)
	t.Cleanup(func() { process.close() })
	process.transport, process.epoch = access, epoch
	rt.start = func(context.Context, config.Config, openClawOptions, providerBridge, string, string) (*chatProcess, error) {
		return process, nil
	}
	return chat, files
}
