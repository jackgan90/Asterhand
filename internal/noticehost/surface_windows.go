//go:build windows

package noticehost

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"path/filepath"
	"time"

	"github.com/jackgan90/Asterhand/internal/inputassets"
	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

type notificationSurface struct {
	desktop                         *notificationDesktop
	slot                            int
	card                            notifwire.Card
	target, current, from           webviewhost.NativeRect
	alpha, fromAlpha, targetAlpha   float64
	animation                       time.Time
	duration                        time.Duration
	paused, reduced, waiting, shown bool
	revealAfter                     time.Time
	dpi                             uint32
	layout                          uint64
}

// webviewhost.SurfaceRole & extension interfaces.
func (n *notificationSurface) TitleKey() string { return "brand.notification_window_title" }
func (n *notificationSurface) PageURL(*webviewhost.Surface) string {
	return inputassets.SurfaceOrigin + "/quick-input/notification.html"
}
func (*notificationSurface) ContentSecurityPolicy() string { return inputassets.InputCSP }
func (*notificationSurface) ServeResource(_ *webviewhost.Surface, method, uri string) ([]byte, string, int) {
	return inputassets.InputResource(method, uri)
}
func (n *notificationSurface) ProfileDir(s *webviewhost.Surface) string {
	return filepath.Join(s.Home(), "notification-profile")
}
func (n *notificationSurface) WindowStyles() (uintptr, uintptr) {
	return webviewhost.WsPopup, webviewhost.WsExNoActivate | webviewhost.WsExToolWindow | webviewhost.WsExLayered | webviewhost.WsExTopmost
}
func (n *notificationSurface) UseNativeFrame() bool        { return true }
func (n *notificationSurface) TransparentBackground() bool { return true }
func (n *notificationSurface) OnWindowCreated(s *webviewhost.Surface) {
	webviewhost.User32DLL.NewProc("SetLayeredWindowAttributes").Call(s.HWND(), 0, 0, webviewhost.LwaAlpha)
}
func (n *notificationSurface) OnWindowReady(*webviewhost.Surface) {}
func (n *notificationSurface) HandleMessage(s *webviewhost.Surface, raw string) {
	n.bridgeMessage(s, raw)
}
func (n *notificationSurface) OnClose(*webviewhost.Surface) { n.emit("dismiss") }
func (n *notificationSurface) OnTimer(s *webviewhost.Surface, id uintptr) {
	if id == webviewhost.TimerNotificationAnimate {
		n.animateNotification(s)
	} else if id == webviewhost.TimerNotificationReveal {
		n.revealNotification(s)
	}
}
func (n *notificationSurface) HandleWindowEvent(s *webviewhost.Surface, hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	return s.PopupWindowEvent(hwnd, message, wParam, lParam, n.desktop, false)
}

func (n *notificationSurface) emit(kind string) {
	if n.card.ID != 0 {
		n.desktop.emit(notifwire.Event{Kind: kind, ID: n.card.ID})
	}
}

func (n *notificationSurface) bridgeMessage(s *webviewhost.Surface, raw string) {
	var m struct {
		Version int    `json:"version"`
		Kind    string `json:"kind"`
		Epoch   string `json:"generation"`
		ID      uint64 `json:"id,omitempty"`
		Paused  bool   `json:"paused,omitempty"`
		Layout  uint64 `json:"layout,omitempty"`
		Height  int32  `json:"height,omitempty"`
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
		if m.ID != n.card.ID || m.Layout != n.layout || n.paused ||
			m.Height < notificationMinHeight || m.Height > notificationMaxHeight {
			return
		}
		if !n.desktop.measured(n.slot, m.ID, m.Height) {
			return
		}
		if n.waiting {
			n.waiting = false
			n.revealNotification(s)
		}
	case "hover":
		if m.ID == n.card.ID {
			n.desktop.setHover(n.slot, m.Paused)
		}
	case "activate", "dismiss":
		if m.ID == n.card.ID && n.shown && !n.paused {
			if m.Kind == "activate" {
				webviewhost.AllowForegroundTransfer()
			}
			n.emit(m.Kind)
		}
	}
}

func (n *notificationSurface) applyNotification(s *webviewhost.Surface, card notifwire.Card, bounds webviewhost.NativeRect, paused, reduced bool) {
	previous := n.card
	n.card, n.paused, n.reduced = card, paused, reduced
	moved := n.target != bounds
	n.target = bounds
	s.ApplyFrameColor()
	s.Resume()
	n.layout++
	if !n.shown && !paused {
		// Measure using the destination width/DPI while the native window is hidden.
		n.current, n.alpha = bounds, 0
		if !n.positionNotification(s) {
			return
		}
	}
	_ = s.PostJSON(map[string]any{"kind": "notification", "card": card, "layout": n.layout, "theme": s.Theme(), "locale": s.Locale()})
	if paused {
		n.hideNotification(s)
		return
	}
	if previous.ID != card.ID || !n.shown {
		n.waiting = true
		// Resume controller rendering while the native window remains hidden.
		_ = s.Controller().Call(webviewhost.Wv2ControllerPutIsVisible, 1)
		return
	}
	if card.Phase == "exiting" {
		if previous.Phase != "exiting" {
			n.startNotificationAnimation(s, 0, 180*time.Millisecond)
		} else if moved {
			// Reposition from the current frame without reversing or extending exit.
			n.startNotificationAnimation(s, 0, max(0, n.duration-time.Since(n.animation)))
		}
	} else if moved {
		n.startNotificationAnimation(s, 255, 200*time.Millisecond)
	}
}

func (n *notificationSurface) revealNotification(s *webviewhost.Surface) {
	if n.paused || s.Closing() {
		return
	}
	if n.waiting {
		// An older delay must not reveal a newer frame before its measurement.
		webviewhost.User32DLL.NewProc("KillTimer").Call(s.HWND(), webviewhost.TimerNotificationReveal)
		return
	}
	if time.Now().Before(n.revealAfter) {
		webviewhost.User32DLL.NewProc("SetTimer").Call(s.HWND(), webviewhost.TimerNotificationReveal, 15, 0)
		return
	}
	webviewhost.User32DLL.NewProc("KillTimer").Call(s.HWND(), webviewhost.TimerNotificationReveal)
	if n.card.Phase == "exiting" {
		n.hideNotification(s)
		n.emit("exited")
		return
	}
	entering := n.card.Phase == "entering"
	n.current, n.alpha = n.target, 255
	if entering {
		if !n.reduced {
			offset := webviewhost.Scaled(24, max(webviewhost.BaseDPI, n.dpi))
			n.current.Left += offset
			n.current.Right += offset
		}
		n.alpha = 0
	}
	if !n.positionNotification(s) {
		return
	}
	s.ShowContent(true)
	if err := webviewhost.ShowNotificationWindow(s.HWND()); err != nil {
		n.failNotification(s, err)
		return
	}
	n.shown = true
	if entering {
		n.startNotificationAnimation(s, 255, 240*time.Millisecond)
	}
}

func (n *notificationSurface) startNotificationAnimation(s *webviewhost.Surface, alpha float64, duration time.Duration) {
	n.from, n.fromAlpha, n.targetAlpha = n.current, n.alpha, alpha
	n.animation, n.duration = time.Now(), duration
	if n.reduced {
		n.duration = 0
	}
	webviewhost.User32DLL.NewProc("SetTimer").Call(s.HWND(), webviewhost.TimerNotificationAnimate, 15, 0)
	n.animateNotification(s)
}

func (n *notificationSurface) animateNotification(s *webviewhost.Surface) {
	if n.paused || s.Closing() {
		webviewhost.User32DLL.NewProc("KillTimer").Call(s.HWND(), webviewhost.TimerNotificationAnimate)
		return
	}
	t := 1.0
	if n.duration > 0 {
		t = min(1, float64(time.Since(n.animation))/float64(n.duration))
	}
	ease := 1 - math.Pow(1-t, 3)
	target := n.target
	if n.targetAlpha == 0 && !n.reduced {
		offset := webviewhost.Scaled(16, max(webviewhost.BaseDPI, n.dpi))
		target.Left += offset
		target.Right += offset
	}
	interpolate := func(a, b int32) int32 { return a + int32(math.Round(float64(b-a)*ease)) }
	n.current = webviewhost.NativeRect{
		Left:   interpolate(n.from.Left, target.Left),
		Top:    interpolate(n.from.Top, target.Top),
		Right:  interpolate(n.from.Right, target.Right),
		Bottom: interpolate(n.from.Bottom, target.Bottom),
	}
	n.alpha = n.fromAlpha + (n.targetAlpha-n.fromAlpha)*ease
	if !n.positionNotification(s) || t < 1 {
		return
	}
	webviewhost.User32DLL.NewProc("KillTimer").Call(s.HWND(), webviewhost.TimerNotificationAnimate)
	if n.targetAlpha == 0 {
		n.hideNotification(s)
		n.emit("exited")
	} else if n.card.Phase == "entering" {
		if err := webviewhost.CheckNotificationWindow(s.HWND()); err != nil {
			n.failNotification(s, err)
			return
		}
		n.emit("entered")
	}
}

func (n *notificationSurface) positionNotification(s *webviewhost.Surface) bool {
	return s.PositionLayeredPopup(n.current, byte(math.Round(n.alpha)), func(err error) { n.failNotification(s, err) })
}

func (n *notificationSurface) failNotification(s *webviewhost.Surface, err error) {
	n.hideNotification(s)
	n.desktop.peer.Fail(err)
}

func (n *notificationSurface) hideNotification(s *webviewhost.Surface) {
	n.shown = false
	webviewhost.User32DLL.NewProc("KillTimer").Call(s.HWND(), webviewhost.TimerNotificationAnimate)
	webviewhost.User32DLL.NewProc("KillTimer").Call(s.HWND(), webviewhost.TimerNotificationReveal)
	s.Hide(false)
}
