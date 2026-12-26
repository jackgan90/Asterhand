package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func fileCall(t *testing.T, a *App, token, name string, input any) wire.ImageResult {
	t.Helper()
	op := operations.NewID(time.Now())
	if name == "conversations_file_read" {
		op = ""
	}
	result := testAutomationCall(a, token, name, op, input)
	var media wire.ImageResult
	if result.Error != nil || json.Unmarshal(compactResult(result.Data), &media) != nil || !wire.ValidFileID(media.ID) {
		t.Fatalf("%s: %v", name, result.Error)
	}
	if op != "" {
		again := testAutomationCall(a, token, name, op, input)
		if again.Error != nil || again.Receipt == nil || !again.Receipt.Accepted || !bytes.Contains(again.Receipt.Result, []byte(media.ID)) || bytes.Contains(again.Receipt.Result, []byte(".zip")) {
			t.Fatalf("%s replay failed or leaked a filename: %v", name, again.Error)
		}
	}
	return media
}

func TestAutomationConversationFileLifecycle(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	a.Chat.Close()
	rt := &peerImageRuntime{history: make(map[string][]conversation.Message), submissions: make(chan conversation.Submission, 2)}
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	a.Chat.EnableImages(t.TempDir())
	a.Chat.Start()
	create := func() string {
		resp, err := a.Chat.Call(t.Context(), conversation.Request{Target: a.Chat.Target(), Action: "create", Operation: model.ID()})
		if err != nil {
			t.Fatal(err)
		}
		return resp.Conversation.ID
	}
	conv, other := create(), create()
	roles := []string{"read", "edit", "execute"}
	scopes := map[string][]string{"conversations": {conv, other}}
	_, token := grantTestAutomation(t, a, roles, scopes)
	_, stranger := grantTestAutomation(t, a, roles, scopes)
	data := bytes.Repeat([]byte{0x41, 0x00, 0xff}, wire.FileChunk/3)
	start := chatFileInput{conv, fileChunkInput{Name: "记录.zip", Size: len(data) + 1, Data: base64.StdEncoding.EncodeToString(data)}}
	part := fileCall(t, a, token, "conversations_file_upload", start)
	if part.Done || part.Next != len(data) {
		t.Fatal("bad chunk receipt")
	}
	probe := chatFileInput{conv, fileChunkInput{ID: part.ID}}
	if next := fileCall(t, a, token, "conversations_file_upload", probe); next.Next != part.Next {
		t.Fatal("bad resume offset")
	}
	for _, victim := range []struct{ actor, conv string }{{stranger, conv}, {token, other}} {
		attempt := chatFileInput{victim.conv, probe.Transfer}
		if r := testAutomationCall(a, victim.actor, "conversations_file_upload", operations.NewID(time.Now()), attempt); r.Error == nil {
			t.Fatal("upload accessible outside its scope")
		}
	}
	finish := chatFileInput{conv, fileChunkInput{ID: part.ID, Offset: part.Next, Data: "eg==", Final: true}}
	ready := fileCall(t, a, token, "conversations_file_upload", finish)
	if !ready.Done || ready.Image == nil || ready.Image.SHA256 != model.Digest(append(data, 'z')) {
		t.Fatal("final upload mismatch")
	}
	send := automation.ConversationSend{ID: conv, AttachmentIDs: []string{ready.ID}}
	op := operations.NewID(time.Now())
	for range 2 {
		if r := testAutomationCall(a, token, "conversations_send", op, send); r.Error != nil {
			t.Fatal(r.Error)
		}
	}
	select {
	case s := <-rt.submissions:
		if len(s.Images) != 0 || len(s.Files) != 1 || s.Files[0].ID != ready.ID || s.Text != "" || s.Files[0].Size != len(data)+1 {
			t.Fatal("file-only input routed incorrectly")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("file-only message missing")
	}
	page := testAutomationCall(a, token, "messages_list", "", automation.MessagesList{Conversation: conv})
	if page.Error != nil || !bytes.Contains(compactResult(page.Data), []byte(ready.Image.SHA256)) {
		t.Fatal("missing history metadata", page.Error)
	}
	var raw []byte
	for {
		read := chatFileInput{conv, fileChunkInput{ID: ready.ID, Offset: len(raw)}}
		block := fileCall(t, a, token, "conversations_file_read", read)
		chunk, err := base64.StdEncoding.DecodeString(block.Data)
		if err != nil || len(chunk) == 0 || block.Next != len(raw)+len(chunk) {
			t.Fatal("bad download")
		}
		raw = append(raw, chunk...)
		if block.Done {
			break
		}
	}
	if model.Digest(raw) != ready.Image.SHA256 {
		t.Fatal("download mismatch")
	}
	if r := testAutomationCall(a, token, "conversations_file_read", "", chatFileInput{other, probe.Transfer}); r.Error == nil {
		t.Fatal("another conversation could read a file")
	}
	stale := fileCall(t, a, token, "conversations_file_upload", start)
	discard := chatFileInput{conv, fileChunkInput{ID: stale.ID}}
	fileCall(t, a, token, "conversations_file_discard", discard)
	if r := testAutomationCall(a, token, "conversations_file_upload", operations.NewID(time.Now()), discard); r.Error == nil {
		t.Fatal("cancelled upload survived")
	}
}

func TestAutomationNodeChatFiles(t *testing.T) {
	a, b, rt := peerImageFixture(t)
	node := b.Chat.Target().Node
	scopes := map[string][]string{"node": {node}, "conversations": {"*"}}
	_, token := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, scopes)
	_, edit := grantTestAutomation(t, a, []string{"read", "edit"}, scopes)
	prepared := testAutomationCall(a, token, "node_chat_prepare", operations.NewID(time.Now()), prepareNodeInput{Target: node})
	var ref nodeChatReceipt
	if prepared.Error != nil || json.Unmarshal(compactResult(prepared.Data), &ref) != nil || !conversation.ValidID(ref.Conversation) {
		t.Fatalf("prepare: %v", prepared.Error)
	}
	upload := nodeFileInput{Target: node, Conversation: ref.Conversation, Transfer: fileChunkInput{Name: "示例.zip", Size: 3, Data: "AAEC", Final: true}}
	file := fileCall(t, a, token, "node_chat_file_upload", upload)
	sync := nodeFileInput{Target: node, Conversation: ref.Conversation, Transfer: fileChunkInput{ID: file.ID}}
	if denied := testAutomationCall(a, edit, "node_chat_file_sync", operations.NewID(time.Now()), sync); denied.Error == nil {
		t.Fatal("edit grants outbound transfer")
	}
	send := nodeChatSendInput{Target: node, Conversation: ref.Conversation, Text: "keep this", AttachmentIDs: []string{file.ID}}
	if r := testAutomationCall(a, token, "node_chat_send", operations.NewID(time.Now()), send); r.Error == nil || r.Error.Code != "file_transfer_failed" {
		t.Fatalf("incomplete file sent: %v", r.Error)
	}
	if m := fileCall(t, a, token, "node_chat_file_sync", sync); !m.Done || m.Next != 3 {
		t.Fatal("bad transfer result")
	}
	fileCall(t, a, token, "node_chat_file_cancel", sync)
	if r := testAutomationCall(a, token, "node_chat_send", operations.NewID(time.Now()), send); r.Error == nil {
		t.Fatal("cancelled file sent")
	}
	fileCall(t, a, token, "node_chat_file_sync", sync)
	imageID, _ := stageAutomationPeerImage(t, a, token, node, ref.Conversation)
	send.AttachmentIDs = append(send.AttachmentIDs, imageID)
	op := operations.NewID(time.Now())
	for range 2 {
		if r := testAutomationCall(a, token, "node_chat_send", op, send); r.Error != nil {
			t.Fatal(r.Error)
		}
	}
	var localID string
	select {
	case sub := <-rt.submissions:
		if len(sub.Files) != 1 || sub.Text != send.Text || len(sub.Images) != 1 || sub.Files[0].ID == file.ID {
			t.Fatal("bad remote mapping")
		}
		localID = sub.Files[0].ID
	case <-time.After(5 * time.Second):
		t.Fatal("peer input missing")
	}
	read := nodeChatReadInput{Target: node, Conversation: ref.Conversation, Action: "file_read", Transfer: &wire.ImageTransfer{ID: localID, Variant: "file"}}
	readAutomationPeerImage(t, a, token, read, upload.Transfer.Data)
	history := testAutomationCall(a, token, "node_chat_read", "", nodeChatReadInput{Target: node, Conversation: ref.Conversation, Action: "history"})
	var result struct{ Page conversation.Page }
	if history.Error != nil || json.Unmarshal(compactResult(history.Data), &result) != nil || len(result.Page.Messages) != 1 {
		t.Fatal("peer history unavailable", history.Error)
	}
	blocks := result.Page.Messages[0].Blocks
	if len(blocks) != 3 || blocks[0].Type != "file" || blocks[0].Image.ID != localID || blocks[1].Type != "image" || blocks[2].Text != send.Text {
		t.Fatalf("bad block order: %+v", blocks)
	}
	failed := fileCall(t, a, token, "node_chat_file_upload", upload)
	sync.Transfer.ID = failed.ID
	fileCall(t, a, token, "node_chat_file_discard", sync)
	if r := testAutomationCall(a, token, "node_chat_file_sync", operations.NewID(time.Now()), sync); r.Error == nil {
		t.Fatal("discarded file was still usable")
	}
}
