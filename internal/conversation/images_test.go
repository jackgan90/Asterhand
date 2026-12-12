package conversation

import (
	"encoding/base64"
	"image"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

func imageService(t *testing.T) (*Service, *summarizingRuntime) {
	t.Helper()
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { records.Close() })
	rt := &summarizingRuntime{}
	rt.capabilities = &Capabilities{History: true, DurableReceipts: true, ImageInput: true}
	s := New(model.ID(), records, rt)
	s.EnableImages(t.TempDir())
	t.Cleanup(func() { s.Close() })
	return s, rt
}

func uploadDraft(t *testing.T, s *Service, owner string) string {
	t.Helper()
	data, err := chatmedia.PNG(image.NewNRGBA(image.Rect(0, 0, 2, 2)))
	if err != nil {
		t.Fatal(err)
	}
	return queueCallOK(t, s, Request{Action: "image_upload", ImageOwner: owner, Transfer: &ImageTransfer{
		Name: "private.png", Data: base64.StdEncoding.EncodeToString(data), Final: true,
	}}).Media.ID
}

func TestImageTitleStaysLocal(t *testing.T) {
	for _, lost := range []bool{false, true} {
		s, rt := imageService(t)
		rt.loseReply = lost
		rt.historyPages = []Page{{Messages: []Message{
			{Role: "user", Blocks: []Block{{Type: "image"}}},
			{Role: "assistant", Blocks: []Block{{Type: "text", Text: "A garden"}}},
		}}}
		conv := queueCallOK(t, s, Request{Action: "create", Operation: model.ID()}).Conversation.ID
		op := model.ID()
		_, err := s.Call(t.Context(), Request{Target: s.Target(), Action: "submit", Conversation: conv, Operation: op, ImageIDs: []string{uploadDraft(t, s, "")}})
		if !lost && err != nil {
			t.Fatal(err)
		}
		rt.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true}
		if _, _, err := s.reconcile(t.Context(), op); err != nil {
			t.Fatal(err)
		}
		s.wg.Wait()
		if got := queueCallOK(t, s, Request{Action: "select", Conversation: conv}).Conversation.Title; got != "private.png" {
			t.Errorf("local title: %q", got)
		}
		if rt.summaryCalls.Load() != 0 || rt.historyCalls.Load() == 0 {
			t.Errorf("lost=%v, image-only summary sent %+v", lost, rt.lastInput)
		}
	}
}

func TestReplacingDraftReleasesUploads(t *testing.T) {
	s, _ := imageService(t)
	const other = "automation"
	owned := uploadDraft(t, s, other)
	keep := uploadDraft(t, s, "")
	for range 65 {
		id := uploadDraft(t, s, "")
		queueCallOK(t, s, Request{Action: "image_draft", ImageIDs: []string{keep, id}})
		queueCallOK(t, s, Request{Action: "image_draft", ImageIDs: []string{keep}})
	}
	batch := uploadDraft(t, s, "")
	incomplete := queueCallOK(t, s, Request{Action: "image_upload", Transfer: &ImageTransfer{Name: "large.png", Data: "AQID"}}).Media.ID
	queueCallOK(t, s, Request{Action: "image_discard", ImageIDs: []string{owned, keep, batch, incomplete}})
	if _, err := s.media.Resolve("", []string{batch}); err == nil {
		t.Fatal("failed batch still occupies a slot")
	}
	if _, err := s.media.Resolve(other, []string{owned}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.media.Resolve("", []string{keep}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Call(t.Context(), Request{Target: s.Target(), Action: "image_upload", Transfer: &ImageTransfer{ID: incomplete, Offset: 3, Data: "AQID"}}); err == nil {
		t.Fatal("partial upload survived discard")
	}
}

func TestRemovedDraftCannotDiscardQueuedImage(t *testing.T) {
	s, rt, _ := queueFixture(t)
	s.EnableImages(t.TempDir())
	rt.capabilities = &Capabilities{History: true, DurableReceipts: true, ImageInput: true}
	rt.prepareGate = make(chan struct{})
	conv := queueCallOK(t, s, Request{Action: "create", Operation: model.ID()}).Conversation.ID
	id := uploadDraft(t, s, "")
	ids := []string{id}
	queueCallOK(t, s, Request{Action: "image_draft", ImageIDs: ids})
	queueCallOK(t, s, Request{Action: "enqueue", Operation: model.ID(), Conversation: conv, ImageIDs: ids})
	queueCallOK(t, s, Request{Action: "image_draft", ImageIDs: ids})
	queueCallOK(t, s, Request{Action: "image_draft"})
	queueCallOK(t, s, Request{Action: "image_discard", ImageIDs: ids})
	close(rt.prepareGate)
	sub := waitQueueSend(t, rt).submission
	if len(sub.Images) != 1 || sub.Images[0].Image.ID != id {
		t.Fatal(sub)
	}
	if err := sub.Images[0].Decode(t.Context(), func(im image.Image) error { return nil }); err != nil {
		t.Fatal(err)
	}
	completeQueueTurn(t, s, rt)
}
