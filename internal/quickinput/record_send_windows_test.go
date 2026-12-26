//go:build windows

package quickinput

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
)

func TestRecordSendPinsPreviewAndPreservesSave(t *testing.T) {
	for _, format := range []string{"mp4", "gif"} {
		t.Run(format, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, recordingCache, "take-3897")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			const data = "synthetic\x00bytes"
			path := filepath.Join(dir, "recording."+format)
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			preview, size, err := openRecordingSource(home, "take-3897", format)
			if err != nil {
				t.Fatal(err)
			}
			defer preview.Close()
			if size != int64(len(data)) || preview.Name() != path {
				t.Fatal(size, preview.Name())
			}
			if os.WriteFile(path, []byte("other"), 0600) == nil || os.Remove(path) == nil {
				t.Fatal("preview could be replaced")
			}
			result := recordingResult{url: "preview", path: path, size: size, format: format}
			offer, code := result.offer(home, "capture-recording")
			if code != "" || offer.Op != "record_offer" || offer.Take != "take-3897" || offer.Total != len(data) || offer.Format != format {
				t.Fatal(offer, code)
			}
			source, n, err := openRecordingSource(home, offer.Take, offer.Format)
			if err != nil {
				t.Fatal(err)
			}
			sent, err := io.ReadAll(source)
			source.Close()
			if err != nil || n != size || string(sent) != data {
				t.Fatal("wrong source", n, err)
			}
			target := filepath.Join(home, "另存."+format)
			if err := result.publish(t.Context(), target); err != nil {
				t.Fatal(err)
			}
			preview.Close()
			removeRecording(path)
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("preview not released", err)
			}
			if saved, err := os.ReadFile(target); err != nil || string(saved) != data {
				t.Fatal("saved copy changed", err)
			}
		})
	}
}

func TestRecordSendRejectsLinkedSource(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, recordingCache, "take-41")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "unrelated.mp4")
	if err := os.WriteFile(target, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, filepath.Join(dir, "recording.mp4")); err != nil {
		t.Fatal(err)
	}
	if f, _, err := openRecordingSource(home, "take-41", "mp4"); err == nil {
		f.Close()
		t.Fatal("opened hardlink")
	}
	t.Run("directory", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, "recording.gif"), []byte("gif"), 0600); err != nil {
			t.Fatal(err)
		}
		// A junction needs no developer-mode symlink privilege.
		cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", "take-42", "take-41")
		cmd.Dir = filepath.Join(home, recordingCache)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create junction: %v %s", err, output)
		}
		if f, _, err := openRecordingSource(home, "take-42", "gif"); err == nil {
			f.Close()
			t.Fatal("followed directory junction")
		}
	})
}

func TestRecordSendOfferBoundToNativeResult(t *testing.T) {
	home := t.TempDir()
	result := recordingResult{path: filepath.Join(home, recordingCache, "take-8", "recording.mp4"), format: "mp4", size: wire.MaxFileSize, url: "original"}
	first, code := result.offer(home, "capture-recording")
	retry, retryCode := result.offer(home, "capture-recording")
	if code != "" || retryCode != "" || first.Token == retry.Token || !first.Valid(true) || first.Valid(false) {
		t.Fatal("invalid request or reused token")
	}
	if _, code := result.offer(t.TempDir(), "capture-recording"); code == "" {
		t.Fatal("accepted a different home")
	}
	result.size++
	if _, code := result.offer(home, "capture-recording"); code != "quickinput.record.error.send_limit" {
		t.Fatal("wrong error", code)
	}
}

func TestRecordSendHostIgnoresLateResultsAndPageCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const id = "capture-recording"
	r := &recordingSession{ctx: ctx, cancel: cancel, phase: "sending", copied: true, result: recordingResult{url: "preview"}}
	events := make(chan captureEvent, 4)
	c := &captureSurface{id: id, mode: "chat", record: r, events: events, hidden: true}
	s := &nativeSurface{capture: c, epoch: "current", documentReady: true, pageInitialized: true, commands: make(chan func(), 4)}
	h := &captureHost{peer: &hostPeer{ctx: t.Context(), out: make(chan hostDelivery, 4)}}
	j := h.newJob(id, "start", "")
	defer j.cancel()
	j.screen = s
	p := capturePacket{Op: "record_offer", ID: id, Token: "new-attempt-token", Take: "take-0", Format: "gif", Total: 9}
	e := captureEvent{id: id, action: p.Op, offer: &p}
	h.event(e)
	h.event(e)
	expectCaptureReply(t, h, p.Op, id)
	c.message(s, `{"version":1,"generation":"current","kind":"cancel"}`)
	for _, action := range []string{"send", "save", "copy", "reset", "show_confirm"} {
		c.recordCommand(s, capturePageMessage{Action: action})
	}
	h.command(capturePacket{Op: "record_result", ID: id, Token: "old-attempt-token"})
	h.command(capturePacket{Op: "record_result", ID: "another-capture", Token: p.Token})
	if j.recordToken != p.Token || len(h.peer.out) != 0 || len(s.commands) != 0 ||
		len(events) != 0 || c.closed || !r.canRead(s, "GET", "preview") || r.confirming {
		t.Fatal("pending recording lost")
	}
	done := capturePacket{Op: "record_result", ID: id, Token: p.Token}
	h.command(done)
	h.command(done)
	if j.recordToken != "" || len(s.commands) != 1 {
		t.Fatal("result not consumed once")
	}
	(<-s.commands)()
	if !c.closed || !r.copied || ctx.Err() == nil || len(events) != 1 || (<-events).action != "cancel" {
		t.Fatal("completed recording did not release its preview or touched clipboard state")
	}
}
