package app

import (
	"bytes"
	"context"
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

type imageBackend struct {
	automationChatRuntime
	received chan string
	vision   bool
}

func (r *imageBackend) Describe() (conversation.Descriptor, error) {
	d, e := r.automationChatRuntime.Describe()
	d.Capabilities.ImageInput = r.vision
	return d, e
}
func (r *imageBackend) Submit(ctx context.Context, b conversation.Binding, s conversation.Submission) (conversation.Receipt, error) {
	if len(s.Images) != 1 || s.Text != "" {
		return conversation.Receipt{}, conversation.FailKey("rejected", "err.chatimage.invalid")
	}
	err := s.Images[0].Decode(ctx, func(im image.Image) error { r.received <- s.ID; return nil })
	if err != nil {
		return conversation.Receipt{}, err
	}
	return r.automationChatRuntime.Submit(ctx, b, s)
}
func TestAutomationChatImages(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	a.Chat.Close()
	rt := &imageBackend{received: make(chan string, 2)}
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	a.Chat.EnableImages(t.TempDir())
	a.Chat.Start()
	req := conversation.Request{Action: "create", Target: a.Chat.Target(), Operation: model.ID()}
	c, e := a.Chat.Call(t.Context(), req)
	if e != nil {
		t.Fatal(e)
	}
	id := c.Conversation.ID
	_, token := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, map[string][]string{"conversations": {id}})
	var data bytes.Buffer
	png.Encode(&data, image.NewNRGBA(image.Rect(0, 0, 3, 2)))
	transfer := conversation.ImageTransfer{Data: base64.StdEncoding.EncodeToString(data.Bytes()), Name: "foo.png", Final: true}
	reply := testAutomationCall(a, token, "conversations_image_upload", operations.NewID(time.Now()), chatImageInput{id, transfer})
	var result conversation.ImageResult
	if reply.Error != nil || json.Unmarshal(compactResult(reply.Data), &result) != nil || result.Image == nil || result.Image.Width != 3 {
		t.Fatal(reply)
	}
	send := automation.ConversationSend{ID: id, Text: "", ImageIDs: []string{result.ID}}
	if denied := testAutomationCall(a, token, "conversations_send", operations.NewID(time.Now()), send); denied.Error == nil || denied.Error.Code != "model_no_vision" {
		t.Fatal(denied)
	}
	rt.vision = true
	op := operations.NewID(time.Now())
	for range 2 {
		if reply = testAutomationCall(a, token, "conversations_send", op, send); reply.Error != nil {
			t.Fatal(reply)
		}
	}
	var turn string
	select {
	case turn = <-rt.received:
	case <-time.After(4 * time.Second):
		t.Fatal("no pixels")
	}
	await(t, "one runtime call", func() bool { return rt.sends.Load() == 1 })
	rt.messages = []conversation.Message{{ID: model.ID(), Role: "user", Turn: turn, Blocks: []conversation.Block{{Type: "image"}}}}
	reply = testAutomationCall(a, token, "messages_list", "", automation.MessagesList{Conversation: id})
	if reply.Error != nil || !bytes.Contains(compactResult(reply.Data), []byte(result.ID)) {
		t.Fatal(reply)
	}
	read := chatImageInput{id, conversation.ImageTransfer{ID: result.ID, Variant: "original"}}
	reply = testAutomationCall(a, token, "conversations_image_read", "", read)
	if reply.Error != nil || !bytes.Contains(compactResult(reply.Data), []byte(transfer.Data)) {
		t.Fatal(reply)
	}
	read.Conversation = model.ID()
	if denied := testAutomationCall(a, token, "conversations_image_read", "", read); denied.Error == nil {
		t.Fatal("cross-conversation read")
	}
}
