//go:build windows

package quickinput

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestRecordingPickerLockKeepsReceiptWithoutRestoringWindow(t *testing.T) {
	var sent []capturePacket
	s := &nativeSurface{
		capturePicker: captureReveal{id: "screen-lock", token: "offer-1", hidden: true, paused: true},
		chatSend:      func(m hostipc.Message) error { sent = append(sent, *m.Capture); return nil },
	}
	s.cancelCaptureOnLock()
	want := captureReveal{id: "screen-lock", token: "offer-1"}
	if len(sent) != 1 || sent[0].Op != "record_cancel" || sent[0].ID != want.id || sent[0].Token != want.token {
		t.Fatalf("missing cancellation: %+v", sent)
	}
	if s.capturePicker != want {
		t.Fatalf("lost receipt or retained visibility: %+v", s.capturePicker)
	}
	s.finishCaptureReveal(want.id, false)
	if s.capturePicker != (captureReveal{}) || s.pausedForCapture != "" || s.contentVisible {
		t.Fatal("receipt must release the picker without revealing the window")
	}
}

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
	stopCursorProbe := sampleCaptureStartupCursor(t)
	started := time.Now()
	launch := func() (hostProcess, error) { return launchWindowsHostKind(dir, "--capture-host") }
	host, err := startRemoteSurface(t.TempDir(), "star", &Draft{}, launch, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	t.Logf("capture host ready in %v", time.Since(started))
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
	var editor uintptr
	for i, op := range []string{"view", "view", "pin", "view"} {
		id := fmt.Sprintf("synthetic-%s-%d", op, i)
		_ = host.process.GrantForeground()
		if err := host.sendCapture(capturePacket{Op: op, ID: id, Total: data.Len(), Data: data.Bytes()}); err != nil {
			t.Fatal(err)
		}
		receive("ack", id)
		if op == "view" {
			receive("editing", id)
			if i == 0 {
				t.Logf("host and synthetic PNG editor ready in %v", time.Since(started))
				stopCursorProbe()
			}
			hwnd, _ := activationInputState()
			if activationWindowPID(hwnd) != host.process.(*windowsHostProcess).pid || editor != 0 && editor != hwnd {
				t.Fatal("viewer did not reuse and activate its original editor")
			}
			editor = hwnd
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

// Observe the two system startup cursors without changing the user's pointer.
// Record only aggregate counts. Other programs may change the system cursor.
func sampleCaptureStartupCursor(t *testing.T) func() {
	t.Helper()
	var info struct {
		size, flags uint32
		cursor      uintptr
		x, y        int32
	}
	get := uiDLL.NewProc("GetCursorInfo")
	load := uiDLL.NewProc("LoadCursorW")
	starting, _, _ := load.Call(0, 32650)
	wait, _, _ := load.Call(0, 32514)
	if starting == 0 || wait == 0 {
		t.Fatal("system cursor handles unavailable")
	}
	stop, done := make(chan struct{}), make(chan struct{})
	var samples, busy, waiting int
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			// GetCursorInfo can overwrite cbSize, even on success.
			info.size = uint32(unsafe.Sizeof(info))
			if ok, _, _ := get.Call(uintptr(unsafe.Pointer(&info))); ok != 0 && info.flags&1 != 0 {
				samples++
				switch info.cursor {
				case starting:
					busy++
				case wait:
					waiting++
				}
			}
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
		}
	}()
	finish := sync.OnceFunc(func() {
		close(stop)
		<-done
		t.Logf("visible cursor samples=%d, IDC_APPSTARTING=%d, IDC_WAIT=%d", samples, busy, waiting)
	})
	t.Cleanup(finish)
	return finish
}
