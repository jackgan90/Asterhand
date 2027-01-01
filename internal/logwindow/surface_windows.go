//go:build windows

package logwindow

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/inputassets"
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
	loading    loadingBar
	minimized  bool
	maximized  bool
	started    time.Time
	send       func(hostipc.Message) error
	routes     *sync.Map
	routeValue any
	inFlight   atomic.Int32
}

// webviewhost.SurfaceRole & extension interfaces.
func (l *logSurface) TitleKey() string { return "brand.log_window_title" }
func (l *logSurface) PageURL(*webviewhost.Surface) string {
	return inputassets.SurfaceOrigin + "/quick-input/command-log.html"
}
func (*logSurface) ContentSecurityPolicy() string { return inputassets.InputCSP }
func (*logSurface) ServeResource(_ *webviewhost.Surface, method, uri string) ([]byte, string, int) {
	return inputassets.InputResource(method, uri)
}
func (l *logSurface) ProfileDir(s *webviewhost.Surface) string { return l.logProfileDirectory(s) }
func (l *logSurface) WindowStyles() (uintptr, uintptr) {
	return webviewhost.WsOverlappedWindow, webviewhost.WsExAppWindow
}
func (*logSurface) UseNativeFrame() bool        { return true }
func (*logSurface) TransparentBackground() bool { return true }
func (*logSurface) FramelessWindow() webviewhost.FramelessConfig {
	return webviewhost.FramelessConfig{TitlebarHeight: logTitlebarHeight, MinWidth: 560, MinHeight: 360}
}
func (l *logSurface) NativeCaptionHit(s *webviewhost.Surface, p webviewhost.NativePoint) uintptr {
	return l.loadingHit(s, p)
}
func (l *logSurface) Aborted() bool { return l.failed.Load() }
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

func (l *logSurface) initMessage(s *webviewhost.Surface) logInit {
	return logInit{
		Kind: "init", Epoch: s.Epoch(), CommandID: l.id, RunID: l.runID,
		Theme: s.Theme(), Locale: s.Locale(), Platform: "windows",
		Chrome: logChrome{ControlsPosition: "right"}, WindowState: windowState(l.maximized),
	}
}

func (l *logSurface) logBridgeMessage(s *webviewhost.Surface, raw string) {
	if l.failed.Load() || s.Closing() {
		return
	}
	m, err := decodeLogBridgeMessage(raw)
	if err != nil {
		return
	}
	if m.Kind == "ready" && !s.DocumentReady() {
		s.SetDocumentReady(true)
		l.logProgress("page_ready", "")
		if err = s.PostJSON(l.initMessage(s)); err != nil {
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
			if l.visible.Load() && !l.minimized {
				s.ShowContent(true)
			} else {
				s.Suspend(nil)
			}
		}
	case "window_action":
		// WM_CLOSE follows the same hide/LRU path as Alt+F4. No window
		// operation takes a command slot or reaches the execution service.
		if s.PageInitialized() && l.visible.Load() {
			s.WindowAction(m.Action)
		}
	case "command":
		if !s.PageInitialized() || m.Command.Validate() != nil || m.Command.ID != l.id {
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
	if result, handled := l.loadingEvent(s, hwnd, message, wParam, lParam); handled {
		return result
	}
	if !s.PageInitialized() || l.failed.Load() {
		switch message {
		case webviewhost.WmPaint:
			l.paintLogShell(s, hwnd)
			return 0
		case webviewhost.WmEraseBkgnd:
			return 1
		}
	}
	if message == webviewhost.WmSize && !s.Closing() {
		l.resize(s, wParam)
		return 0
	}
	return webviewhost.DefaultWindowEvent(hwnd, message, wParam, lParam)
}

// The shared frame already adjusts controller bounds and DPI. Remember the
// restore mode across minimization, including a minimize before page init.
func (l *logSurface) resize(s *webviewhost.Surface, mode uintptr) {
	const sizeMaximized = 2
	l.minimized = mode == webviewhost.SizeMinimized
	shell := !s.PageInitialized() || l.failed.Load()
	if !l.minimized {
		if state := l.changeWindowState(mode == sizeMaximized); state != nil && s.DocumentReady() && !l.failed.Load() {
			_ = s.PostJSON(state)
		}
	}
	if !shell {
		visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND())
		s.ShowContent(!l.minimized && visible != 0)
	}
}

func (l *logSurface) changeWindowState(maximized bool) *logStateUpdate {
	if l.maximized == maximized {
		return nil
	}
	l.maximized = maximized
	return &logStateUpdate{Kind: "window_state", WindowState: windowState(maximized)}
}
