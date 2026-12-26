package chatmedia

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

func TestFileUploadResumeAndHistory(t *testing.T) {
	s := Open(t.TempDir())
	data := bytes.Repeat([]byte{0, 1, 255}, wire.FileChunk)
	encode := base64.StdEncoding.EncodeToString
	start := wire.ImageTransfer{Name: "问题视频.mp4", Size: len(data), SHA256: model.Digest(data), Data: encode(data[:300])}
	upload := func(tr wire.ImageTransfer) (wire.ImageResult, error) {
		return s.UploadFile(t.Context(), "alice", "bot", tr)
	}
	res, err := upload(start)
	if err != nil || !wire.ValidFileID(res.ID) || res.Next != 300 || res.Done || res.Image != nil {
		t.Fatal(res, err)
	}
	id := res.ID
	status := wire.ImageTransfer{ID: id}
	if _, err := s.Resolve("alice", []string{id}); err == nil {
		t.Fatal("incomplete upload accessible")
	}
	for _, attempt := range []struct{ owner, role string }{{"bob", "bot"}, {"alice", "different"}} {
		if _, err := s.UploadFile(t.Context(), attempt.owner, attempt.role, status); err == nil {
			t.Fatal("progress leaked", attempt)
		}
	}
	if _, err = s.Upload(t.Context(), "alice", wire.ImageTransfer{ID: id, Offset: 300, Data: encode(data[:1])}); err == nil {
		t.Fatal("image upload could append file data")
	}
	for _, bad := range []wire.ImageTransfer{
		{ID: id, Offset: 301, Data: encode(data[:1])},
		{ID: id, Offset: 300, Data: encode(data[:1]), Final: true},
		{ID: id, Offset: 300, Data: "<=>!"},
		{ID: id, Offset: 300, Data: encode(data[:wire.FileChunk+1])},
	} {
		if _, err := upload(bad); err == nil {
			t.Fatal("bad continuation accepted")
		}
	}
	if again, err := upload(status); err != nil || again.Next != 300 || again.Done {
		t.Fatal("failed write changed progress", again, err)
	}
	for !res.Done {
		end := min(len(data), res.Next+wire.FileChunk)
		res, err = upload(wire.ImageTransfer{ID: id, Offset: res.Next, Data: encode(data[res.Next:end]), Final: end == len(data)})
		if err != nil || res.Next != end {
			t.Fatal("resume", res, err)
		}
	}
	assertFileComplete(t, res, id, start)
	res.Image.Name = "bad"
	again, err := upload(status)
	if err != nil {
		t.Fatal(err)
	}
	assertFileComplete(t, again, id, start)
	files, err := s.Resolve("alice", []string{id})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Decode(t.Context(), files[0], func(image.Image) error { t.Fatal("decoded file"); return nil }); err == nil {
		t.Fatal("file accepted as image")
	}
	checkFileRead(t, s, "alice", "", id, data)
	if err = s.Pin("conv", "turn", files); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Read(t.Context(), "alice", "different", wire.ImageTransfer{ID: id, Variant: "file"}, nil); err == nil {
		t.Fatal("history lookup fell back to editor access")
	}
	s = Open(s.root)
	if _, err = s.Resolve("alice", []string{id}); err == nil {
		t.Fatal("staging survived restart")
	}
	if refs := s.History("conv", "turn"); len(refs) != 1 || refs[0] != *again.Image {
		t.Fatal("history", refs)
	}
	checkFileRead(t, s, "", "conv", id, data)
}

func assertFileComplete(t *testing.T, res wire.ImageResult, id string, start wire.ImageTransfer) {
	t.Helper()
	if !res.Done || res.ID != id || res.Next != start.Size || res.Image == nil ||
		*res.Image != (wire.Image{ID: id, Name: start.Name, Size: start.Size, SHA256: start.SHA256, Kind: "file", Format: "file"}) {
		t.Fatal("wrong completed file", res, res.Image)
	}
}

func checkFileRead(t *testing.T, s *Store, owner, conv, id string, want []byte) {
	t.Helper()
	for _, variant := range []string{"thumbnail", "original", "pixel", "preview"} {
		if _, err := s.Read(t.Context(), owner, conv, wire.ImageTransfer{ID: id, Variant: variant}, nil); err == nil {
			t.Fatal("file exposed to image request", variant)
		}
	}
	get := wire.ImageTransfer{ID: id, Variant: "file"}
	for {
		res, err := s.Read(t.Context(), owner, conv, get, nil)
		part, decodeErr := base64.StdEncoding.DecodeString(res.Data)
		if err != nil || decodeErr != nil || res.Image == nil || res.Image.SHA256 != model.Digest(want) ||
			len(part) > wire.FileChunk || res.Next != get.Offset+len(part) || res.Next > len(want) ||
			!bytes.Equal(want[get.Offset:res.Next], part) || res.Done != (res.Next == len(want)) || (!res.Done && len(part) == 0) {
			t.Fatal("invalid read", get, res.Next, err, decodeErr)
		}
		if res.Done {
			break
		}
		get.Offset = res.Next
	}
	get.Offset = len(want) + 1
	if _, err := s.Read(t.Context(), owner, conv, get, nil); err == nil {
		t.Fatal("beyond end")
	}
}

func TestFileEmptyAndNames(t *testing.T) {
	s := Open(t.TempDir())
	for _, name := range []string{"", "..", "../file", "a\\b", "test\nx", "x:stream", "x\u202eexe", "x.", "x>y", strings.Repeat("x", 201)} {
		if _, err := s.UploadFile(t.Context(), "", "", wire.ImageTransfer{Name: name, Final: true}); err == nil {
			t.Fatal("unexpected name", name)
		}
	}
	start := wire.ImageTransfer{Name: "zero.txt", SHA256: model.Digest(nil), Final: true}
	r, err := s.UploadFile(t.Context(), "", "", start)
	if err != nil {
		t.Fatal(err)
	}
	assertFileComplete(t, r, r.ID, start)
	checkFileRead(t, s, "", "", r.ID, nil)
	sourceID := "file_" + model.ID()
	r, err = s.ReceivePeerFile(t.Context(), "peer", "bot", sourceID, start.Name, start.SHA256, 0, 0, bytes.NewReader(nil))
	if err != nil || r.ID == sourceID {
		t.Fatal(r, err)
	}
	assertFileComplete(t, r, r.ID, start)
	checkFileRead(t, s, "peer", "", r.ID, nil)
}

func TestFileDigestAndArchiveFailure(t *testing.T) {
	s := Open(t.TempDir())
	start := wire.ImageTransfer{Name: "sample.txt", Size: 1, SHA256: model.Digest([]byte("x")), Data: "eQ==", Final: true}
	if _, err := s.UploadFile(t.Context(), "", "", start); err == nil || wire.PublicError(err).Code != "file_digest" || len(s.drafts) != 0 {
		t.Fatal("bad digest accepted", err)
	}
	start.SHA256 = ""
	r, err := s.UploadFile(t.Context(), "", "", start)
	if err != nil {
		t.Fatal(err)
	}
	files, err := s.Resolve("", []string{r.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files[0].Path, []byte("z"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Pin("conv", "turn", files); err == nil || len(s.History("conv", "turn")) != 0 {
		t.Fatal("changed draft published")
	}
	if _, err := os.Stat(s.object(files[0].Hash)); !os.IsNotExist(err) {
		t.Fatal("corrupted object published", err)
	}
}

func TestFileReservationsAndMixedAttachments(t *testing.T) {
	s := Open(t.TempDir())
	start := wire.ImageTransfer{Name: "a", Size: wire.MaxFileSize, Data: "YQ=="}
	var ids []string
	for _, owner := range []string{"a", "b"} {
		for range 4 {
			r, err := s.UploadFile(t.Context(), owner, "role", start)
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, r.ID)
		}
		if _, err := s.UploadFile(t.Context(), owner, "role", start); err == nil || wire.PublicError(err).Code != "file_quota" {
			t.Fatal("owner quota", err)
		}
	}
	if _, err := s.UploadFile(t.Context(), "c", "role", start); err == nil || wire.PublicError(err).Code != "file_quota" {
		t.Fatal("node quota", err)
	}
	img, err := s.StagePNGForRole(t.Context(), "c", "role", peerTestPNG(t))
	if err != nil {
		t.Fatal("files exhausted image quota", err)
	}
	if _, err = s.Read(t.Context(), "c", "", wire.ImageTransfer{ID: img.ID, Variant: "file"}, nil); err == nil {
		t.Fatal("image read via file route")
	}
	s.UpdateOwnerReferences("a", nil, ids)
	if len(s.drafts) != 5 {
		t.Fatal("cross-owner discard", len(s.drafts))
	}
	result, err := s.UploadFile(t.Context(), "c", "role", wire.ImageTransfer{Name: "a", Data: "YQ==", Size: 1, Final: true})
	if err != nil {
		t.Fatal(err)
	}
	s.UpdateOwnerReferences("c", map[string]bool{result.ID: true}, []string{result.ID})
	list := []string{result.ID, img.ID}
	files, err := s.Resolve("c", list)
	if err != nil || len(files) != 2 || files[0].Image.ID != result.ID || files[1].Image.ID != img.ID {
		t.Fatal(files, err)
	}
	s.drafts[result.ID].file.Image.Size = wire.MaxFileSize
	if _, err := s.Resolve("c", []string{result.ID, result.ID, result.ID}); err == nil || wire.PublicError(err).Code != "file_too_large" {
		t.Fatal("batch quota", err)
	}
	s.PurgeRoleDrafts("role", nil)
	if len(s.drafts) != 0 {
		t.Fatal("permanent role purge")
	}
	items, err := os.ReadDir(filepath.Join(s.root, "pending"))
	if err != nil || len(items) != 0 {
		t.Fatal("leaked staging space", len(items), err)
	}
}

func TestFileCountQuotaAndOwnerIsolation(t *testing.T) {
	s := Open(t.TempDir())
	empty := wire.ImageTransfer{Name: "empty.bin", Final: true}
	var draft string
	for _, owner := range []string{"", "bot", "pair.chat", "cli"} {
		for range maxOwnerFiles {
			r, err := s.UploadFile(t.Context(), owner, "role", empty)
			if err != nil {
				t.Fatal(err)
			}
			if owner == "" {
				draft = r.ID
			}
		}
		if _, err := s.UploadFile(t.Context(), owner, "role", empty); err == nil || wire.PublicError(err).Code != "file_quota" {
			t.Fatal("owner count", owner, err)
		}
	}
	if _, err := s.UploadFile(t.Context(), "other", "role", empty); err == nil || wire.PublicError(err).Code != "file_quota" {
		t.Fatal("node count", err)
	}
	s.UpdateOwnerReferences("bot", nil, []string{draft})
	files, err := s.Resolve("", []string{draft})
	if err != nil {
		t.Fatal("different owner removed desktop draft", err)
	}
	if err := s.Pin("conv", "first", files); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UploadFile(t.Context(), "", "role", empty); err != nil {
		t.Fatal("pin did not free staging quota", err)
	}
	if _, err := s.ReceivePeerFile(t.Context(), "", "role", "file_"+model.ID(), "empty.bin", model.Digest(nil), 0, 0, bytes.NewReader(nil)); err == nil {
		t.Fatal("empty owner on incoming transfer")
	}
}

func TestFilePeerRetryInterruptedBodyAndRevocation(t *testing.T) {
	s := Open(t.TempDir())
	data := []byte("0123456789")
	const owner = "pair.conversation"
	source := "file_" + model.ID()
	receive := func(offset int, src io.Reader) (wire.ImageResult, error) {
		return s.ReceivePeerFile(t.Context(), owner, "role", source, "archive.zip", model.Digest(data), len(data), offset, src)
	}
	probe, err := receive(0, nil)
	if err != nil || !wire.ValidFileID(probe.ID) || probe.Done || probe.Next != 0 || len(s.drafts) != 0 {
		t.Fatal("probe created draft", probe, err)
	}
	res, err := receive(0, bytes.NewReader(data[:2]))
	if err != nil || res.ID != probe.ID || res.Next != 2 || res.Done {
		t.Fatal("first chunk", res, err)
	}
	for _, src := range []io.Reader{
		bytes.NewReader(data),
		io.MultiReader(bytes.NewReader(data[2:3]), brokenFileBody{}),
	} {
		if _, err = receive(2, src); err == nil {
			t.Fatal("accepted bad chunk")
		}
		if recovery, err := receive(0, nil); err != nil || recovery.Next != 2 {
			t.Fatal("lost offset", recovery, err)
		}
	}
	if _, err = receive(2, bytes.NewReader([]byte("xxxxxxxx"))); err == nil || len(s.drafts) != 0 {
		t.Fatal("bad digest")
	}
	for _, discard := range []func(){
		func() { s.PurgeRoleDrafts("role", nil) },
		func() { s.DiscardIncoming("pair.") },
		func() { s.UpdateOwnerReferences(owner, nil, []string{probe.ID}) },
	} {
		pr, pw := io.Pipe()
		done := make(chan error, 1)
		go func() { _, err := receive(0, pr); pr.Close(); done <- err }()
		if _, err = pw.Write(data[:1]); err != nil {
			t.Fatal(err)
		}
		if _, err = receive(0, nil); err == nil || wire.PublicError(err).Code != "busy" {
			t.Fatal("not busy", err)
		}
		discard()
		if _, err = pw.Write(data[1:]); err != nil {
			t.Fatal(err)
		}
		pw.Close()
		if err = <-done; err == nil || len(s.drafts) != 0 {
			t.Fatal("revoked upload accepted", err)
		}
	}
	if _, err = receive(0, bytes.NewReader(data[:1])); err != nil {
		t.Fatal(err)
	}
	s.drafts[probe.ID].expires = time.Now().Add(-time.Hour)
	if fresh, err := receive(0, nil); err != nil || fresh.Next != 0 || len(s.drafts) != 0 {
		t.Fatal("stale reservation", fresh, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.ReceivePeerFile(ctx, owner, "role", source, "archive.zip", model.Digest(data), len(data), 0, bytes.NewReader(data)); err != context.Canceled {
		t.Fatal("canceled upload", err)
	}
}

type brokenFileBody struct{}

func (brokenFileBody) Read(p []byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// Exercise a complete transfer above the 80 MiB image ceiling without a
// large test fixture, then verify the exact bytes after pin and restart.
func TestFileLargePeerRoundTrip(t *testing.T) {
	s := Open(t.TempDir())
	const size = 83<<20 + 147
	chunk := bytes.Repeat([]byte("mp4!"), wire.PeerFileChunk/4)
	hash := sha256.New()
	for i := 0; i < size; i += len(chunk) {
		hash.Write(chunk[:min(len(chunk), size-i)])
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	sourceID := "file_" + model.ID()
	receive := func(offset int, src io.Reader) (wire.ImageResult, error) {
		return s.ReceivePeerFile(t.Context(), "peer", "bot", sourceID, "录屏.mp4", digest, size, offset, src)
	}
	for i := 0; i < size; i += len(chunk) {
		r, err := receive(i, bytes.NewReader(chunk[:min(len(chunk), size-i)]))
		if err != nil || r.Next != min(i+len(chunk), size) || r.Done != (r.Next == size) {
			t.Fatal("large file chunk", i, r, err)
		}
	}
	res, err := receive(0, nil)
	if err != nil || !res.Done || res.Image == nil || res.Image.SHA256 != digest {
		t.Fatal("lost final receipt", res, err)
	}
	files, err := s.Resolve("peer", []string{res.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Pin("chat", "turn", files); err != nil {
		t.Fatal(err)
	}
	s = Open(s.root)
	hash.Reset()
	get := wire.ImageTransfer{ID: res.ID, Variant: "file"}
	for {
		r, err := s.ReadPeerRange(t.Context(), "", "chat", get, nil)
		data, decodeErr := base64.StdEncoding.DecodeString(r.Data)
		if err != nil || decodeErr != nil || len(data) == 0 || len(data) > wire.PeerImageRange || r.Next != get.Offset+len(data) {
			t.Fatal("large file read", get.Offset, r.Next, err, decodeErr)
		}
		hash.Write(data)
		get.Offset = r.Next
		if r.Done {
			break
		}
	}
	if get.Offset != size || hex.EncodeToString(hash.Sum(nil)) != digest {
		t.Fatal("archive changed")
	}
}
