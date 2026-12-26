package app

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

// Generate a reproducible byte stream a chunk at a time. The large test
// deliberately exceeds the image limit without keeping the whole file in RAM.
func stagePeerFile(t *testing.T, a *App, target conversation.Target, size int) wire.Image {
	t.Helper()
	x := wire.ImageTransfer{Name: "屏幕.录制.mp4", Size: size}
	rng := rand.New(rand.NewSource(321))
	sum := sha256.New()
	buf := make([]byte, wire.FileChunk)
	for {
		n := min(size-x.Offset, len(buf))
		_, _ = rng.Read(buf[:n])
		_, _ = sum.Write(buf[:n])
		x.Data = base64.StdEncoding.EncodeToString(buf[:n])
		x.Final = x.Offset+n == size
		v := callChatForImage(t, a, target, conversation.Request{Action: "file_upload", Transfer: &x}).Media
		if v == nil || v.Next != x.Offset+n || v.Done != x.Final || !wire.ValidFileID(v.ID) {
			t.Fatal("invalid file progress")
		}
		if v.Done {
			if v.Image == nil || !validPeerFile(*v.Image) || v.Image.Size != size || v.Image.SHA256 != hex.EncodeToString(sum.Sum(nil)) {
				t.Fatal("staged file changed")
			}
			return *v.Image
		}
		x = wire.ImageTransfer{ID: v.ID, Offset: v.Next}
	}
}

func verifyPeerFileRead(t *testing.T, a *App, dest conversation.Target, conv string, file wire.Image) {
	t.Helper()
	sum := sha256.New()
	x := wire.ImageTransfer{ID: file.ID, Variant: "file"}
	for {
		v := callChatForImage(t, a, dest, conversation.Request{Action: "file_read", Conversation: conv, Transfer: &x}).Media
		if v == nil || v.ID != file.ID || v.Image == nil || *v.Image != file || v.Next == x.Offset && !v.Done {
			t.Fatal("invalid file download")
		}
		raw, err := base64.StdEncoding.DecodeString(v.Data)
		if err != nil || len(raw) > wire.FileChunk || v.Next != x.Offset+len(raw) {
			t.Fatal("invalid download range")
		}
		_, _ = sum.Write(raw)
		x.Offset = v.Next
		if v.Done {
			break
		}
	}
	if x.Offset != file.Size || hex.EncodeToString(sum.Sum(nil)) != file.SHA256 {
		t.Fatal("download differs from original")
	}
}

func peerFileSubmission(t *testing.T, rt *peerImageRuntime) conversation.Submission {
	t.Helper()
	select {
	case sub := <-rt.submissions:
		return sub
	case <-time.After(8 * time.Second):
		t.Fatal("file did not reach the runtime")
		return conversation.Submission{}
	}
}

func TestPeerFileResumesAfterLostAcknowledgement(t *testing.T) {
	a, b, rt := peerImageFixture(t)
	rt.mu.Lock()
	rt.vision = false
	rt.mu.Unlock()
	dest := b.Chat.Target()
	p, err := a.Peers.Get(dest.Node)
	if err != nil {
		t.Fatal(err)
	}
	conv := callChatForImage(t, a, dest, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	file := stagePeerFile(t, a, dest, 2*a.Peers.NextFileRange(p)-1)
	callChatForImage(t, a, dest, conversation.Request{Action: "image_draft", ImageIDs: []string{file.ID}})
	// The first range arrived. Drop only the reply. Repeating offset 0
	// must send the remaining bytes and preserve the same operation.
	var lost atomic.Bool
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/chat/files" && r.ContentLength > 4096 && lost.CompareAndSwap(false, true) {
			b.remote(httptest.NewRecorder(), r)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		b.remote(w, r)
	}))
	proxy.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, Certificates: []tls.Certificate{b.Peers.TLS}}
	proxy.StartTLS()
	defer proxy.Close()
	p.Endpoint = proxy.URL
	syncReq := conversation.Request{Action: "file_sync", Target: dest, Conversation: conv, Transfer: &wire.ImageTransfer{ID: file.ID}}
	if _, err = a.syncPeerFile(t.Context(), p, syncReq); err == nil || conversation.PublicError(err).Code != "file_transfer_failed" || !lost.Load() {
		t.Fatalf("expected dropped reply: %v", err)
	}
	req := conversation.Request{Action: "enqueue", Target: dest, Conversation: conv, Operation: model.ID(), ImageIDs: []string{file.ID}}
	if _, err = (chatRouter{a}).Call(t.Context(), req); err == nil || conversation.PublicError(err).Code != "file_transfer_failed" || rt.sends.Load() != 0 {
		t.Fatalf("incomplete file passed preflight: %v", err)
	}
	if draft := callChatForImage(t, a, dest, conversation.Request{Action: "peer_hello"}).DraftImages; len(draft) != 1 || draft[0] != file {
		t.Fatal("draft was lost before enqueue")
	}
	for range 2 {
		v := callChatForImage(t, a, dest, syncReq).Media
		if v == nil || !v.Done || v.Next != file.Size || v.ID != file.ID || v.Image == nil || *v.Image != file {
			t.Fatal("resume did not finish in one remaining range")
		}
	}
	resp := callChatForImage(t, a, dest, req)
	if resp.QueueItem == nil || len(resp.QueueItem.Images) != 1 || resp.QueueItem.Images[0].ID == file.ID {
		t.Fatal("missing receiver-side file ID")
	}
	remote := resp.QueueItem.Images[0]
	sub := peerFileSubmission(t, rt)
	if sub.Text != "" || len(sub.Images) != 0 || len(sub.Files) != 1 || sub.Files[0] != (conversation.InputFile{ID: remote.ID, Name: file.Name, Size: file.Size}) {
		t.Fatal("text runtime received unexpected file data")
	}
	if _, _, _, src, err := b.Chat.OpenAttachment(t.Context(), dest.Role, conv, file.ID); err == nil || src != nil {
		t.Fatal("receiver accepted the sender's staging ID")
	}
	name, digest, size, src, err := b.Chat.OpenAttachment(t.Context(), dest.Role, conv, sub.Files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.New()
	n, err := io.Copy(sum, src)
	src.Close()
	if err != nil || n != int64(file.Size) || size != n || name != file.Name || digest != file.SHA256 || hex.EncodeToString(sum.Sum(nil)) != digest {
		t.Fatal("receiver's workspace source differs from the sent file")
	}
	page := callChatForImage(t, a, dest, conversation.Request{Action: "history", Conversation: conv}).Page
	if page == nil || len(page.Messages) != 1 || len(page.Messages[0].Blocks) != 1 {
		t.Fatal("file-only message missing from history")
	}
	block := page.Messages[0].Blocks[0]
	if block.Type != "file" || block.Image == nil || *block.Image != remote {
		t.Fatal("history did not restore the file")
	}
	verifyPeerFileRead(t, a, dest, conv, remote)
	other := callChatForImage(t, a, dest, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	read := conversation.Request{Target: dest, Action: "file_read", Conversation: other, Transfer: &wire.ImageTransfer{ID: remote.ID, Variant: "file"}}
	if _, err = (chatRouter{a}).Call(t.Context(), read); err == nil {
		t.Fatal("file leaked to another conversation")
	}
	changeIncoming(t, b, a, false, false)
	read.Conversation = conv
	if _, err = (chatRouter{a}).Call(t.Context(), read); err == nil {
		t.Fatal("file accessible after chat revocation")
	}
}

func TestPeerFileCancelEmptyAndMixedOrder(t *testing.T) {
	a, b, rt := peerImageFixture(t)
	dest := b.Chat.Target()
	conv := callChatForImage(t, a, dest, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	file := stagePeerFile(t, a, dest, 96<<10)
	empty := stagePeerFile(t, a, dest, 0)
	image, _ := stageChatImage(t, a, dest, 1)
	sync := func(action, id string, offset int) *wire.ImageResult {
		t.Helper()
		resp := callChatForImage(t, a, dest, conversation.Request{Action: action, Conversation: conv, Transfer: &wire.ImageTransfer{ID: id, Offset: offset}})
		if resp.Media == nil || resp.Media.ID != id {
			t.Fatal("missing transfer status")
		}
		return resp.Media
	}
	first := sync("file_sync", file.ID, 0)
	if first.Done || first.Next != 64<<10 {
		t.Fatal("incorrect first range")
	}
	if v := sync("file_cancel", file.ID, 0); !v.Done || v.Next != 0 {
		t.Fatal("cancellation was not acknowledged")
	}
	p, err := a.Peers.Get(dest.Node)
	if err != nil {
		t.Fatal(err)
	}
	probe := peerFileHeader{Role: dest.Role, Conversation: conv, ID: file.ID, Name: file.Name, Digest: file.SHA256, Size: file.Size, Probe: true}
	if v, err := a.sendPeerFileRange(t.Context(), p, probe, nil, 0); err != nil || v.Done || v.Next != 0 {
		t.Fatalf("cancellation retained the peer prefix: %v", err)
	}
	for v := sync("file_sync", file.ID, first.Next); !v.Done; v = sync("file_sync", file.ID, v.Next) {
		if v.Next <= 0 || v.Next >= file.Size {
			t.Fatal("invalid resume position")
		}
	}
	if v := sync("file_sync", empty.ID, 0); !v.Done || v.Next != 0 || v.Image == nil {
		t.Fatal("empty file failed to complete")
	}
	req := conversation.Request{Action: "enqueue", Target: dest, Conversation: conv, Operation: model.ID(), Text: "原件顺序", ImageIDs: []string{file.ID, image, empty.ID}}
	rt.mu.Lock()
	rt.vision = false
	rt.mu.Unlock()
	if _, err := (chatRouter{a}).Call(t.Context(), req); err == nil || conversation.PublicError(err).Code != "model_no_vision" {
		t.Fatalf("mixed attachments bypassed vision check: %v", err)
	}
	rt.mu.Lock()
	rt.vision = true
	rt.mu.Unlock()
	resp := callChatForImage(t, a, dest, req)
	sub := peerFileSubmission(t, rt)
	if sub.Text != req.Text || len(sub.Files) != 2 || len(sub.Images) != 1 || resp.QueueItem == nil || len(resp.QueueItem.Images) != 3 {
		t.Fatal("mixed submission lost content")
	}
	page := callChatForImage(t, a, dest, conversation.Request{Action: "history", Conversation: conv}).Page
	if page == nil || len(page.Messages) != 1 || len(page.Messages[0].Blocks) != 4 {
		t.Fatal("mixed history lost content")
	}
	for i, kind := range []string{"file", "image", "file"} {
		block := page.Messages[0].Blocks[i]
		if block.Type != kind || block.Image == nil || *block.Image != resp.QueueItem.Images[i] {
			t.Fatal("mixed order changed", i)
		}
	}
	verifyPeerFileRead(t, a, dest, conv, resp.QueueItem.Images[2])
}

func TestPeerFileBindingDigestAndRevocation(t *testing.T) {
	a, b, _ := peerImageFixture(t)
	dest := b.Chat.Target()
	p, err := a.Peers.Get(dest.Node)
	if err != nil {
		t.Fatal(err)
	}
	conv := callChatForImage(t, a, dest, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	file := stagePeerFile(t, a, dest, 77)
	req := conversation.Request{Action: "file_sync", Target: dest, Conversation: conv, Transfer: &wire.ImageTransfer{ID: file.ID}}
	for _, edit := range []func(*model.Peer, *conversation.Request){
		func(p *model.Peer, _ *conversation.Request) { p.PairID = model.ID() },
		func(_ *model.Peer, r *conversation.Request) { r.Target.Role = "different-role" },
		func(_ *model.Peer, r *conversation.Request) { r.ImageOwner = "other-caller" },
		func(_ *model.Peer, r *conversation.Request) { r.Conversation = model.ID() },
	} {
		peer, request := p, req
		edit(&peer, &request)
		if _, err := a.syncPeerFile(t.Context(), peer, request); err == nil {
			t.Fatal("file_sync ignored its owner or destination")
		}
	}
	if peerAction(req) {
		t.Fatal("peer could trigger upload from a local draft")
	}
	h := peerFileHeader{Role: dest.Role, Conversation: conv, ID: file.ID, Name: file.Name, Digest: file.SHA256, Size: file.Size}
	if _, err := a.sendPeerFileRange(t.Context(), p, h, strings.NewReader(strings.Repeat("x", file.Size)), file.Size); err == nil || conversation.PublicError(err).Code != "file_digest" {
		t.Fatalf("receiver accepted mismatching bytes: %v", err)
	}
	b.Chat.SetRoleLookup(func(string) conversation.RoleState { return conversation.RoleState{Exists: true, Archived: true} })
	if _, err := a.syncPeerFile(t.Context(), p, req); err == nil || conversation.PublicError(err).Code != "role_archived" {
		t.Fatalf("receiver permitted archived role: %v", err)
	}
	b.Chat.SetRoleLookup(nil)
	changeIncoming(t, b, a, false, false)
	if _, err := a.syncPeerFile(t.Context(), p, req); err == nil || conversation.PublicError(err).Code != "forbidden" {
		t.Fatalf("receiver permitted revoked chat: %v", err)
	}
}

func TestPeerFileHeaderLimits(t *testing.T) {
	h := peerFileHeader{Role: conversation.DefaultRole, Conversation: model.ID(), ID: "file_" + model.ID(), Name: "report.bin", Digest: model.Digest(nil), Size: wire.MaxFileSize}
	if !h.valid(wire.PeerFileChunk) || h.valid(0) || h.valid(-1) || h.valid(wire.PeerFileChunk+1) {
		t.Fatal("chunk limits")
	}
	h.Offset = h.Size - 1
	if h.valid(2) || !h.valid(1) {
		t.Fatal("tail limits")
	}
	h.Offset, h.Probe = 0, true
	if !h.valid(0) || h.valid(1) {
		t.Fatal("probe payload")
	}
	h.Cancel = true
	if h.valid(0) {
		t.Fatal("ambiguous control")
	}
	h.Probe, h.Cancel, h.Size = false, false, 0
	if !h.valid(0) || h.valid(1) {
		t.Fatal("empty file")
	}
	h.Name = "../x"
	if h.valid(0) {
		t.Fatal("unsafe name")
	}
}

func TestPeerFilePartialIsPrivateAndReleasedOnRevocation(t *testing.T) {
	a, b, rt := peerImageFixture(t)
	dest := b.Chat.Target()
	p, err := a.Peers.Get(dest.Node)
	if err != nil {
		t.Fatal(err)
	}
	conv := callChatForImage(t, a, dest, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	file := stagePeerFile(t, a, dest, 96<<10)
	req := conversation.Request{Action: "file_sync", Conversation: conv, Transfer: &wire.ImageTransfer{ID: file.ID}}
	first := callChatForImage(t, a, dest, req).Media
	if first == nil || first.Done || first.Next <= 0 || first.Image != nil {
		t.Fatal("expected a partial file")
	}
	h := peerFileHeader{Role: dest.Role, Conversation: conv, ID: file.ID, Name: file.Name, Digest: file.SHA256, Size: file.Size, Probe: true}
	prefix, err := a.sendPeerFileRange(t.Context(), p, h, nil, 0)
	if err != nil || prefix.Next != first.Next || prefix.Done || prefix.Image != nil {
		t.Fatal("missing private prefix", err)
	}
	read := conversation.Request{Action: "file_read", Target: dest, Conversation: conv, Transfer: &wire.ImageTransfer{ID: prefix.ID, Variant: "file"}}
	if _, err = (chatRouter{a}).Call(t.Context(), read); err == nil {
		t.Fatal("partial file leaked through chat read")
	}
	send := conversation.Request{Action: "enqueue", Target: dest, Conversation: conv, Operation: model.ID(), ImageIDs: []string{prefix.ID}}
	if _, err = a.callPeerChat(t.Context(), p, send); err == nil || rt.sends.Load() != 0 {
		t.Fatal("direct peer enqueue exposed incomplete bytes to the runtime")
	}
	changeIncoming(t, b, a, false, false)
	changeIncoming(t, b, a, true, false)
	v, err := a.sendPeerFileRange(t.Context(), p, h, nil, 0)
	if err != nil || v.Next != 0 || v.Done {
		t.Fatalf("unclaimed prefix survived chat revocation: %v", err)
	}
}

func TestPeerFileUnknownEnqueueKeepsNewDraftAndReconcilesOnce(t *testing.T) {
	a, b, rt := peerImageFixture(t)
	dest := b.Chat.Target()
	p, err := a.Peers.Get(dest.Node)
	if err != nil {
		t.Fatal(err)
	}
	conv := callChatForImage(t, a, dest, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	file := stagePeerFile(t, a, dest, 96)
	callChatForImage(t, a, dest, conversation.Request{Action: "image_draft", ImageIDs: []string{file.ID}})
	callChatForImage(t, a, dest, conversation.Request{Action: "file_sync", Conversation: conv, Transfer: &wire.ImageTransfer{ID: file.ID}})
	// The enqueue did reach the other node. The sender must retain its
	// draft until the exact operation can be reconciled, without re-sending.
	var attempts atomic.Int32
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/chat" {
			data, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(data))
			var req conversation.Request
			if json.Unmarshal(data, &req) == nil && req.Action == "enqueue" {
				attempts.Add(1)
				b.remote(httptest.NewRecorder(), r)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		b.remote(w, r)
	}))
	proxy.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, Certificates: []tls.Certificate{b.Peers.TLS}}
	proxy.StartTLS()
	defer proxy.Close()
	p.Endpoint = proxy.URL
	req := conversation.Request{Action: "enqueue", Target: dest, Conversation: conv, Operation: model.ID(), ImageIDs: []string{file.ID}}
	if _, err = a.sendPeerImages(t.Context(), p, req); err == nil || conversation.PublicError(err).Code != "unavailable" || attempts.Load() != 1 {
		t.Fatalf("lost enqueue receipt must remain unknown: %v", err)
	}
	sub := peerFileSubmission(t, rt)
	if len(sub.Files) != 1 {
		t.Fatal("receiver did not accept the file")
	}
	owner := outgoingImageOwner(p, dest.Role, "")
	if draft, _ := a.Chat.ImageDraft(owner); len(draft) != 1 || draft[0].ID != file.ID {
		t.Fatal("unconfirmed send cleared the draft")
	}
	newFile := stagePeerFile(t, a, dest, 17)
	callChatForImage(t, a, dest, conversation.Request{Action: "image_draft", ImageIDs: []string{file.ID, newFile.ID}})
	await(t, "acceptance of the original operation", func() bool {
		reply := callChatForImage(t, a, dest, conversation.Request{Action: "queue_item", Conversation: conv, Operation: req.Operation})
		return reply.QueueItem != nil && reply.QueueItem.Turn != nil && reply.QueueItem.Turn.Delivery == "accepted"
	})
	if draft, _ := a.Chat.ImageDraft(owner); len(draft) != 1 || draft[0].ID != newFile.ID || rt.sends.Load() != 1 {
		t.Fatal("reconciliation duplicated the message or cleared replacement files")
	}
}

func TestPeerFileLargerThanImageLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("large loopback transfer")
	}
	a, b, rt := peerImageFixture(t)
	dest := b.Chat.Target()
	conv := callChatForImage(t, a, dest, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	file := stagePeerFile(t, a, dest, 83<<20+173)
	for offset := 0; offset < file.Size; {
		req := conversation.Request{Action: "file_sync", Conversation: conv, Transfer: &wire.ImageTransfer{ID: file.ID, Offset: offset}}
		v := callChatForImage(t, a, dest, req).Media
		if v == nil || v.Next <= offset || v.Next > offset+wire.PeerFileChunk || v.Done != (v.Next == file.Size) {
			t.Fatal("range failed at", offset)
		}
		offset = v.Next
	}
	resp := callChatForImage(t, a, dest, conversation.Request{Action: "enqueue", Operation: model.ID(), Conversation: conv, ImageIDs: []string{file.ID}})
	_ = peerFileSubmission(t, rt)
	if resp.QueueItem == nil || len(resp.QueueItem.Images) != 1 || resp.QueueItem.Images[0].SHA256 != file.SHA256 {
		t.Fatal("peer hash mismatch")
	}
	verifyPeerFileRead(t, a, dest, conv, resp.QueueItem.Images[0])
}
