//go:build windows

package capture

import (
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
)

func TestCaptureRejectsOldDocument(t *testing.T) {
	events := make(chan captureEvent, 8)
	c := &captureSurface{id: "active", mode: "screen", events: events, frame: Frame{pixels: []byte{7}}}
	s := webviewhost.NewSurface(webviewhost.Options{Epoch: "current", Role: c})
	c.message(s, `{"version":1,"kind":"ready","generation":"expired","shared":true}`)
	if s.DocumentReady() || c.shared {
		t.Fatal("stale ready")
	}
	s.SetDocumentReady(true)
	c.message(s, `{"version":1,"kind":"initialized","generation":"expired"}`)
	if s.PageInitialized() || len(c.frame.pixels) == 0 {
		t.Fatal("stale initialized")
	}
	s.SetPageInitialized(true)
	c.message(s, `{"version":1,"kind":"output","generation":"expired","sequence":1,"action":"append"}`)
	c.message(s, `{"version":1,"kind":"failed","generation":"expired"}`)
	c.message(s, `{"version":1,"kind":"cancel","generation":"expired"}`)
	if c.closed || len(events) != 0 || len(s.Ready()) != 0 {
		t.Fatal("old document affected active job")
	}
	c.message(s, `{"version":1,"kind":"cancel","generation":"current"}`)
	if !c.closed || len(events) != 1 || (<-events).id != "active" {
		t.Fatal("current document could not cancel")
	}
}

func TestCaptureLockAfterFocusLoss(t *testing.T) {
	events := make(chan captureEvent, 2)
	c := &captureSurface{id: "screen", events: events}
	s := webviewhost.NewSurface(webviewhost.Options{Role: c})
	s.SetPageInitialized(true)
	c.windowEvent(s, 0, webviewhost.WmActivateApp, 0, 0)
	c.windowEvent(s, 0, webviewhost.WmWTSSessionChange, 7, 0)
	if len(events) != 2 || (<-events).action != "cancel" {
		t.Fatal("lost lock during cancellation")
	}
	if e := <-events; e.source != s || e.action != "lock" {
		t.Fatal("lock must tear down the entire window")
	}
}

func TestCaptureRetiresStalledStandbyDuringPinTransfer(t *testing.T) {
	s := webviewhost.NewSurface(webviewhost.Options{})
	s.CloseDone()
	h := &captureHost{peer: &hostipc.Peer{Ctx: t.Context()}, editor: s, idleSince: time.Now(), standby: make(chan struct{})}
	defer h.release()
	j := h.newJob("forward", "forward", "")
	h.maintain(h.idleSince.Add(11 * time.Second))
	if h.editor != nil || h.active != j || j.ctx.Err() != nil {
		t.Fatal("failed to retire only the stalled editor")
	}
}

func expectCaptureReply(t *testing.T, h *captureHost, op, id string) {
	t.Helper()
	select {
	case item := <-h.peer.Out:
		if p := item.Message.Capture; p == nil || p.Op != op || p.ID != id {
			t.Fatalf("expected %s for %s, got %+v", op, id, p)
		}
	default:
		t.Fatal("missing capture reply", op, id)
	}
}

func grantTestCapture(t *testing.T, h *captureHost, e captureEvent) {
	t.Helper()
	if e.id != h.active.id || e.action != "prepared" {
		t.Fatalf("expected prepared editor for %s, got %s for %s", h.active.id, e.action, e.id)
	}
	h.event(e)
	expectCaptureReply(t, h, "prepared", e.id)
	h.command(capturePacket{Op: "activate_screen", ID: e.id})
}

func waitTestCaptureEditor(t *testing.T, h *captureHost, j *captureJob) {
	t.Helper()
	if j.mode == "screen" {
		select {
		case e := <-h.events:
			grantTestCapture(t, h, e)
		case err := <-j.ready:
			t.Fatalf("%s: editor returned before activation: %v", j.id, err)
		case <-time.After(12 * time.Second):
			t.Fatal("editor not prepared", j.id)
		}
	}
	select {
	case err := <-j.ready:
		if err != nil {
			t.Fatal(err)
		}
		j.ready = nil
	case e := <-h.events:
		t.Fatalf("open %s: %s", j.id, e.action)
	case <-j.screen.Done():
		t.Fatal("editor closed before ready", j.id)
	case <-time.After(12 * time.Second):
		t.Fatal("editor timeout", j.id)
	}
}

func openTestCapture(t *testing.T, h *captureHost, frame Frame, id, mode string) *webviewhost.Surface {
	t.Helper()
	j := h.newJob(id, mode, "")
	h.openFrame(frame)
	waitTestCaptureEditor(t, h, j)
	return j.screen
}

func TestCaptureNativeReuse(t *testing.T) {
	webviewtest.RequireNativeDesktop(t)
	h := &captureHost{
		peer: &hostipc.Peer{Ctx: t.Context(), Out: make(chan hostipc.Delivery, 16), Failures: make(chan error, 1)},
		home: t.TempDir(), theme: "star", locale: "zh-CN",
		events: make(chan captureEvent, 16), pins: newPinCollection(t.Context()),
	}
	defer h.release()
	frame := syntheticDesktop(t)
	frame.windows = []Window{{Width: 400, Height: 600}}
	s := openTestCapture(t, h, frame, "one", "screen")
	hwnd := s.HWND()
	var epoch string
	webviewtest.Sync(t, s, func() { epoch = s.Epoch() })
	if webviewtest.Evaluate(t, s, captureTestDrag(260, 140)) != "true" {
		t.Fatal("first selection")
	}
	h.finish("")
	expectCaptureReply(t, h, "end", "one")
	if h.active != nil || h.editor != s || h.standby == nil || webviewtest.ReadWindowState(t, s).Visible {
		t.Fatal("editor was not hidden and retained")
	}
	select {
	case <-h.standby:
	case <-time.After(10 * time.Second):
		t.Fatal("no clean page")
	}
	webviewtest.Sync(t, s, func() {
		c, _ := surfaceCapture(s)
		if s.Epoch() == epoch || c.id != "" || c.frame.pixels != nil || c.frame.windows != nil || c.stream.data != nil || !c.hidden || s.PageInitialized() {
			t.Error("old edit survived in standby")
		}
		c.shared = false
	})
	h.theme = "frost"
	frame.windows = []Window{{X: 10, Y: 30, Width: 300, Height: 200}}
	if openTestCapture(t, h, frame, "two", "start") != s || s.HWND() != hwnd {
		t.Fatal("window was recreated")
	}
	if webviewtest.Evaluate(t, s, `(() => {
        const img = document.querySelector('#surface > img');
        return img?.naturalWidth === 900 && document.querySelector('#dock').hidden &&
               document.documentElement.dataset.theme === 'frost';
    })()`) != "true" {
		t.Fatal("expected fresh editor, new theme and BMP fallback")
	}
	if webviewtest.Evaluate(t, s, `(() => {
        const surface = document.querySelector('#surface');
        surface.setPointerCapture = () => {};
        for (const kind of ['pointerdown', 'pointerup']) {
            surface.dispatchEvent(new PointerEvent(kind, {pointerId: 1, button: 0, isPrimary: true,
                bubbles: true, clientX: innerWidth / 5, clientY: innerHeight / 5}));
        }
        const r = document.querySelector('#frame').getBoundingClientRect();
        return !document.querySelector('#dock').hidden && !document.querySelector('#handles').hidden &&
            Math.round(r.x * 900 / innerWidth) === 10 && Math.round(r.y * 600 / innerHeight) === 30 &&
            Math.round(r.width * 900 / innerWidth) === 300 && Math.round(r.height * 600 / innerHeight) === 200;
    })()`) != "true" {
		t.Fatal("click did not commit the new window on fallback")
	}
	webviewtest.Sync(t, s, func() {
		c, _ := surfaceCapture(s)
		if c.id != "two" || c.mode != "chat" || len(c.frame.pixels) != 0 || c.seq != 0 {
			t.Error("wrong current job")
		}
		if _, _, status := c.resource("GET", Origin+"/frame-"+s.Epoch(), s.Epoch()); status != 403 {
			t.Error("frame readable after initialization")
		}
	})
	h.finish("")
	expectCaptureReply(t, h, "end", "two")
	if openTestCapture(t, h, frame, "three", "screen") != s || s.HWND() != hwnd {
		t.Fatal("screen activation replaced the editor")
	}
	waitCaptureKeyboardFocus(t, s)
	h.finish("")
	expectCaptureReply(t, h, "end", "three")
	webviewhost.User32DLL.NewProc("SendMessageW").Call(hwnd, webviewhost.WmWTSSessionChange, 7, 0)
	select {
	case e := <-h.events:
		if e.source != s || e.action != "lock" {
			t.Fatal("lock did not address standby editor", e.action)
		}
		h.editorLost("")
	case <-time.After(2 * time.Second):
		t.Fatal("lock event missing")
	}
	if h.editor != nil || s.HWND() != 0 {
		t.Fatal("idle editor survived lock")
	}
}
