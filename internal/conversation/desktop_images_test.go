package conversation

import (
	"encoding/base64"
	"image"
	"slices"
	"testing"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

func desktopCopy(t *testing.T, s *Service, guard wire.ImageAppend) Request {
	t.Helper()
	data, err := chatmedia.PNG(image.NewNRGBA(image.Rect(0, 0, 3, 2)))
	if err != nil {
		t.Fatal(err)
	}
	guard.ID = model.ID()
	r := Request{Target: s.Target(), Action: "image_upload", ImageAppend: &guard,
		Transfer:    &ImageTransfer{Name: "image.png", Data: base64.StdEncoding.EncodeToString(data), Final: true},
		CallContext: CallContext{DesktopSession: model.ID(), DesktopActive: func() bool { return true }}}
	result, err := s.AppendDesktopImage(t.Context(), r, localDesktopOwner)
	if err != nil {
		t.Fatal(err)
	}
	r.ImageIDs = []string{result.Media.ID}
	r.Action, r.Transfer = "image_draft", nil
	return r
}

func localDesktopOwner() (string, error) { return "", nil }

func TestDesktopImageAppendAndReceipt(t *testing.T) {
	s, _ := imageService(t)
	previous := []string{uploadDraft(t, s, ""), uploadDraft(t, s, "")}
	queueCallOK(t, s, Request{Action: "image_draft", ImageIDs: previous, Quality: "high", DraftSlot: "new"})
	r := desktopCopy(t, s, wire.ImageAppend{Previous: previous, Slot: "new", Quality: "high"})
	check := func(request Request, success bool) {
		t.Helper()
		res, err := s.AppendDesktopImage(t.Context(), request, localDesktopOwner)
		if success != (err == nil) {
			t.Fatalf("success=%t, got %v", success, err)
		}
		if success && (!slices.Equal(imageIDs(res.DraftImages), append(previous, r.ImageIDs[0])) || res.DraftQuality != "high") {
			t.Fatalf("wrong receipt: %+v", res.DraftImages)
		}
	}
	for _, modify := range []func(*Request){
		func(x *Request) { x.DesktopSession = model.ID() },
		func(x *Request) { x.DesktopActive = func() bool { return false } },
		func(x *Request) { x.ImageAppend.Receipt = true },
		func(x *Request) { x.ImageAppend.Slot = "" },
		func(x *Request) { x.ImageAppend.Previous = []string{previous[1], previous[0]} },
		func(x *Request) { x.ImageIDs = []string{previous[1]} },
	} {
		x, guard := r, *r.ImageAppend
		x.ImageAppend = &guard
		modify(&x)
		check(x, false)
	}
	if _, err := s.Call(t.Context(), r); err == nil {
		t.Fatal("conditional draft accepted as replacement")
	}
	if got, _ := s.DraftForSlot("", "new"); !slices.Equal(imageIDs(got), previous) {
		t.Fatal("uncommitted copy appeared in draft")
	}
	check(r, true)
	r.ImageAppend.Receipt = true
	check(r, true)
	r.ImageAppend.Receipt = false
	check(r, true)
	r.Action = "image_discard"
	if _, err := s.AppendDesktopImage(t.Context(), r, localDesktopOwner); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ImageDraft(""); len(got) != 0 {
		t.Fatal("new conversation copy entered quick input")
	}
	if _, err := s.mediaDrafts.store.Resolve("", r.ImageIDs); err != nil {
		t.Fatal("discard deleted a committed copy")
	}
}

func TestDesktopImageAppendDetectsChangesAndReleasesOnlyItsCopy(t *testing.T) {
	s, _ := imageService(t)
	prior := []string{uploadDraft(t, s, "")}
	queueCallOK(t, s, Request{Action: "image_draft", ImageIDs: prior, Quality: "high"})
	r := desktopCopy(t, s, wire.ImageAppend{Quality: "high", Previous: prior})
	queueCallOK(t, s, Request{Action: "image_draft", ImageIDs: prior, Quality: "low"})
	if _, err := s.AppendDesktopImage(t.Context(), r, localDesktopOwner); err == nil {
		t.Fatal("draft quality change lost")
	}
	r.Action = "image_discard"
	if _, err := s.AppendDesktopImage(t.Context(), r, func() (string, error) {
		t.Fatal("discard attempted to resolve a replacement owner")
		return "", nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, quality := s.ImageDraft(""); quality != "low" || !slices.Equal(prior, imageIDs(got)) {
		t.Fatal("changed draft lost")
	}
	if _, err := s.mediaDrafts.store.Resolve("", r.ImageIDs); err == nil {
		t.Fatal("staged copy survived")
	}
	if _, err := s.mediaDrafts.store.Resolve("", prior); err != nil {
		t.Fatal("prior image lost")
	}
}

func TestDesktopImageSharedTopicRequiresCurrentMembershipAndJoin(t *testing.T) {
	s, _ := imageService(t)
	id := queueCallOK(t, s, Request{Action: "create", Operation: model.ID()}).Conversation.ID
	peer := model.Peer{ID: model.ID(), PairID: model.ID(), Chat: true}
	if err := s.catalog.store.Put("chat-peer-owner", id, peer.ID+"."+peer.PairID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ joined, allowed bool }{{false, false}, {true, true}, {true, false}} {
		if err := s.catalog.store.Put("peer", peer.ID, peer); err != nil {
			t.Fatal(err)
		}
		r := desktopCopy(t, s, wire.ImageAppend{Quality: "auto", Slot: id, Joined: tc.joined})
		_, err := s.AppendDesktopImage(t.Context(), r, localDesktopOwner)
		if (err == nil) != tc.allowed {
			t.Fatalf("join=%v allowed=%v got %v", tc.joined, tc.allowed, err)
		}
		if tc.allowed {
			queueCallOK(t, s, Request{Action: "image_draft", DraftSlot: id})
			peer.PairID = model.ID()
		}
	}
}
