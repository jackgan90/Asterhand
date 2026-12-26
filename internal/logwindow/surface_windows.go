//go:build windows

package logwindow

import (
	"encoding/json"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

type logSurface struct {
	id         string
	runID      string
	session    string
	anchor     *hostipc.WindowAnchor
	shown      chan error
	hidden     func()
	visible    atomic.Bool
	failed     atomic.Bool
	positioned bool
	started    time.Time
	send       func(hostipc.Message) error
	routes     *sync.Map
	routeValue any
	inFlight   atomic.Int32
}

// webviewhost.SurfaceRole & extension interfaces.
func (l *logSurface) TitleKey() string { return "brand.log_window_title" }
func (l *logSurface) PageURL(*webviewhost.Surface) string {
	return webviewhost.SurfaceOrigin + "/quick-input/command-log.html"
}
func (l *logSurface) ProfileDir(s *webviewhost.Surface) string { return l.logProfileDirectory(s) }
func (l *logSurface) WindowStyles() (uintptr, uintptr) {
	return webviewhost.WsOverlappedWindow, webviewhost.WsExAppWindow
}
func (l *logSurface) UseNativeFrame() bool              { return false }
func (l *logSurface) TransparentBackground() bool       { return false }
func (l *logSurface) KeepControllerVisibleOnInit() bool { return true }
func (l *logSurface) Aborted() bool                     { return l.failed.Load() }
func (l *logSurface) OnInitStage(_ *webviewhost.Surface, stage string) {
	l.logProgress(stage, "")
}
func (l *logSurface) OnInitFailure(s *webviewhost.Surface, _ error) bool {
	l.showLogFailure(s)
	return true
}
func (l *logSurface) CleanupProfile(s *webviewhost.Surface) { l.cleanupLogProfile(s) }
func (l *logSurface) OnWindowCreated(s *webviewhost.Surface) {
	l.positionLogWindow(s, l.anchor)
}
func (l *logSurface) OnWindowReady(s *webviewhost.Surface) {
	err := l.showLogWindow(s, l.anchor)
	webviewhost.User32DLL.NewProc("UpdateWindow").Call(s.HWND())
	if l.shown != nil {
		l.shown <- err
	}
}
func (l *logSurface) OnClose(s *webviewhost.Surface) {
	s.Hide(false)
	l.visible.Store(false)
	if l.hidden != nil {
		l.hidden()
	}
}
func (l *logSurface) CanSuspend(*webviewhost.Surface) bool { return true }
func (l *logSurface) SkipSuspendOnHide(s *webviewhost.Surface) bool {
	return !s.PageInitialized()
}
func (l *logSurface) OnThemeUpdated(s *webviewhost.Surface, _ string)  { l.invalidateLogShell(s) }
func (l *logSurface) OnLocaleUpdated(s *webviewhost.Surface, _ string) { l.invalidateLogShell(s) }
func (l *logSurface) HandleMessage(s *webviewhost.Surface, raw string) { l.logBridgeMessage(s, raw) }
func (l *logSurface) HandleWindowEvent(s *webviewhost.Surface, hwnd uintptr, msg uint32, w, lParam uintptr) uintptr {
	return l.logWindowEvent(s, hwnd, msg, w, lParam)
}

type logBridgeMsg struct {
	Version int                   `json:"version"`
	Kind    string                `json:"kind"`
	Epoch   string                `json:"generation"`
	ID      string                `json:"id"`
	Command *commandswire.Request `json:"command,omitempty"`
}

func decodeLogBridgeMessage(raw string) (logBridgeMsg, error) {
	var m logBridgeMsg
	if len(raw) > 128*1024 || !utf8.ValidString(raw) || !hostipc.PairedSurrogates(raw) {
		return m, i18n.Err("err.quickinput.bridge_size_unicode")
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return m, err
	}
	if d.Decode(new(any)) != io.EOF || m.Version != 1 {
		return m, i18n.Err("err.quickinput.bridge_schema")
	}
	if m.Command != nil && m.Kind != "command" {
		return m, i18n.Err("err.quickinput.bridge_cmd_fields")
	}
	return m, nil
}

func (l *logSurface) logBridgeMessage(s *webviewhost.Surface, raw string) {
	if l.failed.Load() {
		return
	}
	m, err := decodeLogBridgeMessage(raw)
	if err != nil {
		return
	}
	if m.Kind == "ready" && !s.DocumentReady() {
		s.SetDocumentReady(true)
		l.logProgress("page_ready", "")
		if err = s.PostJSON(map[string]any{
			"kind": "init", "generation": s.Epoch(), "command_id": l.id,
			"run_id": l.runID, "theme": s.Theme(), "locale": s.Locale(),
		}); err != nil {
			s.SignalReady(err)
		}
		return
	}
	if m.Epoch != s.Epoch() || !s.DocumentReady() {
		return
	}
	switch m.Kind {
	case "initialized":
		if !s.PageInitialized() {
			s.SetPageInitialized(true)
			l.logProgress("page_initialized", "")
			s.SignalReady(nil)
			if l.visible.Load() {
				s.ShowContent(true)
			} else {
				s.Suspend(nil)
			}
		}
	case "command":
		if !commandswire.ValidID(m.ID) || m.Command == nil || m.Command.Validate() != nil || m.Command.ID != l.id {
			return
		}
		if m.Command.Action != "runs" && m.Command.Action != "stop_all" && m.Command.Action != "status" && m.Command.Action != "read_log" && m.Command.Action != "tail_log" && m.Command.Action != "stop" {
			return
		}
		if l.inFlight.Add(1) > 4 {
			l.inFlight.Add(-1)
			return
		}
		routeVal := l.routeValue
		if routeVal == nil {
			routeVal = s
		}
		if _, loaded := l.routes.LoadOrStore(m.ID, routeVal); loaded {
			l.inFlight.Add(-1)
			return
		}
		if err = l.send(hostipc.Message{Kind: hostipc.CommandCall, Epoch: 1, CommandID: m.ID, Command: m.Command}); err != nil {
			l.routes.Delete(m.ID)
			l.inFlight.Add(-1)
		}
	}
}

func (l *logSurface) showLogWindow(s *webviewhost.Surface, anchor *hostipc.WindowAnchor) error {
	if s.Closing() {
		return i18n.Err("err.quickinput.window_closed")
	}
	maximize := l.positionLogWindow(s, anchor)
	if s.PageInitialized() && !l.failed.Load() {
		s.ShowContent(true)
	}
	hwnd := s.HWND()
	mode := uintptr(5)
	if minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(hwnd); minimized != 0 {
		mode = 9
	}
	if maximize {
		mode = 3
	}
	webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, mode)
	s.ActivateForeground()
	visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
	l.visible.Store(visible != 0)
	if visible == 0 {
		return i18n.Err("err.localcmd.log_window_failed")
	}
	l.invalidateLogShell(s)
	return nil
}

func (l *logSurface) logProgress(stage, code string) {
	if l == nil || l.send == nil {
		return
	}
	elapsed := int64(0)
	if !l.started.IsZero() {
		elapsed = min(3600000, max(0, time.Since(l.started).Milliseconds()))
	}
	_ = l.send(hostipc.Message{
		Kind:     hostipc.LogProgress,
		LogEvent: &hostipc.LogWindowEvent{ID: l.id, Stage: stage, ElapsedMS: elapsed, Code: code},
	})
}

func (l *logSurface) logWindowEvent(s *webviewhost.Surface, hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case webviewhost.WmPaint:
		if !s.PageInitialized() || l.failed.Load() {
			l.paintLogShell(s, hwnd)
			return 0
		}
		return webviewhost.DefaultWindowEvent(hwnd, message, wParam, lParam)
	case webviewhost.WmEraseBkgnd:
		if !s.PageInitialized() || l.failed.Load() {
			return 1
		}
		return webviewhost.DefaultWindowEvent(hwnd, message, wParam, lParam)
	case webviewhost.WmSize:
		if s.Controller() == nil || s.Closing() || l.failed.Load() {
			return 0
		}
		if wParam == webviewhost.SizeMinimized {
			s.ShowContent(false)
			return 0
		}
		var rect webviewhost.NativeRect
		webviewhost.User32DLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
		_ = s.Controller().Call(webviewhost.Wv2ControllerPutBounds, uintptr(unsafe.Pointer(&rect)))
		if visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd); visible != 0 {
			s.ShowContent(true)
		}
	case webviewhost.WmSetFocus:
		if s.Controller() != nil && s.ContentVisible() && !s.Closing() {
			_ = s.Controller().Call(webviewhost.Wv2ControllerMoveFocus, 0)
		}
	case webviewhost.WmDPIChanged:
		if lParam != 0 && !s.Placing() {
			var rect *webviewhost.NativeRect
			*(*uintptr)(unsafe.Pointer(&rect)) = lParam
			webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(rect.Left), uintptr(rect.Top), uintptr(rect.Right-rect.Left), uintptr(rect.Bottom-rect.Top), webviewhost.SwpNoActivate|webviewhost.SwpNoZOrder)
		}
		s.SetWindowIcons()
	default:
		return webviewhost.DefaultWindowEvent(hwnd, message, wParam, lParam)
	}
	return 0
}
