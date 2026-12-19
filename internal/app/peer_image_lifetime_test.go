package app

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

func TestPeerImageRetryAfterPartialUpload(t *testing.T) {
	for _, tc := range []struct {
		code    string
		uploads int32
	}{{"image_transfer_failed", 3}, {"busy", 3}, {"invalid_image", 4}} {
		t.Run(tc.code, func(t *testing.T) {
			a, b, rt := peerImageFixture(t)
			dest := b.Chat.Target()
			p, err := a.Peers.Get(dest.Node)
			if err != nil {
				t.Fatal(err)
			}
			conv := callChatForImage(t, a, dest, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
			x, _ := stageChatImage(t, a, dest, 1)
			y, _ := stageChatImage(t, a, dest, 2)
			var uploads atomic.Int32
			proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// The control frames are at most 4 KiB, both originals are larger.
				if r.URL.Path == "/v2/chat/images" && r.ContentLength > 4096 && uploads.Add(1) == 2 {
					if tc.code == "image_transfer_failed" {
						w.WriteHeader(http.StatusServiceUnavailable)
					} else {
						send(w, http.StatusOK, peerImageReply{Error: &conversation.Error{Code: tc.code}})
					}
					return
				}
				b.remote(w, r)
			}))
			proxy.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, Certificates: []tls.Certificate{b.Peers.TLS}}
			proxy.StartTLS()
			defer proxy.Close()
			p.Endpoint = proxy.URL
			req := conversation.Request{Target: dest, Action: "enqueue", Conversation: conv, Operation: model.ID(), ImageIDs: []string{x, y}}
			if _, err = a.sendPeerImages(t.Context(), p, req); err == nil || conversation.PublicError(err).Code != tc.code {
				t.Fatalf("unexpected first result: %v", err)
			}
			if rt.sends.Load() != 0 {
				t.Fatal("partial upload was submitted")
			}
			req.Operation = model.ID()
			if _, err = a.sendPeerImages(t.Context(), p, req); err != nil {
				t.Fatal(err)
			}
			if uploads.Load() != tc.uploads {
				t.Fatalf("expected %d original transfers including the failed attempt, got %d", tc.uploads, uploads.Load())
			}
			select {
			case sub := <-rt.submissions:
				if len(sub.Images) != 2 {
					t.Fatal("incomplete submission")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("retry did not dispatch")
			}
		})
	}
}

func TestPeerImageReceiptAppliesToOriginalDraftOnly(t *testing.T) {
	a, b, _ := peerImageFixture(t)
	dest := b.Chat.Target()
	p, err := a.Peers.Get(dest.Node)
	if err != nil {
		t.Fatal(err)
	}
	owner := outgoingImageOwner(p, dest.Role, "")
	x, _ := stageChatImage(t, a, dest, 1)
	y, _ := stageChatImage(t, a, dest, 2)
	key := peerImageOperation{p.ID, p.PairID, dest.Role, model.ID(), model.ID()}
	if !a.peerMedia.trackImages(key, owner, []string{x}) {
		t.Fatal("could not register sender IDs")
	}
	// A replacement host has edited the draft before the queue reconciled.
	callChatForImage(t, a, dest, conversation.Request{Action: "image_draft", ImageIDs: []string{x, y}, Quality: "high"})
	turn := &wire.Turn{Operation: key.operation, Conversation: key.conversation, Delivery: "accepted"}
	receipt := conversation.Response{QueueItem: &wire.QueueItem{Turn: turn}}
	changed := p
	changed.PairID = model.ID()
	a.observePeerImageReceipts(changed, &receipt)
	if draft, _ := a.Chat.ImageDraft(owner); len(draft) != 2 {
		t.Fatal("different pairing cleared a draft")
	}
	a.observePeerImageReceipts(p, &receipt)
	if draft, q := a.Chat.ImageDraft(owner); len(draft) != 1 || draft[0].ID != y || q != "high" {
		t.Fatal("receipt did not preserve later edit", draft, q)
	}
	if _, err := a.Chat.OutboundImages(owner, []string{x}); err == nil {
		t.Fatal("sender's old image still staged")
	}
}

func TestPeerImageReadAheadAndTransferRelease(t *testing.T) {
	a, b, _ := peerImageFixture(t)
	dest := b.Chat.Target()
	p, err := a.Peers.Get(dest.Node)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := b.Peers.Get(a.Chat.Target().Node)
	if err != nil {
		t.Fatal(err)
	}
	conv := callChatForImage(t, a, dest, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	senderID, raw := stageChatImage(t, a, dest, 1300)
	if len(raw) <= wire.PeerImageRange {
		t.Fatal("range test needs a second network read")
	}
	files, err := a.Chat.OutboundImages(outgoingImageOwner(p, dest.Role, ""), []string{senderID})
	if err != nil {
		t.Fatal(err)
	}
	owner := incomingImageOwner(receiver.ID+"."+receiver.PairID, conv)
	upload := func() string {
		image, err := a.uploadPeerImage(t.Context(), p, dest.Role, conv, files[0])
		if err != nil {
			t.Fatal(err)
		}
		return image.ID
	}
	id := upload()
	r := conversation.Request{Action: "image_read", Conversation: conv, Transfer: &wire.ImageTransfer{ID: id, Variant: "original"}}
	response := callChatForImage(t, a, dest, r)
	first, err := base64.StdEncoding.DecodeString(response.Media.Data)
	if err != nil || len(first) != wire.ImageChunk || !bytes.Equal(raw[:len(first)], first) {
		t.Fatal("incorrect desktop chunk")
	}
	a.peerMedia.mu.Lock()
	left := 0
	for _, buf := range a.peerMedia.ranges {
		left += len(buf.bytes)
	}
	a.peerMedia.mu.Unlock()
	if left != wire.PeerImageRange-wire.ImageChunk {
		t.Fatalf("unexpected read-ahead %d", left)
	}
	if got := readChatImage(t, a, dest, conv, id, "original"); !bytes.Equal(raw, got) {
		t.Fatal("multi-range read changed original")
	}
	a.discardPeerUploads(t.Context(), p, dest.Role, conv, []string{id})
	if _, err := b.Chat.OutboundImages(owner, []string{id}); err == nil {
		t.Fatal("abandoned partial batch survived discard")
	}
	if upload() != id {
		t.Fatal("retry changed attachment identity")
	}
	b.clearPeerMedia(receiver)
	if _, err := b.Chat.OutboundImages(owner, []string{id}); err == nil {
		t.Fatal("revoked upload survived without owner")
	}
}

func TestPeerImageRangeOnlyServesContiguousMatchingView(t *testing.T) {
	var m peerMedia
	key := peerReadKey{node: "A", pair: "pair", conversation: "thread", view: wire.ImageTransfer{ID: model.ID(), Variant: "preview"}}
	buf := peerReadRange{next: 12, bytes: []byte{1}, expires: time.Now().Add(time.Minute)}
	m.remainder(key, buf, 0)
	different := key
	different.view.Mip = 1
	if read, _ := m.take(different, 12); len(read.bytes) > 0 {
		t.Fatal("different view read a buffer")
	}
	if read, _ := m.take(key, 13); len(read.bytes) > 0 {
		t.Fatal("noncontiguous read consumed old buffer")
	}
	m.remainder(key, buf, 0)
	m.resetReads()
	m.remainder(key, buf, 0)
	if read, _ := m.take(key, 12); len(read.bytes) > 0 {
		t.Fatal("stale network reply repopulated read-ahead")
	}
}
