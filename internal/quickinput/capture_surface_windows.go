//go:build windows

package quickinput

import (
	"encoding/json"
	"image"
	"io"
	"strings"
	"time"
	"unsafe"
)

type captureEvent struct {
	id, action, code string
	png              []byte
	point            image.Point
	source           *nativeSurface // window lifetime events, independent of an edit
}

// All mutable fields of captureSurface belong to the WebView's UI thread.
type captureSurface struct {
	id, mode, label      string
	frame                captureFrame
	events               chan<- captureEvent
	ready                chan<- error
	standby              chan<- struct{}
	stream               captureStream
	seq                  uint64
	hidden, closed, busy bool
	shared               bool
	foreground           uintptr
}

func (c *captureSurface) resource(method, uri, epoch string) ([]byte, string, int) {
	const prefix = captureOrigin + "/"
	if method == "GET" && !c.closed && strings.HasPrefix(uri, prefix) {
		name := strings.TrimPrefix(uri, prefix)
		mime := ""
		switch name {
		case "frame-" + epoch:
			if c.id != "" && len(c.frame.pixels) > 0 {
				return c.frame.pixels, c.frame.mime, 200
			}
		case "capture.html?epoch=" + epoch:
			name = "capture.html"
			mime = "text/html; charset=utf-8"
		case "capture.css":
			mime = "text/css; charset=utf-8"
		case "capture-bridge.mjs", "capture.mjs", "capture-document.mjs", "capture-geometry.mjs", "capture-render.mjs", "capture-toolbar.mjs", "capture-overlay.mjs", "i18n.mjs", "i18n-catalog.mjs", "webview2-bridge.mjs":
			mime = "application/javascript; charset=utf-8"
		}
		if mime != "" {
			if data, err := inputAssets.ReadFile("assets/" + name); err == nil {
				return data, mime, 200
			}
		}
	}
	return []byte("Blocked"), "text/plain", 403
}

func (c *captureSurface) place(s *nativeSurface) {
	s.placing = true
	defer func() { s.placing = false }()
	b := c.frame.bounds
	hwnd := s.hwnd.Load()
	if !s.initialized {
		// Square corners and no animated transition on the full-screen mask.
		const transitionsForcedDisabled, cornerPreference = 3, 33
		set := dwmDLL.NewProc("DwmSetWindowAttribute")
		enabled := uint32(1)
		set.Call(hwnd, transitionsForcedDisabled, uintptr(unsafe.Pointer(&enabled)), 4)
		set.Call(hwnd, cornerPreference, uintptr(unsafe.Pointer(&enabled)), 4)
	}
	uiDLL.NewProc("SetWindowPos").Call(hwnd, ^uintptr(0), uintptr(b.Min.X), uintptr(b.Min.Y), uintptr(b.Dx()), uintptr(b.Dy()), 0x10)
}

func (c *captureSurface) show(s *nativeSurface) {
	if c.closed || s.closing {
		return
	}
	c.hidden = false
	hwnd := s.hwnd.Load()
	uiDLL.NewProc("ShowWindow").Call(hwnd, 5)
	uiDLL.NewProc("SetForegroundWindow").Call(hwnd)
	_ = s.controller.call(12, 0)
}

func (c *captureSurface) finish(action string) {
	if c.closed || c.id == "" {
		return
	}
	c.closed = true
	c.frame.pixels = nil
	c.stream = captureStream{}
	c.events <- captureEvent{id: c.id, action: action}
}

func (c *captureSurface) cancel() { c.finish("cancel") }

func (c *captureSurface) windowEvent(s *nativeSurface, hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	switch msg {
	case 5: // WM_SIZE
		if s.controller != nil {
			var r nativeRect
			uiDLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&r)))
			_ = s.controller.call(6, uintptr(unsafe.Pointer(&r)))
		}
	case 7: // WM_SETFOCUS
		if s.controller != nil {
			_ = s.controller.call(12, 0)
		}
	case 0x1c: // WM_ACTIVATEAPP. Focus changes within the editor don't count.
		if w == 0 && s.pageInitialized && !c.hidden && !s.closing {
			c.cancel()
		}
	case 0x7e: // WM_DISPLAYCHANGE
		c.cancel()
	case 0x2e0: // WM_DPICHANGED during initial placement is expected.
		if s.initialized && !s.placing {
			c.cancel()
		}
	case 0x2b1:
		if w == 7 || w == 4 || w == 2 || w == 6 {
			// Losing foreground can queue a cancel before the lock arrives.
			// Lock applies to the window even when the edit is already over.
			if !s.closing {
				c.closed, c.hidden = true, true
				c.frame.pixels, c.stream = nil, captureStream{}
				uiDLL.NewProc("ShowWindow").Call(hwnd, 0)
				c.events <- captureEvent{source: s, action: "lock"}
			}
		}
	default:
		return defaultWindowEvent(hwnd, msg, w, l)
	}
	return 0
}

type capturePageMessage struct {
	Version    int    `json:"version"`
	Shared     bool   `json:"shared"`
	Generation string `json:"generation"`
	Kind       string `json:"kind"`
	Sequence   uint64 `json:"sequence"`
	Action     string `json:"action"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Offset     int    `json:"offset"`
	Total      int    `json:"total"`
	Data       []byte `json:"data"`
}

func (c *captureSurface) message(s *nativeSurface, raw string) {
	var m capturePageMessage
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if c.closed || decoder.Decode(&m) != nil || decoder.Decode(new(any)) != io.EOF || m.Version != 1 {
		return
	}
	if m.Generation != s.epoch || s.closing {
		return
	}
	if m.Kind == "ready" && !s.documentReady {
		c.shared = m.Shared
		s.documentReady = true
		if c.id == "" {
			s.suspend(nil)
			close(c.standby)
		} else {
			c.startFrame(s)
		}
		return
	}
	if c.id == "" || !s.documentReady {
		return
	}
	switch m.Kind {
	case "initialized":
		if s.pageInitialized {
			return
		}
		c.frame.pixels = nil
		c.frame.windows = nil
		foreground, _ := activationInputState()
		if foreground != 0 && c.foreground != 0 && foreground != c.foreground {
			c.cancel()
			return
		}
		s.pageInitialized = true
		c.show(s)
		if c.ready != nil {
			c.ready <- nil
		} else {
			s.ready <- nil
		}
	case "failed":
		c.finish("error")
	case "cancel":
		c.cancel()
	case "output":
		if s.pageInitialized && !c.busy && m.Sequence == c.seq+1 {
			c.output(s, m)
		}
	}
}

// A failed transfer can use the original in-memory image. Never sample the
// desktop again to retry delivery, and keep viewer input on the PNG path.
func (c *captureSurface) startFrame(s *nativeSurface) {
	// Resume rendering behind the hidden HWND. Revealing the window before
	// the new document paints can expose the previous edit's last frame.
	if err := s.controller.call(4, 1); err != nil {
		c.finish("error")
		return
	}
	if c.shared && c.frame.mime == "image/bmp" && c.sendSharedFrame(s) == nil {
		return
	}
	if err := s.postJSON(c.frameInit(s)); err != nil {
		c.finish("error")
	}
}

func (c *captureSurface) output(s *nativeSurface, m capturePageMessage) {
	switch m.Action {
	case "append":
		if c.mode != "chat" {
			c.finish("error")
			return
		}
	case "copy", "pin", "save", "choose":
	default:
		c.finish("error")
		return
	}
	if !c.stream.accept(m.Action, m.Offset, m.Total, m.Data, time.Now()) {
		c.finish("error")
		return
	}
	if err := s.postJSON(map[string]any{"kind": "ack", "generation": s.epoch, "offset": len(c.stream.data), "sequence": m.Sequence}); err != nil {
		c.finish("error")
		return
	}
	if len(c.stream.data) != m.Total {
		return
	}
	data := c.stream.data
	c.stream = captureStream{}
	c.seq = m.Sequence
	c.busy = true
	if m.Action == "choose" || m.Action == "save" {
		c.hidden = true
		allowForegroundTransfer()
		uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 0)
	}
	point := c.frame.bounds.Min.Add(image.Pt(m.X, m.Y))
	if c.mode == "edit" || !point.In(c.frame.bounds) {
		point = c.frame.bounds.Min.Add(image.Pt(c.frame.bounds.Dx()/2, c.frame.bounds.Dy()/2))
	}
	c.events <- captureEvent{id: c.id, action: m.Action, png: data, point: point}
}

func (c *captureSurface) retry(s *nativeSurface, code string) {
	if !c.busy || s.closing || c.closed {
		return
	}
	c.busy = false
	if c.hidden {
		c.show(s)
	}
	if s.postJSON(map[string]any{"kind": "result", "generation": s.epoch, "sequence": c.seq, "code": code}) != nil {
		c.finish("error")
	}
}
