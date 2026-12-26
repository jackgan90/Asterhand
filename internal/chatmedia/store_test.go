package chatmedia

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
)

func TestSnapshotRestartAndTGA(t *testing.T) {
	root := t.TempDir()
	s := Open(root)
	b := make([]byte, 18)
	b[2], b[12], b[14], b[16], b[17] = 10, 2, 2, 32, 8
	b = append(b, 129, 1, 2, 3, 4, 129, 5, 6, 7, 8)
	req := wire.ImageTransfer{Name: "sample.tga", Data: base64.StdEncoding.EncodeToString(b[:18])}
	first, err := s.Upload(t.Context(), "alice", req)
	if err != nil || first.Done {
		t.Fatal(err)
	}
	req = wire.ImageTransfer{ID: first.ID, Offset: 18, Final: true, Data: base64.StdEncoding.EncodeToString(b[18:])}
	if _, err = s.Upload(t.Context(), "other", req); err == nil {
		t.Fatal("upload owner")
	}
	result, err := s.Upload(t.Context(), "alice", req)
	if err != nil || result.Image.Format != "tga" {
		t.Fatal(err)
	}
	files, err := s.Resolve("alice", []string{result.ID})
	if err != nil || s.Pin("conv", "turn", files) != nil {
		t.Fatal(err)
	}
	s = Open(root)
	if s.History("conv", "turn")[0].ID != result.ID {
		t.Fatal("lost reference")
	}
	get := wire.ImageTransfer{ID: result.ID, Variant: "preview"}
	if _, err = s.Read(t.Context(), "alice", "different", get, nil); err == nil {
		t.Fatal("wrong binding")
	}
	r, err := s.Read(t.Context(), "alice", "conv", get, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := base64.StdEncoding.DecodeString(r.Data)
	im, err := png.Decode(bytes.NewReader(data))
	if err != nil || color.NRGBAModel.Convert(im.At(1, 0)) != (color.NRGBA{7, 6, 5, 8}) {
		t.Fatal("RLE, origin or alpha lost", err)
	}
	get.Variant = "original"
	r, err = s.Read(t.Context(), "", "conv", get, nil)
	if err != nil || r.Data != base64.StdEncoding.EncodeToString(b) {
		t.Fatal("original changed")
	}
	if _, err = s.Upload(t.Context(), "alice", wire.ImageTransfer{
		Name: "partial.tga", Final: true, Data: base64.StdEncoding.EncodeToString(b[:len(b)-1]),
	}); err == nil {
		t.Fatal("partial RLE")
	}
	b[12], b[13] = 255, 255
	if _, err = s.Upload(t.Context(), "alice", wire.ImageTransfer{
		Name: "oversized.tga", Final: true, Data: base64.StdEncoding.EncodeToString(b),
	}); !isLimitErr(err) {
		t.Fatalf("oversized dimensions expected image_too_large, got %v", err)
	}
}

func TestAssistantImageAvailableWithoutRuntimeAfterRead(t *testing.T) {
	root := t.TempDir()
	st := Open(root)
	data, _ := PNG(image.NewNRGBA(image.Rect(0, 0, 3, 2)))
	q := wire.ImageTransfer{ID: "remote_123456789012345", Variant: "thumbnail"}
	if _, err := st.Read(t.Context(), "", "one", q, func(context.Context, string) ([]byte, error) { return data, nil }); err != nil {
		t.Fatal(err)
	}
	st = Open(root)
	q.Variant = "original"
	r, err := st.Read(t.Context(), "", "one", q, nil)
	if err != nil || r.Data != base64.StdEncoding.EncodeToString(data) {
		t.Fatal("lost original", err)
	}
	if _, err = st.Read(t.Context(), "", "two", q, nil); err == nil {
		t.Fatal("crossed conversations")
	}
}

func TestPinReleasesDuplicateStagingFiles(t *testing.T) {
	s := Open(t.TempDir())
	data, err := PNG(image.NewNRGBA(image.Rect(0, 0, 1, 1)))
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range []string{"first", "second"} {
		r, err := s.StagePNG(t.Context(), "", data)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{r.ID, r.ID}
		files, err := s.Resolve("", ids)
		if err != nil {
			t.Fatal(err)
		}
		stale := files[0]
		if err := s.Pin("chat", turn, files); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(s.pending(r.ID)); !os.IsNotExist(err) {
			t.Fatalf("leftover staging file: %v", err)
		}
		reused, err := s.Resolve("", ids)
		if err != nil || reused[0].Path != s.object(files[0].Hash) {
			t.Fatal("draft did not follow archive", err)
		}
		if err := s.Decode(t.Context(), stale, func(image.Image) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	files, err := os.ReadDir(filepath.Join(s.root, "objects"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}
