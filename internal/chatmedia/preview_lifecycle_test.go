package chatmedia

import (
	"bytes"
	"context"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

func TestPeerImageRetryWithRetiredFile(t *testing.T) {
	s := Open(t.TempDir())
	raw := peerTestPNG(t)
	source := model.ID()
	receive := func() wire.Image {
		image, err := s.ReceivePeerImage(t.Context(), "peer", source, "hold.png", model.Digest(raw), len(raw), bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return image
	}
	first := receive()
	old := s.drafts[first.ID].file.Path
	f, err := os.Open(old)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s.UpdateOwnerReferences("peer", nil, []string{first.ID})
	if runtime.GOOS == "windows" {
		if _, ok := s.removed[old]; !ok {
			t.Fatal("open file not tracked for retirement")
		}
	}
	again := receive()
	if again.ID != first.ID || s.drafts[again.ID].file.Path == old {
		t.Fatal("physical staging name was reused")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	s.clean()
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old file retained")
	}
	if _, err := os.Stat(s.drafts[again.ID].file.Path); err != nil {
		t.Fatal("replacement accidentally deleted", err)
	}
}

func TestPreviewConcurrentImportDoesNotBlockOtherReads(t *testing.T) {
	s := Open(t.TempDir())
	raw := peerTestPNG(t)
	local, err := s.StagePNG(t.Context(), "local", raw)
	if err != nil {
		t.Fatal(err)
	}
	block, started := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-block:
		default:
			close(block)
		}
	}()
	var imports atomic.Int32
	fetch := func(ctx context.Context, _ string) ([]byte, error) {
		if imports.Add(1) == 1 {
			close(started)
		}
		select {
		case <-block:
			return raw, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	req := wire.ImageTransfer{ID: "remote_" + model.ID(), Variant: "preview"}
	done := make(chan error, 2)
	read := func() { _, err := s.Read(t.Context(), "", "conv", req, fetch); done <- err }
	go read()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timeout starting import")
	}
	go read()
	quick := make(chan error, 1)
	go func() {
		_, err := s.Read(t.Context(), "local", "", wire.ImageTransfer{ID: local.ID, Variant: "thumbnail"}, nil)
		quick <- err
	}()
	select {
	case err := <-quick:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("unrelated thumbnail blocked by import")
	}
	close(block)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if imports.Load() != 1 {
		t.Fatal("imported the same image twice")
	}
}
