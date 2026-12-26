package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

type peerImageRuntime struct {
	automationChatRuntime
	mu          sync.Mutex
	vision      bool
	history     map[string][]conversation.Message
	submissions chan conversation.Submission
}

func TestPeerChatMissingImageKeepsLocalPlaceholder(t *testing.T) {
	m, visible := peerMessage(conversation.Message{Role: "assistant", Blocks: []conversation.Block{
		{Type: "image", Text: "discard runtime detail"},
	}})
	if !visible || len(m.Blocks) != 1 || m.Blocks[0].Type != "image" || m.Blocks[0].Image != nil || m.Blocks[0].Text != "" {
		t.Fatal("missing attachment must render the same placeholder locally and remotely")
	}
}

func (rt *peerImageRuntime) Describe() (conversation.Descriptor, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	d, err := rt.automationChatRuntime.Describe()
	d.Capabilities.ImageInput = rt.vision
	d.Capabilities.ImageOutput = true
	return d, err
}

func (rt *peerImageRuntime) Submit(ctx context.Context, b conversation.Binding, sub conversation.Submission) (conversation.Receipt, error) {
	rt.mu.Lock()
	m := conversation.Message{ID: model.ID(), Turn: sub.ID, Role: "user"}
	if sub.Text != "" {
		m.Blocks = append(m.Blocks, conversation.Block{Type: "text", Text: sub.Text})
	}
	for _, im := range sub.Images {
		m.Blocks = append(m.Blocks, conversation.Block{Type: "image", Image: &im.Image})
	}
	for range sub.Files {
		m.Blocks = append(m.Blocks, conversation.Block{Type: "file"})
	}
	rt.history[b.Key] = append(rt.history[b.Key], m)
	rt.mu.Unlock()
	rt.submissions <- sub
	return rt.automationChatRuntime.Submit(ctx, b, sub)
}

func (rt *peerImageRuntime) History(_ context.Context, b conversation.Binding, _ int, _ string) (conversation.Page, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	var page conversation.Page
	for _, m := range rt.history[b.Key] {
		m.Blocks = append([]conversation.Block(nil), m.Blocks...)
		page.Messages = append(page.Messages, m)
	}
	return page, nil
}

func peerImageFixture(t *testing.T) (*App, *App, *peerImageRuntime) {
	t.Helper()
	left, right := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	a, b := left.app, right.app
	rt := &peerImageRuntime{vision: true, history: make(map[string][]conversation.Message), submissions: make(chan conversation.Submission, 12)}
	_ = b.Chat.Close()
	b.Chat = conversation.New(b.Config.Get().NodeID, b.Store, rt)
	b.Chat.EnableImages(t.TempDir())
	b.Chat.Start()
	pairNodes(t, left, right)
	return a, b, rt
}

func callChatForImage(t *testing.T, a *App, target conversation.Target, r conversation.Request) conversation.Response {
	t.Helper()
	r.Target = target
	resp, err := (chatRouter{a}).Call(t.Context(), r)
	if err != nil || resp.Target != target {
		t.Fatalf("%s: %v (target %v)", r.Action, err, resp.Target)
	}
	return resp
}

func stageChatImage(t *testing.T, a *App, target conversation.Target, seed int) (string, []byte) {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, 103+seed, 103))
	_, _ = rand.New(rand.NewSource(int64(seed))).Read(im.Pix)
	var data bytes.Buffer
	if err := png.Encode(&data, im); err != nil {
		t.Fatal(err)
	}
	if data.Len() <= wire.ImageChunk {
		t.Fatal("fixture must span multiple chunks")
	}
	upload := conversation.ImageTransfer{Name: fmt.Sprintf("场景-%d.png", seed)}
	for upload.Offset < data.Len() {
		end := min(data.Len(), upload.Offset+wire.ImageChunk)
		upload.Final = end == data.Len()
		upload.Data = base64.StdEncoding.EncodeToString(data.Bytes()[upload.Offset:end])
		result := callChatForImage(t, a, target, conversation.Request{Action: "image_upload", Transfer: &upload}).Media
		if result == nil || result.Next != end || result.Done != upload.Final {
			t.Fatal("incorrect upload progress")
		}
		upload.Name, upload.Offset, upload.ID = "", result.Next, result.ID
	}
	return upload.ID, data.Bytes()
}

func readChatImage(t *testing.T, a *App, target conversation.Target, conv, id, variant string) []byte {
	t.Helper()
	var data []byte
	for {
		x := &conversation.ImageTransfer{ID: id, Variant: variant, Offset: len(data)}
		media := callChatForImage(t, a, target, conversation.Request{Action: "image_read", Conversation: conv, Transfer: x}).Media
		if media == nil || media.ID != id || media.Next <= len(data) {
			t.Fatal("invalid image chunk")
		}
		chunk, err := base64.StdEncoding.DecodeString(media.Data)
		data = append(data, chunk...)
		if err != nil || len(data) != media.Next {
			t.Fatal("incomplete image")
		}
		if media.Done {
			return data
		}
	}
}

func TestPeerChatImageDraftAndHistory(t *testing.T) {
	a, b, rt := peerImageFixture(t)
	dest := b.Chat.Target()
	call := func(r conversation.Request) conversation.Response {
		t.Helper()
		return callChatForImage(t, a, dest, r)
	}
	for _, app := range []*App{a, b} {
		id, _ := stageChatImage(t, app, app.Chat.Target(), 0)
		callChatForImage(t, app, app.Chat.Target(), conversation.Request{Action: "image_draft", ImageIDs: []string{id}, Quality: "low"})
	}
	var ids []string
	var originals [][]byte
	for i := range wire.MaxImages {
		id, raw := stageChatImage(t, a, dest, i+1)
		ids, originals = append(ids, id), append(originals, raw)
	}
	call(conversation.Request{Action: "image_draft", ImageIDs: ids, Quality: "high"})
	rt.mu.Lock()
	rt.vision = false
	rt.mu.Unlock()
	conv := call(conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	req := conversation.Request{Target: dest, Action: "enqueue", Operation: model.ID(), Conversation: conv, ImageIDs: ids, Quality: "high", Text: "比较这些图"}
	if _, err := (chatRouter{a}).Call(t.Context(), req); err == nil || conversation.PublicError(err).Code != "model_no_vision" {
		t.Fatalf("wrong vision rejection: %v", err)
	}
	hello := call(conversation.Request{Action: "peer_hello"})
	if hello.Capabilities.ImageInput || len(hello.DraftImages) != len(ids) || hello.DraftQuality != "high" || rt.sends.Load() != 0 {
		t.Fatal("vision rejection submitted a turn or lost the draft")
	}
	rt.mu.Lock()
	rt.vision = true
	rt.mu.Unlock()
	resp := call(req)
	if resp.QueueItem == nil || len(resp.QueueItem.Images) != len(ids) {
		t.Fatal("missing peer image references after acceptance")
	}
	var sub conversation.Submission
	select {
	case sub = <-rt.submissions:
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not submit")
	}
	if sub.Text != req.Text || sub.Quality != req.Quality || sub.Source == "" || len(sub.Images) != len(ids) {
		t.Fatal("wrong submission")
	}
	if hello = call(conversation.Request{Action: "peer_hello"}); !hello.Capabilities.ImageInput || len(hello.DraftImages) != 0 {
		t.Fatal("accepted images still staged")
	}
	for _, app := range []*App{a, b} {
		if local, quality := app.Chat.ImageDraft(""); len(local) != 1 || quality != "low" {
			t.Fatal("peer send modified a local draft")
		}
	}
	page := call(conversation.Request{Action: "history", Conversation: conv}).Page
	if page == nil || len(page.Messages) != 1 || len(page.Messages[0].Blocks) != len(ids)+1 {
		t.Fatal("incomplete history")
	}
	for i, file := range sub.Images {
		img := page.Messages[0].Blocks[i+1].Image
		if img == nil || img.ID == ids[i] || *img != file.Image || *img != resp.QueueItem.Images[i] {
			t.Fatal("wrong image references", i)
		}
		if !bytes.Equal(readChatImage(t, a, dest, conv, img.ID, "original"), originals[i]) {
			t.Fatal("original content or order changed", i)
		}
	}
	id := sub.Images[0].Image.ID
	for _, variant := range []string{"thumbnail", "preview"} {
		raw := readChatImage(t, a, dest, conv, id, variant)
		if _, _, err := image.DecodeConfig(bytes.NewReader(raw)); err != nil {
			t.Fatal(variant, err)
		}
	}
	other := call(conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	read := conversation.Request{Target: dest, Action: "image_read", Conversation: other, Transfer: &conversation.ImageTransfer{ID: id, Variant: "original"}}
	if _, err := (chatRouter{a}).Call(t.Context(), read); err == nil {
		t.Fatal("original available in unrelated conversation")
	}
	changeIncoming(t, b, a, false, false)
	read.Conversation = conv
	if _, err := (chatRouter{a}).Call(t.Context(), read); err == nil {
		t.Fatal("original available after revocation")
	}
}
