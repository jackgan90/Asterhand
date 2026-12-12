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

type stubImageGenerator struct{ count int }

func (g *stubImageGenerator) GeneratePNG(ctx context.Context, prompt string) ([]byte, error) {
	g.count++
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func TestAutomationGenerateImages(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	a.Chat.Close()
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, &automationChatRuntime{})
	a.Chat.EnableImages(t.TempDir())
	c, err := a.Chat.Call(t.Context(), conversation.Request{Action: "create", Target: a.Chat.Target(), Operation: model.ID()})
	if err != nil {
		t.Fatal(err)
	}
	id := c.Conversation.ID
	_, token := grantTestAutomation(t, a, []string{"read", "execute"}, map[string][]string{"conversations": {id}})
	input := generateImageInput{id, "draw a mountain"}
	name := "conversations_image_generate"
	if denied := testAutomationCall(a, token, name, operations.NewID(time.Now()), input); denied.Error == nil {
		t.Fatal("disabled")
	}
	gen := &stubImageGenerator{}
	a.Chat.EnableImageGeneration(gen)
	a.Chat.Start()
	if denied := testAutomationCall(a, token, name, operations.NewID(time.Now()), generateImageInput{model.ID(), input.Prompt}); denied.Error == nil {
		t.Fatal("scope")
	}
	op := operations.NewID(time.Now())
	var result conversation.ImageResult
	r := testAutomationCall(a, token, name, op, input)
	if r.Error != nil || json.Unmarshal(compactResult(r.Data), &result) != nil || result.Image == nil || result.Image.Width != 4 || result.ID == "" {
		t.Fatal(r)
	}
	// Replaying a write returns the receipt summary, without the first response's data.
	replay := testAutomationCall(a, token, name, op, input)
	var summary map[string]string
	if replay.Error != nil || replay.Receipt == nil || !replay.Receipt.Terminal() ||
		json.Unmarshal(replay.Receipt.Result, &summary) != nil || summary["image_id"] != result.ID || summary["conversation_id"] != id {
		t.Fatal(replay)
	}
	if gen.count != 1 {
		t.Fatal(gen.count)
	}
	read := chatImageInput{id, conversation.ImageTransfer{ID: result.ID, Variant: "pixel", X: 3, Y: 2}}
	if r := testAutomationCall(a, token, "conversations_image_read", "", read); r.Error != nil || !bytes.Contains(compactResult(r.Data), []byte("rgba")) {
		t.Fatal(r)
	}
}
