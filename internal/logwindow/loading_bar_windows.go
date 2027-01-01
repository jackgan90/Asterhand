//go:build windows

package logwindow

import (
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

const (
	logTitlebarHeight = 36
	loadingHTCaption  = 2
	wmMouseLeave      = 0x02a3
	wmShowWindow      = 0x0018
	wmCancelMode      = 0x001f
)

// Painting and hit testing share the same client coordinates and DIP sizes as
// the compact title bar in desktop-chrome.css. The frame tests resize edges first.
type loadingLayout struct {
	client, header, button webviewhost.NativeRect
	dpi                    uint32
}

func newLoadingLayout(client webviewhost.NativeRect, dpi uint32) loadingLayout {
	if dpi == 0 {
		dpi = webviewhost.BaseDPI
	}
	header := client
	header.Bottom = min(client.Bottom, header.Top+webviewhost.Scaled(logTitlebarHeight, dpi))
	button := header
	button.Left = max(header.Left, header.Right-webviewhost.Scaled(46, dpi))
	return loadingLayout{client, header, button, dpi}
}

func loadingGeometry(hwnd uintptr) loadingLayout {
	var client webviewhost.NativeRect
	webviewhost.User32DLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&client)))
	dpi, _, _ := webviewhost.User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
	return newLoadingLayout(client, uint32(dpi))
}

func inside(r webviewhost.NativeRect, p webviewhost.NativePoint) bool {
	return p.X >= r.Left && p.X < r.Right && p.Y >= r.Top && p.Y < r.Bottom
}

func (g loadingLayout) hit(p webviewhost.NativePoint) uintptr {
	if inside(g.header, p) && !inside(g.button, p) {
		return loadingHTCaption
	}
	return webviewhost.HtClient
}

func (l *logSurface) loadingHit(s *webviewhost.Surface, p webviewhost.NativePoint) uintptr {
	return loadingGeometry(s.HWND()).hit(p)
}

type loadingBar struct {
	hover, pressed bool
}

func (bar *loadingBar) pointer(msg uint32, onButton bool) (handled, clicked bool) {
	switch msg {
	case webviewhost.WmMouseMove:
		bar.hover = onButton
		return onButton || bar.pressed, false
	case webviewhost.WmLButtonDown:
		if onButton {
			bar.hover, bar.pressed = true, true
			return true, false
		}
	case webviewhost.WmLButtonUp:
		if bar.pressed {
			*bar = loadingBar{}
			return true, onButton
		}
	case wmMouseLeave:
		bar.hover = false
	case wmCancelMode, webviewhost.WmCaptureChanged:
		*bar = loadingBar{}
	}
	return false, false
}

// Finish a captured click even when the WebView becomes ready between
// button-down and button-up. New gestures then belong to the WebView.
func (l *logSurface) loadingOwnsPointer(s *webviewhost.Surface) bool {
	return !s.PageInitialized() || l.failed.Load() || l.loading.pressed
}

func (l *logSurface) loadingEvent(s *webviewhost.Surface, hwnd uintptr, msg uint32, w, param uintptr) (uintptr, bool) {
	if !l.loadingOwnsPointer(s) {
		l.loading.hover = false
		return 0, false
	}
	var point webviewhost.NativePoint
	switch msg {
	case webviewhost.WmMouseMove, webviewhost.WmLButtonDown, webviewhost.WmLButtonUp:
		// Captured mouse coordinates can be negative outside the window.
		point = webviewhost.NativePoint{X: int32(int16(param)), Y: int32(int16(param >> 16))}
	case wmShowWindow:
		if w != 0 {
			return 0, false
		}
		msg = wmCancelMode
	case webviewhost.WmSize, webviewhost.WmDPIChanged:
		l.invalidateLogShell(s)
		return 0, false
	case wmMouseLeave, wmCancelMode, webviewhost.WmCaptureChanged:
	default:
		return 0, false
	}

	button := loadingGeometry(hwnd).button
	previous := l.loading
	handled, clicked := l.loading.pointer(msg, inside(button, point))
	if previous != l.loading {
		if l.loading.hover && !previous.hover {
			trackLoadingLeave(hwnd)
		}
		if l.loading.pressed && !previous.pressed {
			webviewhost.User32DLL.NewProc("SetCapture").Call(hwnd)
		} else if previous.pressed && !l.loading.pressed && msg != webviewhost.WmCaptureChanged {
			webviewhost.User32DLL.NewProc("ReleaseCapture").Call()
		}
		webviewhost.User32DLL.NewProc("InvalidateRect").Call(hwnd, uintptr(unsafe.Pointer(&button)), 0)
	}
	if clicked {
		s.WindowAction("close")
	}
	return 0, handled
}

func trackLoadingLeave(hwnd uintptr) {
	const tmeLeave = 2
	event := struct {
		size, flags uint32
		window      uintptr
		hoverTime   uint32
	}{flags: tmeLeave, window: hwnd}
	event.size = uint32(unsafe.Sizeof(event))
	webviewhost.User32DLL.NewProc("TrackMouseEvent").Call(uintptr(unsafe.Pointer(&event)))
}
