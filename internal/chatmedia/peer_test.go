package chatmedia

import (
	"bytes"
	"context"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

func peerTestPNG(t *testing.T) []byte {
	t.Helper()
	data, err := PNG(image.NewNRGBA(image.Rect(0, 0, 5, 3)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestReceivePeerImageRetriesPreserveQueueAndArchive(t *testing.T) {
	root := t.TempDir()
	s := Open(root)
	data := peerTestPNG(t)
	sourceID, digest := model.ID(), model.Digest(data)
	const owner = "pair-1:chat-1"
	receive := func(owner string, body []byte) (wire.Image, error) {
		return s.ReceivePeerImage(t.Context(), owner, sourceID, "sample.png", digest, len(data), bytes.NewReader(body))
	}
	im, err := receive(owner, data)
	if err != nil || !wire.ValidID(im.ID) || im.ID == sourceID || im.Name != "sample.png" ||
		im.Size != len(data) || im.Width != 5 || im.Height != 3 || im.Format != "png" {
		t.Fatalf("recipient metadata: %+v, %v", im, err)
	}
	ids := []string{im.ID}
	if s.StagedPeerImage(owner, sourceID, im.Name, digest, len(data)) != im ||
		s.StagedPeerImage(owner, sourceID, im.Name, digest, len(data)+1).ID != "" ||
		s.StagedPeerImage(owner, model.ID(), im.Name, digest, len(data)).ID != "" {
		t.Fatal("only a matching original should skip the upload")
	}
	for _, other := range []string{"", "pair-1:chat-2", "pair-2:chat-1"} {
		if s.StagedPeerImage(other, sourceID, im.Name, digest, len(data)).ID != "" {
			t.Fatal("another editor matched the upload probe")
		}
		if _, err := s.Resolve(other, ids); err == nil {
			t.Fatal("another editor resolved a pending original")
		}
		s.UpdateOwnerReferences(other, nil, ids)
	}
	s.UpdateOwnerReferences(owner, map[string]bool{im.ID: true}, ids)
	again, err := receive(owner, data)
	if err != nil || again != im || len(s.drafts) != 1 {
		t.Fatalf("retry while queued: %+v, %v", again, err)
	}
	files, err := s.Resolve(owner, ids)
	if err != nil {
		t.Fatal(err)
	}
	staged := files[0].Path
	if s.Pin("chat-1", "turn", files) != nil {
		t.Fatal("queued image was lost", err)
	}
	s.UpdateOwnerReferences(owner, nil, ids)
	changed := bytes.Clone(data)
	changed[0] ^= 1
	if _, err := receive(owner, changed); err == nil {
		t.Fatal("corrupted retry was accepted")
	}
	if again, err = receive(owner, data); err != nil || again != im {
		t.Fatal("changed recipient identity after pin", err)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatal("retry recreated a pinned temporary file", err)
	}
	if raw, err := os.ReadFile(s.object(digest)); err != nil || !bytes.Equal(raw, data) {
		t.Fatal("retry replaced archived bytes", err)
	}
	other, err := receive("pair-1:chat-2", data)
	if err != nil || other.ID == im.ID {
		t.Fatal("another conversation reused the ID", err)
	}
	s.UpdateOwnerReferences("pair-1:chat-2", nil, []string{other.ID})
	if _, err := s.Resolve("pair-1:chat-2", []string{other.ID}); err == nil {
		t.Fatal("discard did not release the owner's abandoned upload")
	}
	s = Open(root)
	if history := s.History("chat-1", "turn"); len(history) != 1 || history[0] != im {
		t.Fatal("archive lost the original image", history)
	}
	if again, err := receive(owner, data); err != nil || again != im {
		t.Fatal("recipient identity changed after restart", err)
	}
}

func TestReceivePeerImageRejectsBadStreamsAndReleasesQuota(t *testing.T) {
	s := Open(t.TempDir())
	data := peerTestPNG(t)
	sourceID, digest := model.ID(), model.Digest(data)
	for _, tc := range []struct {
		name   string
		body   []byte
		size   int
		digest string
	}{
		{"short", data[:len(data)-1], len(data), digest},
		{"oversized", append(bytes.Clone(data), make([]byte, 5000)...), len(data), digest},
		{"wrong digest", data, len(data), model.Digest([]byte("different"))},
		{"bad codec", []byte("fake"), 4, model.Digest([]byte("fake"))},
		{"empty", nil, 0, model.Digest(nil)},
		{"file limit", data, MaxBytes + 1, digest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := bytes.NewReader(tc.body)
			if _, err := s.ReceivePeerImage(t.Context(), "peer", sourceID, "sample.png", tc.digest, tc.size, reader); err == nil {
				t.Fatal("invalid original accepted")
			}
			if len(tc.body)-reader.Len() > tc.size+1 {
				t.Fatal("read beyond the size check")
			}
			if len(s.drafts) != 0 {
				t.Fatal("failed stream retained a reservation")
			}
			if entries, err := os.ReadDir(filepath.Join(s.root, "pending")); err != nil || len(entries) != 0 {
				t.Fatalf("orphan pending file: %+v %v", entries, err)
			}
		})
	}
	for _, name := range []string{"", "../sample.png", `..\sample.png`, "sample\x00.png"} {
		if _, err := s.ReceivePeerImage(t.Context(), "peer", sourceID, name, digest, len(data), bytes.NewReader(data)); err == nil {
			t.Fatal("invalid image name", name)
		}
	}
	if _, err := s.ReceivePeerImage(t.Context(), "", sourceID, "sample.png", digest, len(data), bytes.NewReader(data)); err == nil {
		t.Fatal("missing peer owner accepted")
	}
	if _, err := s.ReceivePeerImage(t.Context(), "peer", sourceID, "sample.png", digest, len(data), bytes.NewReader(data)); err != nil {
		t.Fatal("a failed receive prevented retry", err)
	}
}

func TestReceivePeerImageInFlightReservation(t *testing.T) {
	s := Open(t.TempDir())
	data := peerTestPNG(t)
	sourceID, digest := model.ID(), model.Digest(data)
	receive := func(ctx context.Context, sourceID string, r io.Reader) error {
		_, err := s.ReceivePeerImage(ctx, "peer", sourceID, "sample.png", digest, len(data), r)
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan error, 1)
	go func() { done <- receive(ctx, sourceID, pr); pr.Close() }()
	if _, err := pw.Write(data[:1]); err != nil {
		t.Fatal(err)
	}
	if err := receive(t.Context(), sourceID, bytes.NewReader(data)); err == nil || wire.PublicError(err).Code != "busy" {
		t.Fatal("expected a busy response", err)
	}
	s.mu.Lock()
	count, size := s.pendingUsageLocked()
	s.mu.Unlock()
	if count != 1 || size != len(data) {
		t.Fatal("expected a reservation for the entire original", count, size)
	}
	cancel()
	pw.Close()
	if err := <-done; !errors.Is(err, context.Canceled) || len(s.drafts) != 0 {
		t.Fatal("cancelled transfer was retained", err)
	}
	// Existing unpinned editor uploads and peer transfers share both limits.
	s.drafts["editor"] = &upload{offset: maxPendingBytes, inspecting: true}
	if err := receive(t.Context(), sourceID, bytes.NewReader(data)); err == nil {
		t.Fatal("pending byte limit ignored")
	}
	delete(s.drafts, "editor")
	for range maxPendingImages {
		s.drafts[model.ID()] = &upload{inspecting: true}
	}
	if err := receive(t.Context(), sourceID, bytes.NewReader(data)); err == nil {
		t.Fatal("pending image count limit ignored")
	}
}
