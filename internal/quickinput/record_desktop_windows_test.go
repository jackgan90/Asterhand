//go:build windows

package quickinput

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostbundle"
)

func waitRecordUI(t *testing.T, s *nativeSurface, check string) {
	t.Helper()
	deadline := time.Now().Add(7 * time.Second)
	for time.Now().Before(deadline) {
		if evaluate(t, s, check) == "true" {
			return
		}
		time.Sleep(45 * time.Millisecond)
	}
	t.Fatal("timeout", check, evaluate(t, s, `JSON.stringify([innerWidth,innerHeight,document.getElementById('record-bar').dataset.state,document.getElementById('record-error').textContent,document.querySelector('video').error?.code,document.querySelector('video').readyState,document.querySelector('#record-player p')?.hidden])`))
}

// Leave only the close corner on the leftmost display. Use the real page
// and host messages without moving the pointer or pressing a global hotkey.
func checkRecordWindowRecovery(t *testing.T, h *captureHost, s *nativeSurface) {
	t.Helper()
	displays := captureDisplays()
	if len(displays) == 0 {
		t.Fatal("no test display")
	}
	left := displays[0].bounds()
	for _, d := range displays[1:] {
		if d.bounds().Min.X < left.Min.X {
			left = d.bounds()
		}
	}
	moveOutside := func() {
		surfaceSync(t, s, func() {
			var b nativeRect
			hwnd := s.hwnd.Load()
			uiDLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&b)))
			x := left.Min.X - int(b.Right-b.Left) + 100
			uiDLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(x), uintptr(left.Min.Y+60), 0, 0, 0x15)
		})
		if b := experienceState(t, s).bounds; int(b.Left) >= left.Min.X {
			t.Fatal("could not place the preview outside the screen", b)
		}
	}
	waitVisible := func(stage string) {
		t.Helper()
		for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
			var reachable bool
			surfaceSync(t, s, func() {
				hwnd := s.hwnd.Load()
				var b nativeRect
				uiDLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&b)))
				id, _, _ := uiDLL.NewProc("MonitorFromWindow").Call(hwnd, 2)
				m, ok := monitorDetails(id)
				r := s.capture.record
				reachable = ok && b.Left >= m.work.Left && b.Top >= m.work.Top &&
					b.Right <= m.work.Right && b.Bottom <= m.work.Bottom &&
					r != nil && r.confirming && r.phase == "preview" && r.ctx.Err() == nil
			})
			if reachable {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("preview not recovered", stage)
	}
	moveOutside()
	evaluate(t, s, `document.querySelector('#record-preview [data-rec=discard]').click()`)
	waitRecordUI(t, s, `!document.getElementById('record-confirm-save').hidden`)
	waitVisible("close")
	moveOutside()
	surfaceSync(t, s, func() { s.windowEvent(s.hwnd.Load(), 0x232, 0, 0) })
	waitVisible("dialog drag")
	moveOutside()
	h.command(capturePacket{Op: "reveal_recording", ID: h.active.id})
	waitVisible("screenshot hotkey")
	evaluate(t, s, `document.querySelector('[data-rec=keep]').click()`)
	waitRecordUI(t, s, `document.getElementById('record-confirm').hidden && !document.getElementById('record-preview').inert`)
}

// Exercise the actual preview button and STA without starting a chat client
// or delivering the test recording. Restore the same take after cancellation
// and leave saving available when an acknowledgement is missing.
func checkRecordPickerRecovery(t *testing.T, h *captureHost, s *nativeSurface) {
	t.Helper()
	var original recordingResult
	surfaceSync(t, s, func() { original = s.capture.record.result })
	var previous string
	for _, code := range []string{"cancel", recordSendUnknown} {
		evaluate(t, s, `document.querySelector('#record-preview [data-rec=send]').click()`)
		var event captureEvent
		for event.action == "" || event.action == "recording" || event.action == "editing" {
			select {
			case event = <-h.events:
			case <-time.After(4 * time.Second):
				t.Fatal("recording offer not received")
			}
		}
		if event.action != "record_offer" || event.offer == nil || event.offer.Token == previous ||
			event.offer.Total != int(original.size) || event.offer.Format != original.format {
			t.Fatal("invalid recording offer", event.action, event.offer)
		}
		h.event(event)
		expectCaptureReply(t, h, "record_offer", h.active.id)
		previous = event.offer.Token
		h.command(capturePacket{Op: "record_result", ID: h.active.id, Token: previous, Code: code})
		waitRecordUI(t, s, `!document.getElementById('record-preview').inert`)
		blocked := code == recordSendUnknown
		if got := evaluate(t, s, `document.querySelector('#record-preview [data-rec=send]').disabled`); (got == "true") != blocked {
			t.Fatal("unexpected send state", code, got)
		}
		surfaceSync(t, s, func() {
			r := s.capture.record
			if s.capture.hidden || r == nil || r.result != original || r.phase != "preview" || r.sendBlocked != blocked {
				t.Error("picker did not restore the current recording")
			}
		})
	}
}

// Only run from the isolated test directory set up by tests/recording/ui-build.ps1.
// The worker has the normal pipe and encoding implementation but no desktop
// input or real audio capture. Do not overwrite the Windows clipboard.
func TestRecordNativeUI(t *testing.T) {
	digest := os.Getenv("ASTERHAND_RECORD_PATTERN_SHA256")
	if digest == "" {
		t.Skip("requires synthetic recording build")
	}
	requireNativeDesktop(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pattern, err := os.ReadFile(filepath.Join(filepath.Dir(executable), hostbundle.RecorderExecutable))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(pattern)) != digest {
		t.Fatal("unexpected test executable", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := &captureHost{peer: &hostPeer{ctx: ctx, out: make(chan hostDelivery, 16), failures: make(chan error, 1)},
		home: t.TempDir(), theme: "star", locale: "zh-CN", events: make(chan captureEvent, 16), pins: newPinCollection(ctx)}
	defer h.release()
	f := syntheticDesktop(t)
	f.displays = []captureDisplay{{0, 0, 900, 600, 96}}
	s := openTestCapture(t, h, f, "record-ui", "start")
	if evaluate(t, s, captureTestDrag(346, 231)) != "true" {
		t.Fatal("selection failed")
	}
	evaluate(t, s, `document.querySelector('[data-action=record]').click()`)
	waitRecordUI(t, s, `!document.getElementById('record-settings').hidden`)
	evaluate(t, s, `document.querySelector('[data-toggle=countdown]').click()`)
	for _, format := range []string{"mp4", "gif"} {
		evaluate(t, s, `document.querySelector('[data-format=`+format+`]').click();document.querySelector('[data-rec=start]').click()`)
		waitRecordUI(t, s, `document.querySelector('#record-bar').dataset.state==='recording'`)
		surfaceSync(t, s, func() {
			var affinity uint32
			uiDLL.NewProc("GetWindowDisplayAffinity").Call(s.hwnd.Load(), uintptr(unsafe.Pointer(&affinity)))
			if affinity != 0x11 || s.capture.record == nil || s.capture.record.border == 0 {
				t.Error("control exclusion/border", affinity)
			}
		})
		time.Sleep(250 * time.Millisecond)
		evaluate(t, s, `document.querySelector('[data-rec=pause]').click()`)
		waitRecordUI(t, s, `document.querySelector('#record-bar').dataset.state==='paused'`)
		evaluate(t, s, `document.querySelector('[data-rec=resume]').click()`)
		waitRecordUI(t, s, `document.querySelector('#record-bar').dataset.state==='recording'`)
		time.Sleep(320 * time.Millisecond)
		evaluate(t, s, `document.querySelector('[data-rec=stop]').click()`)
		waitRecordUI(t, s, `!document.getElementById('record-preview').hidden`)
		if format == "mp4" {
			waitRecordUI(t, s, `document.querySelector('video').readyState>=2 && document.querySelectorAll('#record-thumbnails canvas').length===8`)
			evaluate(t, s, `document.querySelector('video').currentTime=.15`)
			waitRecordUI(t, s, `Math.abs(document.querySelector('video').currentTime-.15)<.05 && !document.querySelector('video').seeking`)
		} else {
			waitRecordUI(t, s, `document.querySelector('#record-player img').naturalWidth>0`)
		}
		checkRecordWindowRecovery(t, h, s)
		checkRecordPickerRecovery(t, h, s)
		var result recordingResult
		surfaceSync(t, s, func() { result = s.capture.record.result })
		if result.elapsed <= 0 || result.size == 0 {
			t.Fatal("missing data")
		}
		if err := result.publish(ctx, filepath.Join(h.home, "另存."+format)); err != nil {
			t.Fatal(err)
		}
		t.Logf("decoded and saved synthetic %s: %d ms, %d bytes", format, result.elapsed, result.size)
		evaluate(t, s, `document.querySelector('#record-preview [data-rec=restart]').click();document.querySelector('[data-rec=confirm]').click()`)
		waitRecordUI(t, s, `!document.querySelector('#editor').hidden && !document.getElementById('record-settings').hidden`)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(result.path); os.IsNotExist(err) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if _, err := os.Stat(result.path); !os.IsNotExist(err) {
			t.Fatal("stale recording", err)
		}
	}
	h.finish("")
	expectCaptureReply(t, h, "end", "record-ui")
}
