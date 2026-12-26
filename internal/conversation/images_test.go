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
	return queueCallOK(t, s, Request{CallContext: CallContext{ImageOwner: owner}, Action: "image_upload", Transfer: &ImageTransfer{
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
	if _, err := s.mediaDrafts.store.Resolve("", []string{batch}); err == nil {
		t.Fatal("failed batch still occupies a slot")
	}
	if _, err := s.mediaDrafts.store.Resolve(other, []string{owned}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.mediaDrafts.store.Resolve("", []string{keep}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Call(t.Context(), Request{Target: s.Target(), Action: "image_upload", Transfer: &ImageTransfer{ID: incomplete, Offset: 3, Data: "AQID"}}); err == nil {
		t.Fatal("partial upload survived discard")
	}
}

func TestImageDraftSlotsFollowTopicsAndReceipts(t *testing.T) {
	s, _ := imageService(t)
	for _, owner := range []string{"", "outgoing-pair"} {
		a, b := uploadDraft(t, s, owner), uploadDraft(t, s, owner)
		topic := model.ID()
		for slot, id := range map[string]string{"": a, topic: b} {
			queueCallOK(t, s, Request{CallContext: CallContext{ImageOwner: owner}, Action: "image_draft", DraftSlot: slot, ImageIDs: []string{id}, Quality: "high"})
		}
		s.ClearSentImages(owner, []string{a})
		if got, _ := s.ImageDraft(owner); len(got) != 0 {
			t.Fatal("confirmed image retained", got)
		}
		if got, q := s.DraftForSlot(owner, topic); len(got) != 1 || got[0].ID != b || q != "high" {
			t.Fatal("late acknowledgement crossed topics", got)
		}
		if _, err := s.mediaDrafts.store.Resolve(owner, []string{b}); err != nil {
			t.Fatal("other draft lost its image", err)
		}
		queueCallOK(t, s, Request{CallContext: CallContext{ImageOwner: owner}, Action: "image_draft", DraftSlot: topic})
		if _, err := s.mediaDrafts.store.Resolve(owner, []string{b}); err == nil {
			t.Fatal("cleared image stayed live")
		}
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
	resp := queueCallOK(t, s, Request{Action: "enqueue", Operation: model.ID(), Conversation: conv, ImageIDs: ids})
	if resp.QueueItem == nil || len(resp.QueueItem.Images) != 1 || resp.QueueItem.Images[0].ID != id {
		t.Fatal("queued attachment missing from local acknowledgement")
	}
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

func TestImageFailureEvictionReleasesOnlyUnreferencedOwnerUploads(t *testing.T) {
	s, _ := imageService(t)
	const owner = "peer-pair.thread"
	discard, keep, other := uploadDraft(t, s, owner), uploadDraft(t, s, owner), uploadDraft(t, s, "other")
	queueCallOK(t, s, Request{CallContext: CallContext{ImageOwner: owner}, Action: "image_draft", ImageIDs: []string{keep}})
	removed := &queuedOperation{request: Request{CallContext: CallContext{ImageOwner: owner}, ImageIDs: []string{discard, keep, other}}}
	s.mu.Lock()
	slot := s.slotLocked(DefaultRole)
	slot.queueFailures = []*queuedOperation{removed}
	for i := 1; i < QueueMessageLimit; i++ {
		slot.queueFailures = append(slot.queueFailures, &queuedOperation{})
	}
	failed := &queuedOperation{item: QueueItem{Kind: "send", State: "failed"}}
	slot.queue = []*queuedOperation{failed}
	settled := s.settleQueueFailureLocked(slot, failed)
	s.mu.Unlock()
	if !settled {
		t.Fatal("failed item not retained")
	}
	if _, err := s.mediaDrafts.store.Resolve(owner, []string{discard}); err == nil {
		t.Fatal("evicted image still staged")
	}
	if _, err := s.mediaDrafts.store.Resolve(owner, []string{keep}); err != nil {
		t.Fatal("draft reference lost")
	}
	if _, err := s.mediaDrafts.store.Resolve("other", []string{other}); err != nil {
		t.Fatal("unrelated owner image discarded")
	}
}

func TestConversationServiceIsolatedHDRUploadAndPixelRead(t *testing.T) {
	s, _ := imageService(t)
	rgbe := append([]byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 1\n"), 128, 64, 32, 130)
	up := queueCallOK(t, s, Request{
		Action: "image_upload",
		Transfer: &ImageTransfer{
			Name:  "probe.hdr",
			Data:  base64.StdEncoding.EncodeToString(rgbe),
			Final: true,
		},
	})
	if up.Media == nil || up.Media.Image == nil || !up.Media.Image.HDR || up.Media.Image.Format != "hdr" {
		t.Fatalf("unexpected hdr upload: %+v", up.Media)
	}
	pix := queueCallOK(t, s, Request{
		Action:   "image_read",
		Transfer: &ImageTransfer{ID: up.Media.ID, Variant: "pixel", X: 0, Y: 0},
	})
	if pix.Media == nil || pix.Media.SampleFormat != "float" || len(pix.Media.RGBA) != 4 || pix.Media.RGBA[0] != 2 {
		t.Fatalf("unexpected hdr pixel read: %+v", pix.Media)
	}
}
