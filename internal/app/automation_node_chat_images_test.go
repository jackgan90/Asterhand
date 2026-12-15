package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func stageAutomationPeerImage(t *testing.T, a *App, token, node, id string) (string, string) {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewNRGBA(image.Rect(0, 0, 5, 3))); err != nil {
		t.Fatal(err)
	}
	raw := data.Bytes()
	var result conversation.ImageResult
	for i, part := range [][]byte{raw[:21], raw[21:]} {
		req := nodeChatImageUploadInput{Target: node, Conversation: id,
			Transfer: conversation.ImageTransfer{ID: result.ID, Offset: result.Next, Data: base64.StdEncoding.EncodeToString(part), Final: i == 1}}
		if i == 0 {
			req.Transfer.Name = "screenshot.png"
		}
		op := operations.NewID(time.Now())
		reply := testAutomationCall(a, token, "node_chat_image_upload", op, req)
		if reply.Error != nil || json.Unmarshal(compactResult(reply.Data), &result) != nil || result.ID == "" ||
			result.Next != req.Transfer.Offset+len(part) || result.Done != req.Transfer.Final {
			t.Fatalf("upload chunk %d: %v", i, reply.Error)
		}
		replay := testAutomationCall(a, token, "node_chat_image_upload", op, req)
		if replay.Error != nil || replay.Receipt == nil || !replay.Receipt.Accepted ||
			!bytes.Contains(replay.Receipt.Result, []byte(result.ID)) || bytes.Contains(replay.Receipt.Result, []byte(req.Transfer.Data)) ||
			bytes.Contains(replay.Receipt.Result, []byte("screenshot.png")) {
			t.Fatalf("upload replay %d: %v", i, replay.Error)
		}
		restricted := automation.Principal{Scopes: map[string][]string{"node": {node}, "conversations": {model.ID()}}}
		if authorizeReceipt(a.Automation.Registry, restricted, *replay.Receipt) == nil {
			t.Fatal("upload receipt visible after removing access to the conversation")
		}
	}
	if result.Image == nil || result.Image.Width != 5 || result.Image.Height != 3 {
		t.Fatal("upload did not complete")
	}
	return result.ID, base64.StdEncoding.EncodeToString(raw)
}

func readAutomationPeerImage(t *testing.T, a *App, token string, input nodeChatReadInput, expected string) {
	t.Helper()
	result := testAutomationCall(a, token, "node_chat_read", "", input)
	var data struct{ Media *conversation.ImageResult }
	if result.Error != nil || json.Unmarshal(compactResult(result.Data), &data) != nil ||
		data.Media == nil || !data.Media.Done || data.Media.ID != input.Transfer.ID || data.Media.Data != expected {
		t.Fatalf("read image (draft=%v): %v", input.Draft, result.Error)
	}
}

func TestAutomationNodeChatImages(t *testing.T) {
	a, b, rt := peerImageFixture(t)
	node := b.Chat.Target().Node
	scopes := map[string][]string{"node": {node}, "conversations": {"*"}}
	roles := []string{"read", "edit", "execute"}
	_, token := grantTestAutomation(t, a, roles, scopes)
	_, other := grantTestAutomation(t, a, roles, scopes)
	id, original := stageAutomationPeerImage(t, a, token, node, "")
	read := nodeChatReadInput{Target: node, Action: "image_read", Draft: true,
		Transfer: &conversation.ImageTransfer{ID: id, Variant: "original"}}
	readAutomationPeerImage(t, a, token, read, original)
	if reply := testAutomationCall(a, other, "node_chat_read", "", read); reply.Error == nil {
		t.Fatal("another caller could read a draft")
	}
	select {
	case <-rt.submissions:
		t.Fatal("staging submitted a message")
	default:
	}
	send := nodeChatSendInput{Target: node, ImageIDs: []string{id}, Quality: "high"}
	op := operations.NewID(time.Now())
	reply := testAutomationCall(a, token, "node_chat_send", op, send)
	var ref nodeChatReceipt
	if reply.Error != nil || json.Unmarshal(compactResult(reply.Data), &ref) != nil || ref.Conversation == "" || ref.Operation == "" {
		t.Fatalf("send image only: %v", reply.Error)
	}
	if again := testAutomationCall(a, token, "node_chat_send", op, send); again.Error != nil || again.Receipt == nil || !again.Receipt.Accepted {
		t.Fatalf("send replay: %v", again.Error)
	}
	var submitted conversation.Submission
	select {
	case submitted = <-rt.submissions:
	case <-time.After(5 * time.Second):
		t.Fatal("no peer submission")
	}
	if submitted.Text != "" || len(submitted.Images) != 1 || submitted.Quality != "high" {
		t.Fatal("image-only send changed on arrival")
	}
	if after := testAutomationCall(a, token, "node_chat_read", "", read); after.Error == nil {
		t.Fatal("accepted attachment still occupies the sender's upload quota")
	}
	history := nodeChatReadInput{Target: node, Action: "history", Conversation: ref.Conversation}
	page := testAutomationCall(a, token, "node_chat_read", "", history)
	remoteID := submitted.Images[0].Image.ID
	if page.Error != nil || !bytes.Contains(compactResult(page.Data), []byte(remoteID)) {
		t.Fatalf("missing image in history: %v", page.Error)
	}
	read.Conversation, read.Draft, read.Transfer.ID = ref.Conversation, false, remoteID
	readAutomationPeerImage(t, a, token, read, original)
	// Follow-up drafts are bound to this particular conversation and caller.
	next, _ := stageAutomationPeerImage(t, a, token, node, ref.Conversation)
	read.Draft, read.Transfer.ID = true, next
	readAutomationPeerImage(t, a, token, read, original)
	read.Conversation = ""
	if denied := testAutomationCall(a, token, "node_chat_read", "", read); denied.Error == nil {
		t.Fatal("could read a follow-up draft outside its conversation")
	}
	read.Draft = false
	if denied := testAutomationCall(a, token, "node_chat_read", "", read); denied.Error == nil || denied.Error.Code != "invalid_parameters" {
		t.Fatal("history image reads must identify a conversation")
	}
	send.Conversation, send.ImageIDs, send.Text = ref.Conversation, []string{next}, "explain"
	if denied := testAutomationCall(a, other, "node_chat_send", operations.NewID(time.Now()), send); denied.Error == nil {
		t.Fatal("another caller could send a draft")
	}
	if sent := testAutomationCall(a, token, "node_chat_send", operations.NewID(time.Now()), send); sent.Error != nil {
		t.Fatal("follow-up", sent.Error)
	}
	select {
	case follow := <-rt.submissions:
		if follow.Text != send.Text || len(follow.Images) != 1 {
			t.Fatal("unexpected extra submission or missing follow-up image")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no follow-up submission")
	}
}

type queuedPeerImageRuntime struct{ cancellablePeerRuntime }

func (rt *queuedPeerImageRuntime) Describe() (conversation.Descriptor, error) {
	d, err := rt.cancellablePeerRuntime.Describe()
	d.Capabilities.ImageInput = true
	return d, err
}

func TestAutomationNodeChatImageQueuedBehindReply(t *testing.T) {
	left, right := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	a, b := left.app, right.app
	_ = b.Chat.Close()
	b.Chat = conversation.New(b.Config.Get().NodeID, b.Store, &queuedPeerImageRuntime{})
	b.Chat.EnableImages(t.TempDir())
	b.Chat.Start()
	node := pairNodes(t, left, right).ID
	_, token := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, map[string][]string{"node": {node}, "conversations": {"*"}})
	send := func(req nodeChatSendInput) nodeChatReceipt {
		t.Helper()
		result := testAutomationCall(a, token, "node_chat_send", operations.NewID(time.Now()), req)
		var ref nodeChatReceipt
		if result.Error != nil || json.Unmarshal(compactResult(result.Data), &ref) != nil || ref.Turn == "" {
			t.Fatalf("enqueue: %v", result.Error)
		}
		return ref
	}
	first := send(nodeChatSendInput{Target: node, Text: "running"})
	await(t, "first turn running", func() bool {
		_, turn, err := b.Chat.OperationStatus(first.Operation)
		return err == nil && turn != nil && turn.Delivery == "accepted"
	})
	id, original := stageAutomationPeerImage(t, a, token, node, first.Conversation)
	second := send(nodeChatSendInput{Target: node, Conversation: first.Conversation, ImageIDs: []string{id}})
	read := nodeChatReadInput{Target: node, Conversation: first.Conversation, Action: "queue_item", Operation: second.Operation}
	result := testAutomationCall(a, token, "node_chat_read", "", read)
	var item struct {
		Queue *conversation.QueueItem `json:"queue_item"`
	}
	if result.Error != nil || json.Unmarshal(compactResult(result.Data), &item) != nil || item.Queue == nil ||
		len(item.Queue.Images) != 1 || item.Queue.Images[0].Name != "screenshot.png" || bytes.Contains(compactResult(result.Data), []byte(original)) {
		t.Fatalf("missing queue image metadata or unexpected payload: %v", result.Error)
	}
}

func TestAutomationNodeChatImageScopesAndFields(t *testing.T) {
	a, b, _ := peerImageFixture(t)
	node, conv := b.Chat.Target().Node, model.ID()
	_, token := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, map[string][]string{"node": {node}, "conversations": {conv}})
	for _, req := range []nodeChatImageUploadInput{
		{Target: node}, {Target: model.ID(), Conversation: conv}, {Target: node, Conversation: model.ID()},
	} {
		if result := testAutomationCall(a, token, "node_chat_image_upload", operations.NewID(time.Now()), req); result.Error == nil || result.Error.Code != "forbidden" {
			t.Fatalf("upload scope not enforced: %v", result.Error)
		}
	}
	for _, req := range []nodeChatReadInput{
		{Action: "history", Transfer: &conversation.ImageTransfer{ID: model.ID(), Variant: "original"}},
		{Action: "history", Draft: true}, {Action: "image_read"}, {Action: "image_generate"},
	} {
		req.Target, req.Conversation = node, conv
		if result := testAutomationCall(a, token, "node_chat_read", "", req); result.Error == nil || result.Error.Code != "invalid_parameters" {
			t.Fatalf("unexpected image fields accepted: %v", result.Error)
		}
	}
	id, _ := stageAutomationPeerImage(t, a, token, node, conv)
	read := nodeChatReadInput{Target: node, Action: "image_read", Draft: true, Transfer: &conversation.ImageTransfer{ID: id, Variant: "thumbnail"}}
	if result := testAutomationCall(a, token, "node_chat_read", "", read); result.Error == nil || result.Error.Code != "forbidden" {
		t.Fatal("new draft requires unrestricted conversation scope")
	}
	if !bytes.Contains(compactResult(automation.Schema[nodeChatReadInput]()), []byte("image_read")) {
		t.Fatal("missing image_read in the shared automation schema")
	}
}
