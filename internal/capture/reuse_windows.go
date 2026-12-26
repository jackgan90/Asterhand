//go:build windows

package capture

import (
	"runtime/debug"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

// The host serializes jobs. Only the editor's STA touches the document,
// its current frame and the WebView2 controller once the window is running.
func (h *captureHost) openFrame(frame Frame) {
	j := h.active
	mode := map[string]string{"start": "chat", "screen": "screen", "view": "edit"}[j.mode]
	c := &captureSurface{ctx: j.ctx, id: j.id, mode: mode, label: j.label, frame: frame, events: h.events, source: j.source}
	if c.source.window == 0 {
		c.source.window = captureForeground()
	}
	h.standby, h.idleSince = nil, time.Time{}
	if h.editor == nil {
		var s *webviewhost.Surface
		s = webviewhost.NewSurface(webviewhost.Options{
			Home:   h.home,
			Theme:  h.theme,
			Locale: h.locale,
			Role:   c,
			OnFailure: func(error) {
				select {
				case h.events <- captureEvent{source: s, action: "error"}:
				case <-h.peer.Ctx.Done():
				}
			},
		})
		h.editor, j.screen, j.ready = s, s, s.Ready()
		go s.Run()
		return
	}

	// The page can still be navigating after a rapid cancel/reopen. Whichever
	// arrives second (the new frame or the page's ready) starts this edit.
	s, theme, locale := h.editor, h.theme, h.locale
	ready := make(chan error, 1)
	j.screen, j.ready, c.ready = s, ready, ready
	if err := s.Dispatch(j.ctx, func() {
		prev, ok := surfaceCapture(s)
		if s.Closing() || !ok || prev.closed || prev.id != "" {
			c.finish("error")
			return
		}
		c.shared = prev.shared
		s.SetThemeLocale(theme, locale)
		s.SetRole(c)
		c.place(s)
		if s.DocumentReady() {
			s.Resume()
			c.startFrame(s)
		}
	}); err != nil {
		h.editorLost("quickinput.capture.native.unavailable")
	}
}

// Hide first, then navigate away from all per-edit JavaScript state. Only
// the new, empty document can become the next job's standby page.
func (h *captureHost) park(j *captureJob, reuse bool) (bool, *hostipc.CaptureFocusReport) {
	type parkResult struct {
		reuse bool
		focus *hostipc.CaptureFocusReport
	}
	s := j.screen
	standby, result := make(chan struct{}), make(chan parkResult, 1)
	if err := s.Dispatch(j.ctx, func() {
		c, ok := surfaceCapture(s)
		var outcome parkResult
		if !ok {
			result <- outcome
			return
		}
		c.stopFocusCheck(s)
		if c.mode == "screen" && c.id == j.id {
			outcome.focus = c.startupFocus.diagnostic()
		}
		if fg, _ := webviewhost.ActivationInputState(); fg == s.HWND() {
			webviewhost.AllowForegroundTransfer()
		}
		c.hidden, c.closed = true, true
		c.frame, c.stream = Frame{}, Stream{}
		webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 0)
		if c.record != nil {
			c.record.Detach(s)
		}
		if !reuse || s.Closing() || !s.PageInitialized() || s.Controller().Call(webviewhost.Wv2ControllerPutIsVisible, 0) != nil {
			result <- outcome
			return
		}
		s.SetRole(&captureSurface{events: c.events, hidden: true, standby: standby})
		s.ResetDocument(model.ID())
		outcome.reuse = s.Core().PutText(webviewhost.Wv2CoreNavigate, s.PageURL()) == nil
		result <- outcome
	}); err != nil {
		return false, nil
	}
	select {
	case outcome := <-result:
		if outcome.reuse {
			h.standby, h.idleSince = standby, time.Now()
		}
		return outcome.reuse, outcome.focus
	case <-s.Done():
	case <-time.After(300 * time.Millisecond):
	}
	return false, nil
}

func (h *captureHost) editorLost(code string) {
	if h.active != nil && h.active.screen != nil {
		h.endJob(code, false)
		return
	}
	h.closeEditor()
	h.idle()
}

func (h *captureHost) closeEditor() {
	h.graphics.Close()
	if s := h.editor; s != nil {
		h.editor, h.standby, h.idleSince = nil, nil, time.Time{}
		if err := s.Close(); err != nil {
			h.peer.Fail(err)
		}
	}
}

// Run at most one heap trim per idle period, off the capture/close path.
// The host has no active-frame cache. A healthy blank page has no expiry.
func (h *captureHost) maintain(now time.Time) {
	// A pinned image can wait for a chat recipient without using the editor.
	if h.editor == nil || h.active != nil && h.active.screen != nil {
		return
	}
	if h.pressure.low() {
		h.editorLost("")
		return
	}
	if h.standby == nil {
		return
	}
	select {
	case <-h.standby:
		if now.Sub(h.idleSince) >= 2*time.Second {
			h.standby = nil
			debug.FreeOSMemory()
		}
	default:
		// Don't retain an unresponsive page with the previous frame in it.
		if now.Sub(h.idleSince) >= 10*time.Second {
			h.editorLost("")
		}
	}
}

type captureMemoryPressure windows.Handle

func watchCaptureMemory() captureMemoryPressure {
	const lowMemoryResourceNotification = 0
	handle, _, _ := webviewhost.Kernel32DLL.NewProc("CreateMemoryResourceNotification").Call(lowMemoryResourceNotification)
	return captureMemoryPressure(handle)
}

func (m captureMemoryPressure) low() bool {
	if m == 0 {
		return false
	}
	var low int32
	ok, _, _ := webviewhost.Kernel32DLL.NewProc("QueryMemoryResourceNotification").Call(uintptr(m), uintptr(unsafe.Pointer(&low)))
	return ok != 0 && low != 0
}

func (m captureMemoryPressure) close() {
	if m != 0 {
		windows.CloseHandle(windows.Handle(m))
	}
}
