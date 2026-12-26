//go:build windows

package inputhost

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func TestRecordingPickerLockKeepsReceiptWithoutRestoringWindow(t *testing.T) {
	var sent []hostipc.CapturePacket
	role := &quickInputRole{
		capturePicker: captureReveal{id: "screen-lock", token: "offer-1", hidden: true, paused: true},
		chatSend:      func(m hostipc.Message) error { sent = append(sent, *m.Capture); return nil },
	}
	s := webviewhost.NewSurface(webviewhost.Options{Role: role})
	role.cancelCaptureOnLock(s)
	want := captureReveal{id: "screen-lock", token: "offer-1"}
	if len(sent) != 1 || sent[0].Op != "record_cancel" || sent[0].ID != want.id || sent[0].Token != want.token {
		t.Fatalf("missing cancellation: %+v", sent)
	}
	if role.capturePicker != want {
		t.Fatalf("lost receipt or retained visibility: %+v", role.capturePicker)
	}
	role.finishCaptureReveal(s, want.id, false)
	if role.capturePicker != (captureReveal{}) || role.pausedForCapture != "" || s.ContentVisible() {
		t.Fatal("receipt must release the picker without revealing the window")
	}
}

func TestCaptureLockSupersedesTemporaryHide(t *testing.T) {
	var sent []hostipc.CapturePacket
	role := &quickInputRole{
		pausedForCapture: "screen-lock",
		chatSend:         func(m hostipc.Message) error { sent = append(sent, *m.Capture); return nil },
	}
	s := webviewhost.NewSurface(webviewhost.Options{Role: role})
	role.cancelCaptureOnLock(s)
	if !s.ContentVisible() || role.pausedForCapture != "" || len(sent) != 1 || sent[0].Op != "cancel" || sent[0].ID != "screen-lock" {
		t.Fatal("lock failed to convert temporary pause into permanent hide", sent)
	}
	role.cancelCaptureOnLock(s)
	if len(sent) != 1 {
		t.Fatal("duplicate cancellation")
	}
}
