//go:build windows

package capture

import (
	"context"
	"encoding/json"
	"image"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/assets"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/recording"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/web"
)

type captureEvent struct {
	id, action, code string
	offer            *capturePacket
	png              []byte
	point            image.Point
	source           *webviewhost.Surface // window lifetime events, independent of an edit
}

// All mutable fields of captureSurface belong to the WebView's UI thread.
type captureSurface struct {
	ctx                  context.Context
	record               *recording.Session
	devices              recording.Devices
	loadingDevices       bool
	id, mode, label      string
	frame                Frame
	events               chan<- captureEvent
	ready                chan<- error
	standby              chan<- struct{}
	stream               Stream
	seq                  uint64
	hidden, closed, busy bool
	shared               bool
	source               captureSource
	activationRequested  bool
	startupFocus         captureStartupFocus
}

func surfaceCapture(s *webviewhost.Surface) (*captureSurface, bool) {
	if s == nil {
		return nil, false
	}
	c, ok := s.Role().(*captureSurface)
	return c, ok && c != nil
}

// webviewhost.SurfaceRole & extension interfaces.
func (c *captureSurface) TitleKey() string { return "quickinput.capture.native.title" }
func (c *captureSurface) PageURL(s *webviewhost.Surface) string {
	return Origin + "/capture.html?epoch=" + s.Epoch()
}
func (c *captureSurface) ProfileDir(s *webviewhost.Surface) string {
	return filepath.Join(s.Home(), "capture-profile")
}
func (c *captureSurface) WindowStyles() (uintptr, uintptr) {
	return webviewhost.WsPopup, webviewhost.WsExToolWindow | webviewhost.WsExTopmost
}
func (c *captureSurface) UseNativeFrame() bool        { return false }
func (c *captureSurface) TransparentBackground() bool { return false }
func (c *captureSurface) OnWindowCreated(s *webviewhost.Surface) {
	c.place(s)
}
func (c *captureSurface) OnWindowReady(*webviewhost.Surface) {}
func (c *captureSurface) ContentSecurityPolicy() string {
	return webviewhost.InputCSP + "; media-src 'self'"
}
func (c *captureSurface) InterceptResource(s *webviewhost.Surface, req, args *webviewhost.ComRef, method, uri string) bool {
	if c.record != nil && c.record.PreviewRequest(s, !c.closed && s.Role() == c, req, args, method, uri) {
		return true
	}
	return false
}
func (c *captureSurface) ServeResource(s *webviewhost.Surface, method, uri string) ([]byte, string, int) {
	return c.resource(method, uri, s.Epoch())
}
func (c *captureSurface) HandleMessage(s *webviewhost.Surface, raw string) {
	c.message(s, raw)
}
func (c *captureSurface) OnClose(s *webviewhost.Surface) {
	if c.record != nil {
		c.record.Reply(s, c, "closeRequested", "")
	} else {
		c.cancel()
	}
}
func (c *captureSurface) OnTimer(s *webviewhost.Surface, id uintptr) {
	c.checkFocusTimer(s, id)
}
func (c *captureSurface) HandleWindowEvent(s *webviewhost.Surface, hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	return c.windowEvent(s, hwnd, msg, w, l)
}

// recording.Host callbacks.
func (c *captureSurface) CaptureID() string                 { return c.id }
func (c *captureSurface) PreviewOrigin() string             { return Origin }
func (c *captureSurface) Active() bool                      { return !c.closed }
func (c *captureSurface) Hidden() bool                      { return c.hidden }
func (c *captureSurface) ActiveSession() *recording.Session { return c.record }
func (c *captureSurface) SetSession(r *recording.Session)   { c.record = r }
func (c *captureSurface) EmitAction(action, code string, offer *hostipc.CapturePacket) {
	c.events <- captureEvent{id: c.id, action: action, code: code, offer: offer}
}
func (c *captureSurface) FailClosed(code string) {
	c.closed = true
	c.events <- captureEvent{id: c.id, action: "record_failed", code: code}
}
func (c *captureSurface) Finish(action string) { c.finish(action) }
func (c *captureSurface) RestoreCaptureLayout(s *webviewhost.Surface) {
	c.place(s)
}
func (c *captureSurface) HideForSend(s *webviewhost.Surface) {
	c.hidden = true
	webviewhost.AllowForegroundTransfer()
	webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 0)
}
func (c *captureSurface) StartSizing(s *webviewhost.Surface, edge int) {
	hwnd := s.HWND()
	fg := captureForeground()
	if edge < 1 || edge > 8 || fg != hwnd || !captureKeyDown(1) {
		return
	}
	webviewhost.User32DLL.NewProc("ReleaseCapture").Call()
	webviewhost.User32DLL.NewProc("PostMessageW").Call(hwnd, webviewhost.WmSysCommand, webviewhost.ScSize+uintptr(edge), 0)
}

func (c *captureSurface) resource(method, uri, epoch string) ([]byte, string, int) {
	const prefix = Origin + "/"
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
		case "capture.css", "capture-record.css":
			mime = "text/css; charset=utf-8"
		case "capture-bridge.mjs", "capture.mjs", "capture-document.mjs", "capture-geometry.mjs", "capture-marks.mjs", "capture-render.mjs", "capture-toolbar.mjs", "capture-overlay.mjs", "capture-record.mjs", "capture-playback.mjs", "i18n.mjs", "i18n-catalog.mjs", "webview2-bridge.mjs":
			mime = "application/javascript; charset=utf-8"
		case "web/i18n-runtime.mjs":
			if data, err := web.Files.ReadFile("i18n-runtime.mjs"); err == nil {
				return data, "application/javascript; charset=utf-8", 200
			}
		}
		if mime != "" {
			if data, err := assets.FS.ReadFile(name); err == nil {
				return data, mime, 200
			}
		}
	}
	return []byte("Blocked"), "text/plain", 403
}

func (c *captureSurface) place(s *webviewhost.Surface) {
	s.SetPlacing(true)
	defer s.SetPlacing(false)
	b := c.frame.bounds
	hwnd := s.HWND()
	if !s.Initialized() {
		// Square corners and no animated transition on the full-screen mask.
		const transitionsForcedDisabled, cornerPreference = 3, 33
		set := webviewhost.DwmDLL.NewProc("DwmSetWindowAttribute")
		enabled := uint32(1)
		set.Call(hwnd, transitionsForcedDisabled, uintptr(unsafe.Pointer(&enabled)), 4)
		set.Call(hwnd, cornerPreference, uintptr(unsafe.Pointer(&enabled)), 4)
	}
	webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, webviewhost.HwndTopmost, uintptr(b.Min.X), uintptr(b.Min.Y), uintptr(b.Dx()), uintptr(b.Dy()), webviewhost.SwpNoActivate)
}

func (c *captureSurface) show(s *webviewhost.Surface, initial bool) {
	if c.closed || s.Closing() {
		return
	}
	c.hidden = false
	hwnd := s.HWND()
	webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 5)
	if c.closed || c.hidden || c.startupFocus.pending {
		return // ShowWindow can synchronously dispatch a deactivation.
	}
	webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(hwnd)
	if c.closed || c.hidden || c.startupFocus.pending {
		return
	}
	check := initial && c.mode == "screen"
	if !check || captureForeground() == hwnd {
		_ = s.Controller().Call(webviewhost.Wv2ControllerMoveFocus, 0)
	}
	if check {
		c.startupFocus.initial = c.focusTarget(hwnd)
		c.scheduleFocusCheck(s)
	}
}

func (c *captureSurface) finish(action string) {
	if c.closed || c.id == "" {
		return
	}
	c.closed = true
	if c.record != nil {
		c.record.Cancel()
	}
	c.frame.pixels = nil
	c.stream = Stream{}
	c.events <- captureEvent{id: c.id, action: action}
}

func (c *captureSurface) cancel() { c.cancelFor("cancel") }

func (c *captureSurface) cancelFor(reason string) {
	if !c.closed {
		c.startupFocus.exit = reason
		c.finish("cancel")
	}
}

func (c *captureSurface) windowEvent(s *webviewhost.Surface, hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	if c.record != nil && c.record.WindowEvent(s, c, hwnd, msg, w, l) {
		return 0
	}
	switch msg {
	case webviewhost.WmSize:
		if s.Controller() != nil {
			var r webviewhost.NativeRect
			webviewhost.User32DLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&r)))
			_ = s.Controller().Call(webviewhost.Wv2ControllerPutBounds, uintptr(unsafe.Pointer(&r)))
		}
	case webviewhost.WmSetFocus:
		if s.Controller() != nil {
			_ = s.Controller().Call(webviewhost.Wv2ControllerMoveFocus, 0)
		}
	case webviewhost.WmActivateApp: // Focus changes within the editor don't count.
		if w == 0 && s.PageInitialized() && !c.hidden && !s.Closing() {
			c.deactivate(s, l)
		}
	case webviewhost.WmDisplayChange:
		c.cancelFor("display_change")
	case webviewhost.WmDPIChanged: // During initial placement is expected.
		if s.Initialized() && !s.Placing() {
			c.cancelFor("dpi_change")
		}
	case webviewhost.WmWTSSessionChange:
		if w == 7 || w == 4 || w == 2 || w == 6 {
			// Losing foreground can queue a cancel before the lock arrives.
			// Lock applies to the window even when the edit is already over.
			if !s.Closing() {
				c.startupFocus.exit = "lock"
				if c.record != nil {
					c.record.Cancel()
				}
				c.closed, c.hidden = true, true
				c.frame.pixels, c.stream = nil, Stream{}
				webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 0)
				c.events <- captureEvent{source: s, action: "lock"}
			}
		}
	default:
		return webviewhost.DefaultWindowEvent(hwnd, msg, w, l)
	}
	return 0
}

type capturePageMessage struct {
	recording.Options
	Edge       int    `json:"edge"`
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

func (c *captureSurface) message(s *webviewhost.Surface, raw string) {
	var m capturePageMessage
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if c.closed || decoder.Decode(&m) != nil || decoder.Decode(new(any)) != io.EOF || m.Version != 1 {
		return
	}
	if m.Generation != s.Epoch() || s.Closing() {
		return
	}
	if m.Kind == "ready" && !s.DocumentReady() {
		c.shared = m.Shared
		s.SetDocumentReady(true)
		if c.id == "" {
			s.Suspend(nil)
			close(c.standby)
		} else {
			c.startFrame(s)
		}
		return
	}
	if c.id == "" || !s.DocumentReady() {
		return
	}
	switch m.Kind {
	case "initialized":
		if s.PageInitialized() || c.activationRequested {
			return
		}
		c.frame.pixels = nil
		c.frame.windows = nil
		if c.mode != "screen" {
			c.startEditor(s)
			return
		}
		// Stay hidden until the node renews foreground permission. Keep
		// pumping the window thread so cancellation and lock still work.
		if c.checkSource() {
			c.activationRequested = true
			c.events <- captureEvent{id: c.id, action: "prepared"}
		}
	case "failed":
		c.finish("error")
	case "cancel":
		if c.record == nil || c.record.Phase() != "sending" {
			c.cancel()
		}
	case "record":
		if s.PageInitialized() && !c.busy && c.stream.total == 0 && (c.mode == "screen" || c.mode == "chat") {
			c.recordCommand(s, m)
		}
	case "output":
		if s.PageInitialized() && !c.busy && c.record == nil && m.Sequence == c.seq+1 {
			c.output(s, m)
		}
	}
}

func (c *captureSurface) loadDevices(s *webviewhost.Surface) {
	if c.loadingDevices || c.ctx == nil {
		return
	}
	if c.devices.Systems != nil || c.devices.Mics != nil {
		recording.ReplyDevices(s, c, c.devices)
		return
	}
	c.loadingDevices = true
	go func() {
		result := recording.EnumerateDevices()
		_ = s.Dispatch(c.ctx, func() {
			if s.Role() != c || c.closed || c.ctx.Err() != nil {
				return
			}
			c.loadingDevices = false
			c.devices = result
			if c.record == nil {
				recording.ReplyDevices(s, c, c.devices)
			}
		})
	}()
}

func (c *captureSurface) startRecording(s *webviewhost.Surface, m capturePageMessage) {
	plan, code := recording.PlanRecording(c.frame.recordingFrame(), c.devices, m.X, m.Y, m.Options)
	if code != "" {
		recording.ReplyError(s, c, code)
		return
	}
	if c.ctx == nil || c.ctx.Err() != nil || c.hidden || captureForeground() != s.HWND() {
		recording.ReplyError(s, c, "unavailable")
		return
	}
	r := recording.NewSession(c.ctx, plan)
	c.record = r
	c.stopFocusCheck(s)
	c.startupFocus.armed, c.startupFocus.pending = false, false
	if !r.PrepareWindow(s) {
		r.Reset(s, c, "exclude")
		return
	}
	c.events <- captureEvent{id: c.id, action: "recording"}
	r.Reply(s, c, "starting", "")
}

func (c *captureSurface) recordCommand(s *webviewhost.Surface, m capturePageMessage) {
	if c.record == nil {
		switch m.Action {
		case "devices":
			c.loadDevices(s)
		case "start":
			c.startRecording(s, m)
		}
		return
	}
	c.record.Command(s, c, m.Action, m.Edge)
}

// A failed transfer can use the original in-memory image. Never sample the
// desktop again to retry delivery, and keep viewer input on the PNG path.
func (c *captureSurface) startFrame(s *webviewhost.Surface) {
	// Resume rendering behind the hidden HWND. Revealing the window before
	// the new document paints can expose the previous edit's last frame.
	if err := s.Controller().Call(webviewhost.Wv2ControllerPutIsVisible, 1); err != nil {
		c.finish("error")
		return
	}
	if c.shared && c.frame.mime == "image/bmp" && c.sendSharedFrame(s) == nil {
		return
	}
	if err := s.PostJSON(c.frameInit(s)); err != nil {
		c.finish("error")
	}
}

func (c *captureSurface) output(s *webviewhost.Surface, m capturePageMessage) {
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
	if !c.stream.Accept(m.Action, m.Offset, m.Total, m.Data, time.Now()) {
		c.finish("error")
		return
	}
	if err := s.PostJSON(map[string]any{"kind": "ack", "generation": s.Epoch(), "offset": len(c.stream.data), "sequence": m.Sequence}); err != nil {
		c.finish("error")
		return
	}
	if len(c.stream.data) != m.Total {
		return
	}
	data := c.stream.data
	c.stream = Stream{}
	c.seq = m.Sequence
	c.busy = true
	c.stopFocusCheck(s)
	c.startupFocus.armed, c.startupFocus.pending = false, false
	if m.Action == "choose" || m.Action == "save" {
		c.hidden = true
		webviewhost.AllowForegroundTransfer()
		webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 0)
	}
	point := c.frame.bounds.Min.Add(image.Pt(m.X, m.Y))
	if c.mode == "edit" || !point.In(c.frame.bounds) {
		point = c.frame.bounds.Min.Add(image.Pt(c.frame.bounds.Dx()/2, c.frame.bounds.Dy()/2))
	}
	c.events <- captureEvent{id: c.id, action: m.Action, png: data, point: point}
}

func (c *captureSurface) retry(s *webviewhost.Surface, code string) {
	if !c.busy || s.Closing() || c.closed {
		return
	}
	c.busy = false
	if c.hidden {
		c.show(s, false)
	}
	if s.PostJSON(map[string]any{"kind": "result", "generation": s.Epoch(), "sequence": c.seq, "code": code}) != nil {
		c.finish("error")
	}
}
