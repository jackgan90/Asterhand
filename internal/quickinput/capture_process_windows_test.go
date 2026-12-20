//go:build windows

package quickinput

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestCaptureLockSupersedesTemporaryHide(t *testing.T) {
	var sent []capturePacket
	s := &nativeSurface{pausedForCapture: "screen-lock", chatSend: func(m hostipc.Message) error { sent = append(sent, *m.Capture); return nil }}
	s.cancelCaptureOnLock()
	if !s.contentVisible || s.pausedForCapture != "" || len(sent) != 1 || sent[0].Op != "cancel" || sent[0].ID != "screen-lock" {
		t.Fatal("lock failed to convert temporary pause into permanent hide", sent)
	}
	s.cancelCaptureOnLock()
	if len(sent) != 1 {
		t.Fatal("duplicate cancellation")
	}
}

// Validate the shipping executable, restricted token startup, both ends of
// the framed pipe, and closing the editor while a native pin stays alive.
func TestCaptureIsolatedProcess(t *testing.T) {
	dir := os.Getenv("ASTERHAND_INPUT_HOST_TEST_DIRECTORY")
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" || dir == "" {
		t.Skip("requires matching input host and an interactive test desktop")
	}
	launch := func() (hostProcess, error) { return launchWindowsHostKind(dir, "--capture-host") }
	host, err := startRemoteSurface(t.TempDir(), "star", &Draft{}, launch, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	packets := make(chan capturePacket, 16)
	host.mu.Lock()
	host.captureOnly = true
	host.onCapture = func(_ *remoteSurface, p capturePacket) { packets <- p }
	host.mu.Unlock()
	receive := func(op, id string) {
		t.Helper()
		select {
		case p := <-packets:
			if p.Op != op || p.ID != id {
				t.Fatalf("expected %s %s, got %s %s %s", op, id, p.Op, p.ID, p.Code)
			}
		case <-host.done:
			t.Fatal(host.failure())
		case <-time.After(18 * time.Second):
			t.Fatal("timeout", op)
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 120, 80))); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"pin", "view"} {
		id := "synthetic-" + op
		_ = host.process.GrantForeground()
		if err := host.sendCapture(capturePacket{Op: op, ID: id, Total: data.Len(), Data: data.Bytes()}); err != nil {
			t.Fatal(err)
		}
		receive("ack", id)
		if op == "view" {
			receive("editing", id)
			if err := host.Update("frost"); err != nil {
				t.Fatal(err)
			}
			if err := host.sendCapture(capturePacket{ID: id, Op: "cancel"}); err != nil {
				t.Fatal(err)
			}
		}
		receive("end", id)
		if op == "pin" {
			frame, _ := activationInputState()
			if activationWindowPID(frame) != host.process.(*windowsHostProcess).pid {
				t.Fatal("direct pin did not activate the capture host")
			}
			requirePinFocus(t, frame, false)
			requirePinBorder(t, frame, pinFocusedBorderColor)
		}
	}
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
}
