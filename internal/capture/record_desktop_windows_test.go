//go:build windows

package capture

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
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/recording"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
)

func TestRecordLockAndFocus(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := recording.NewTestSession(ctx, cancel, "recording", false, recording.Result{})
	c := &captureSurface{record: r, id: "job", events: make(chan captureEvent, 2)}
	s := webviewhost.NewSurface(webviewhost.Options{Role: c})
	s.SetPageInitialized(true)
	c.windowEvent(s, 0, webviewhost.WmActivateApp, 0, 0)
	if c.closed || ctx.Err() != nil {
		t.Fatal("switching to target application ended capture")
	}
	c.windowEvent(s, 0, webviewhost.WmWTSSessionChange, 7, 0)
	if !c.closed || ctx.Err() == nil {
		t.Fatal("lock did not shut down recorder")
	}
}

func TestRecordSendHostIgnoresLateResultsAndPageCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const id = "capture-recording"
	r := recording.NewTestSession(ctx, cancel, "sending", true, recording.Result{URL: "preview"})
	events := make(chan captureEvent, 4)
	c := &captureSurface{id: id, mode: "chat", record: r, events: events, hidden: true}
	s := webviewhost.NewSurface(webviewhost.Options{Epoch: "current", Role: c})
	s.SetDocumentReady(true)
	s.SetPageInitialized(true)
	h := &captureHost{peer: &hostipc.Peer{Ctx: t.Context(), Out: make(chan hostipc.Delivery, 4)}}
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
	if j.recordToken != p.Token || len(h.peer.Out) != 0 || s.PendingCommands() != 0 ||
		len(events) != 0 || c.closed || !r.CanRead(s, !c.closed, "GET", "preview") || r.Confirming() {
		t.Fatal("pending recording lost")
	}
	done := capturePacket{Op: "record_result", ID: id, Token: p.Token}
	h.command(done)
	h.command(done)
	if j.recordToken != "" || s.PendingCommands() != 1 {
		t.Fatal("result not consumed once")
	}
	fn, ok := s.TryDequeueCommand()
	if !ok {
		t.Fatal("missing queued result callback")
	}
	fn()
	if !c.closed || !r.Copied() || ctx.Err() == nil || len(events) != 1 || (<-events).action != "cancel" {
		t.Fatal("completed recording did not release its preview or touched clipboard state")
	}
}

func waitRecordUI(t *testing.T, s *webviewhost.Surface, check string) {
	t.Helper()
	deadline := time.Now().Add(7 * time.Second)
	for time.Now().Before(deadline) {
		if webviewtest.Evaluate(t, s, check) == "true" {
			return
		}
		time.Sleep(45 * time.Millisecond)
	}
	t.Fatal("timeout", check, webviewtest.Evaluate(t, s, `JSON.stringify([innerWidth,innerHeight,document.getElementById('record-bar').dataset.state,document.getElementById('record-error').textContent,document.querySelector('video').error?.code,document.querySelector('video').readyState,document.querySelector('#record-player p')?.hidden])`))
}

func checkRecordWindowRecovery(t *testing.T, h *captureHost, s *webviewhost.Surface) {
	t.Helper()
	displays := captureDisplays()
	if len(displays) == 0 {
		t.Fatal("no test display")
	}
	left := displays[0].Bounds()
	for _, d := range displays[1:] {
		if d.Bounds().Min.X < left.Min.X {
			left = d.Bounds()
		}
	}
	moveOutside := func() {
		webviewtest.Sync(t, s, func() {
			var b webviewhost.NativeRect
			hwnd := s.HWND()
			webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&b)))
			x := left.Min.X - int(b.Right-b.Left) + 100
			webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(x), uintptr(left.Min.Y+60), 0, 0, 0x15)
		})
		if b := webviewtest.ReadWindowState(t, s).Bounds; int(b.Left) >= left.Min.X {
			t.Fatal("could not place the preview outside the screen", b)
		}
	}
	waitVisible := func(stage string) {
		t.Helper()
		for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
			var reachable bool
			webviewtest.Sync(t, s, func() {
				hwnd := s.HWND()
				var b webviewhost.NativeRect
				webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&b)))
				id, _, _ := webviewhost.User32DLL.NewProc("MonitorFromWindow").Call(hwnd, 2)
				m, ok := webviewhost.MonitorDetails(id)
				c, _ := surfaceCapture(s)
				r := c.record
				reachable = ok && b.Left >= m.Work.Left && b.Top >= m.Work.Top &&
					b.Right <= m.Work.Right && b.Bottom <= m.Work.Bottom &&
					r != nil && r.Confirming() && r.Phase() == "preview" && r.Ctx().Err() == nil
			})
			if reachable {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("preview not recovered", stage)
	}
	moveOutside()
	webviewtest.Evaluate(t, s, `document.querySelector('#record-preview [data-rec=discard]').click()`)
	waitRecordUI(t, s, `!document.getElementById('record-confirm-save').hidden`)
	waitVisible("close")
	moveOutside()
	webviewtest.Sync(t, s, func() { s.ExecuteWindowEvent(s.HWND(), webviewhost.WmExitSizeMove, 0, 0) })
	waitVisible("dialog drag")
	moveOutside()
	h.command(capturePacket{Op: "reveal_recording", ID: h.active.id})
	waitVisible("screenshot hotkey")
	webviewtest.Evaluate(t, s, `document.querySelector('[data-rec=keep]').click()`)
	waitRecordUI(t, s, `document.getElementById('record-confirm').hidden && !document.getElementById('record-preview').inert`)
}

func checkRecordPickerRecovery(t *testing.T, h *captureHost, s *webviewhost.Surface) {
	t.Helper()
	var original recording.Result
	webviewtest.Sync(t, s, func() {
		c, _ := surfaceCapture(s)
		original = c.record.Result()
	})
	var previous string
	for _, code := range []string{"cancel", recording.SendUnknown} {
		webviewtest.Evaluate(t, s, `document.querySelector('#record-preview [data-rec=send]').click()`)
		var event captureEvent
		for event.action == "" || event.action == "recording" || event.action == "editing" {
			select {
			case event = <-h.events:
			case <-time.After(4 * time.Second):
				t.Fatal("recording offer not received")
			}
		}
		if event.action != "record_offer" || event.offer == nil || event.offer.Token == previous ||
			event.offer.Total != int(original.Size) || event.offer.Format != original.Format {
			t.Fatal("invalid recording offer", event.action, event.offer)
		}
		h.event(event)
		expectCaptureReply(t, h, "record_offer", h.active.id)
		previous = event.offer.Token
		h.command(capturePacket{Op: "record_result", ID: h.active.id, Token: previous, Code: code})
		waitRecordUI(t, s, `!document.getElementById('record-preview').inert`)
		blocked := code == recording.SendUnknown
		if got := webviewtest.Evaluate(t, s, `document.querySelector('#record-preview [data-rec=send]').disabled`); (got == "true") != blocked {
			t.Fatal("unexpected send state", code, got)
		}
		webviewtest.Sync(t, s, func() {
			c, _ := surfaceCapture(s)
			r := c.record
			if c.hidden || r == nil || r.Result() != original || r.Phase() != "preview" || r.SendBlocked() != blocked {
				t.Error("picker did not restore the current recording")
			}
		})
	}
}

// Only run from the isolated test directory set up by tests/recording/ui-build.ps1.
func TestRecordNativeUI(t *testing.T) {
	digest := os.Getenv("ASTERHAND_RECORD_PATTERN_SHA256")
	if digest == "" {
		t.Skip("requires synthetic recording build")
	}
	webviewtest.RequireNativeDesktop(t)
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
	h := &captureHost{peer: &hostipc.Peer{Ctx: ctx, Out: make(chan hostipc.Delivery, 16), Failures: make(chan error, 1)},
		home: t.TempDir(), theme: "star", locale: "zh-CN", events: make(chan captureEvent, 16), pins: newPinCollection(ctx)}
	defer h.release()
	f := syntheticDesktop(t)
	f.displays = []Display{{X: 0, Y: 0, Width: 900, Height: 600, DPI: 96}}
	s := openTestCapture(t, h, f, "record-ui", "start")
	if webviewtest.Evaluate(t, s, captureTestDrag(346, 231)) != "true" {
		t.Fatal("selection failed")
	}
	webviewtest.Evaluate(t, s, `document.querySelector('[data-action=record]').click()`)
	waitRecordUI(t, s, `!document.getElementById('record-settings').hidden`)
	if webviewtest.Evaluate(t, s, `document.querySelector('[data-toggle=countdown]').getAttribute('aria-pressed')`) != "false" {
		t.Fatal("expected recording countdown disabled by default")
	}
	for _, format := range []string{"mp4", "gif"} {
		webviewtest.Evaluate(t, s, `document.querySelector('[data-format=`+format+`]').click();document.querySelector('[data-rec=start]').click()`)
		waitRecordUI(t, s, `document.querySelector('#record-bar').dataset.state==='recording'`)
		webviewtest.Sync(t, s, func() {
			var affinity uint32
			webviewhost.User32DLL.NewProc("GetWindowDisplayAffinity").Call(s.HWND(), uintptr(unsafe.Pointer(&affinity)))
			c, _ := surfaceCapture(s)
			if affinity != webviewhost.WdaExcludeFromCapture || c.record == nil || c.record.Border() == 0 {
				t.Error("control exclusion/border", affinity)
			}
		})
		time.Sleep(250 * time.Millisecond)
		webviewtest.Evaluate(t, s, `document.querySelector('[data-rec=pause]').click()`)
		waitRecordUI(t, s, `document.querySelector('#record-bar').dataset.state==='paused'`)
		webviewtest.Evaluate(t, s, `document.querySelector('[data-rec=resume]').click()`)
		waitRecordUI(t, s, `document.querySelector('#record-bar').dataset.state==='recording'`)
		time.Sleep(320 * time.Millisecond)
		webviewtest.Evaluate(t, s, `document.querySelector('[data-rec=stop]').click()`)
		waitRecordUI(t, s, `!document.getElementById('record-preview').hidden`)
		if format == "mp4" {
			waitRecordUI(t, s, `document.querySelector('video').readyState>=2 && document.querySelectorAll('#record-thumbnails canvas').length===8`)
			webviewtest.Evaluate(t, s, `document.querySelector('video').currentTime=.15`)
			waitRecordUI(t, s, `Math.abs(document.querySelector('video').currentTime-.15)<.05 && !document.querySelector('video').seeking`)
		} else {
			waitRecordUI(t, s, `document.querySelector('#record-player img').naturalWidth>0`)
		}
		checkRecordWindowRecovery(t, h, s)
		checkRecordPickerRecovery(t, h, s)
		var result recording.Result
		webviewtest.Sync(t, s, func() {
			c, _ := surfaceCapture(s)
			result = c.record.Result()
		})
		if result.Elapsed <= 0 || result.Size == 0 {
			t.Fatal("missing data")
		}
		if err := result.Publish(ctx, filepath.Join(h.home, "另存."+format)); err != nil {
			t.Fatal(err)
		}
		t.Logf("decoded and saved synthetic %s: %d ms, %d bytes", format, result.Elapsed, result.Size)
		webviewtest.Evaluate(t, s, `document.querySelector('#record-preview [data-rec=restart]').click();document.querySelector('[data-rec=confirm]').click()`)
		waitRecordUI(t, s, `!document.querySelector('#editor').hidden && !document.getElementById('record-settings').hidden`)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(result.Path); os.IsNotExist(err) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if _, err := os.Stat(result.Path); !os.IsNotExist(err) {
			t.Fatal("stale recording", err)
		}
	}
	h.finish("")
	expectCaptureReply(t, h, "end", "record-ui")
}
