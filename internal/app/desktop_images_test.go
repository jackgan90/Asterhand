package app

import (
	"encoding/base64"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

func peerDesktopCopy(t *testing.T, a *App, target conversation.Target, slot string) (conversation.Request, model.Peer) {
	t.Helper()
	p, err := a.Peers.Get(target.Node)
	if err != nil {
		t.Fatal(err)
	}
	_, raw := stageChatImage(t, a, a.Chat.Target(), 1)
	guard := &wire.ImageAppend{ID: model.ID(), Slot: slot, Scope: model.Digest([]byte(p.PairID))[:16], Quality: "auto"}
	req := conversation.Request{Action: "image_upload", Target: target, ImageAppend: guard,
		CallContext: conversation.CallContext{DesktopSession: model.ID(), DesktopActive: func() bool { return true }},
		Transfer:    &conversation.ImageTransfer{Name: "image.png", Data: base64.StdEncoding.EncodeToString(raw[:wire.ImageChunk])}}
	start := callChatForImage(t, a, target, req).Media
	req.Transfer = &conversation.ImageTransfer{ID: start.ID, Offset: start.Next, Final: true,
		Data: base64.StdEncoding.EncodeToString(raw[start.Next:])}
	return req, p
}

func TestPeerImageDesktopCopyUsesOriginalOwnerAcrossRePair(t *testing.T) {
	a, b, _ := peerImageFixture(t)
	dest := b.Chat.Target()
	for _, complete := range []bool{false, true} {
		req, p := peerDesktopCopy(t, a, dest, "new")
		id := req.Transfer.ID
		owner := outgoingImageOwner(p, dest.Role, "")
		if complete {
			callChatForImage(t, a, dest, req)
			req.Action, req.ImageIDs, req.Transfer = "image_draft", []string{id}, nil
			if _, err := a.Chat.OutboundImages(owner, req.ImageIDs); err != nil {
				t.Fatal(err)
			}
		}
		p.PairID = model.ID()
		if err := a.Store.Put("peer", p.ID, p); err != nil {
			t.Fatal(err)
		}
		if _, err := (chatRouter{a}).Call(t.Context(), req); err == nil {
			t.Fatal("upload followed a new pairing")
		}
		req.Action, req.ImageIDs, req.Transfer = "image_discard", []string{id}, nil
		callChatForImage(t, a, dest, req)
		if _, err := a.Chat.OutboundImages(owner, req.ImageIDs); err == nil {
			t.Fatal("original upload survived cleanup")
		}
		if got, _ := a.Chat.DraftForSlot(outgoingImageOwner(p, dest.Role, ""), "new"); len(got) != 0 {
			t.Fatal("copy leaked into new pairing")
		}
	}
}

func TestPeerImageDesktopCopyChecksGrantWithoutSending(t *testing.T) {
	a, b, rt := peerImageFixture(t)
	target := b.Chat.Target()
	conv := callChatForImage(t, a, target, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	rt.mu.Lock()
	rt.vision = false
	rt.mu.Unlock()
	for _, allowed := range []bool{true, false} {
		slot := conv
		if !allowed {
			slot = "new"
		}
		req, p := peerDesktopCopy(t, a, target, slot)
		noHost := req
		noHost.DesktopSession = ""
		if _, err := (chatRouter{a}).Call(t.Context(), noHost); err == nil || peerAction(req) {
			t.Fatal("conditional write allowed outside desktop")
		}
		id := callChatForImage(t, a, target, req).Media.ID
		req.Action, req.ImageIDs, req.Transfer = "image_draft", []string{id}, nil
		files, err := a.Chat.OutboundImages(outgoingImageOwner(p, target.Role, ""), req.ImageIDs)
		if err != nil {
			t.Fatal(err)
		}
		if !allowed {
			changeIncoming(t, b, a, false, false)
		}
		_, err = (chatRouter{a}).Call(t.Context(), req)
		if (err == nil) != allowed {
			t.Fatalf("grant=%t: %v", allowed, err)
		}
		got, _ := a.Chat.DraftForSlot(outgoingImageOwner(p, target.Role, ""), slot)
		if allowed && (len(got) != 1 || got[0].ID != id) || !allowed && len(got) != 0 {
			t.Fatalf("unexpected draft %v", got)
		}
		if rt.sends.Load() != 0 {
			t.Fatal("draft dispatched to model")
		}
		owner := incomingImageOwner(a.Chat.Target().Node+"."+p.PairID, conv)
		f := files[0]
		if b.Chat.StagedPeerImage(owner, id, f.Image.Name, f.Hash, f.Image.Size).ID != "" {
			t.Fatal("draft was uploaded to remote node")
		}
	}
}
