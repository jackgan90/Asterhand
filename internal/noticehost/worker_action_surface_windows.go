//go:build windows

package noticehost

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/inputassets"
	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

const (
	workerActionMinHeight     int32 = 44
	workerActionMaxHeight     int32 = 520
	workerActionInitialHeight int32 = 280
	workerActionWidth         int32 = 420
	workerActionGap           int32 = 12
)

type workerActionSurface struct {
	desktop *notificationDesktop
	items   []notifwire.WorkerInteraction
	target  webviewhost.NativeRect
	dpi     uint32
	layout  uint64
	paused  bool
	waiting bool
	shown   bool
}

// webviewhost.SurfaceRole & extension interfaces.
func (a *workerActionSurface) TitleKey() string { return "brand.worker_action_window_title" }
func (a *workerActionSurface) PageURL(*webviewhost.Surface) string {
	return inputassets.SurfaceOrigin + "/quick-input/worker-action.html"
}
func (*workerActionSurface) ContentSecurityPolicy() string { return inputassets.InputCSP }
func (*workerActionSurface) ServeResource(_ *webviewhost.Surface, method, uri string) ([]byte, string, int) {
	return inputassets.InputResource(method, uri)
}
func (a *workerActionSurface) ProfileDir(s *webviewhost.Surface) string {
	return filepath.Join(s.Home(), "notification-profile")
}
func (a *workerActionSurface) WindowStyles() (uintptr, uintptr) {
	// Interactive popup: topmost & toolwindow & layered, without permanent
	// WS_EX_NOACTIVATE so clicking the text box allows keyboard/IME input.
	// Reveal still uses SWP_NOACTIVATE so appearing never steals focus.
	return webviewhost.WsPopup, webviewhost.WsExToolWindow | webviewhost.WsExLayered | webviewhost.WsExTopmost
}
func (a *workerActionSurface) UseNativeFrame() bool        { return true }
func (a *workerActionSurface) TransparentBackground() bool { return true }
func (a *workerActionSurface) OnWindowCreated(s *webviewhost.Surface) {
	webviewhost.User32DLL.NewProc("SetLayeredWindowAttributes").Call(s.HWND(), 0, 0, webviewhost.LwaAlpha)
}
func (a *workerActionSurface) OnWindowReady(*webviewhost.Surface) {}
func (a *workerActionSurface) HandleMessage(s *webviewhost.Surface, raw string) {
	a.bridgeMessage(s, raw)
}
func (a *workerActionSurface) HandleWindowEvent(s *webviewhost.Surface, hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	return s.PopupWindowEvent(hwnd, message, wParam, lParam, a.desktop, true)
}

func (a *workerActionSurface) bridgeMessage(s *webviewhost.Surface, raw string) {
	var m struct {
		Version   int                 `json:"version"`
		Kind      string              `json:"kind"`
		Epoch     string              `json:"generation"`
		Layout    uint64              `json:"layout,omitempty"`
		Height    int32               `json:"height,omitempty"`
		RequestID string              `json:"request_id,omitempty"`
		Decision  string              `json:"decision,omitempty"`
		Text      string              `json:"text,omitempty"`
		Answers   map[string][]string `json:"answers,omitempty"`
	}
	d := json.NewDecoder(bytes.NewBufferString(raw))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || d.Decode(new(any)) != io.EOF || m.Version != 1 {
		return
	}
	if m.Kind == "ready" && !s.DocumentReady() {
		s.SetDocumentReady(true)
		if err := s.PostJSON(map[string]any{"kind": "init", "generation": s.Epoch(), "theme": s.Theme(), "locale": s.Locale()}); err != nil {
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
			s.Suspend(func() { s.SignalReady(nil) })
		}
	case "rendered":
		if a.paused || len(a.items) == 0 {
			return
		}
		h := m.Height
		if h < workerActionMinHeight {
			h = workerActionMinHeight
		}
		if h > workerActionMaxHeight {
			h = workerActionMaxHeight
		}
		if !a.desktop.actionMeasured(h) {
			return
		}
		if a.waiting {
			a.waiting = false
			a.revealWorkerAction(s)
		} else if a.shown {
			_ = s.PostJSON(map[string]any{"kind": "resized", "layout": a.layout, "height": h})
		}
	case "decide":
		if m.RequestID == "" || !a.shown || a.paused {
			return
		}
		a.desktop.emit(notifwire.Event{
			Kind: "worker_action",
			WorkerAction: &notifwire.WorkerActionEvent{
				RequestID: m.RequestID,
				Decision:  m.Decision,
				Text:      m.Text,
				Answers:   m.Answers,
			},
		})
	}
}

func (a *workerActionSurface) applyWorkerActions(s *webviewhost.Surface, items []notifwire.WorkerInteraction, bounds webviewhost.NativeRect, paused bool) {
	a.items = items
	a.paused = paused
	moved := a.target != bounds
	a.target = bounds
	if len(items) == 0 || paused {
		a.hideWorkerAction(s)
		return
	}
	s.ApplyFrameColor()
	s.Resume()
	a.layout++
	if !a.shown || moved {
		if !a.positionWorkerAction(s) {
			return
		}
	}
	_ = s.PostJSON(map[string]any{
		"kind":   "worker_actions",
		"items":  items,
		"layout": a.layout,
		"theme":  s.Theme(),
		"locale": s.Locale(),
	})
	if !a.shown {
		a.waiting = true
		_ = s.Controller().Call(webviewhost.Wv2ControllerPutIsVisible, 1)
	}
}

func (a *workerActionSurface) revealWorkerAction(s *webviewhost.Surface) {
	if a.paused || len(a.items) == 0 {
		a.hideWorkerAction(s)
		return
	}
	if !a.positionWorkerAction(s) {
		return
	}
	s.ShowContent(true)
	if err := webviewhost.ShowNotificationWindow(s.HWND()); err != nil {
		a.failWorkerAction(s, err)
		return
	}
	a.shown = true
}

func (a *workerActionSurface) positionWorkerAction(s *webviewhost.Surface) bool {
	return s.PositionLayeredPopup(a.target, 255, func(err error) { a.failWorkerAction(s, err) })
}

func (a *workerActionSurface) failWorkerAction(s *webviewhost.Surface, err error) {
	a.hideWorkerAction(s)
	a.desktop.peer.Fail(err)
}

func (a *workerActionSurface) hideWorkerAction(s *webviewhost.Surface) {
	a.shown = false
	a.waiting = false
	s.Hide(false)
}
