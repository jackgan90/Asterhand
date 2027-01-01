//go:build windows

package webviewhost

import "unsafe"

const (
	WmNCHitTest        = 0x0084
	WmNCLButtonDown    = 0x00a1
	HtClient           = 1
	HtMaxButton        = 9
	htLeft             = 10
	htRight            = 11
	htTop              = 12
	htTopLeft          = 13
	htTopRight         = 14
	htBottom           = 15
	htBottomLeft       = 16
	htBottomRight      = 17
	captionButtonWidth = 46 // DIP, matches desktop-chrome.css.
	resizeBorder       = 6
)

// NativeCaptionHandler supplies the hit target while a role paints its own
// native placeholder instead of the WebView. Resize edges retain priority.
type NativeCaptionHandler interface {
	NativeCaptionHit(s *Surface, point NativePoint) uintptr
}

// Frameless roles keep WS_OVERLAPPEDWINDOW for the native system menu,
// maximize/restore, interactive sizing and Snap. Only their client area changes.
func (s *Surface) framelessEvent(cfg FramelessConfig, hwnd uintptr, msg uint32, w, l uintptr) (uintptr, bool) {
	switch msg {
	case WmNCCalcSize:
		if l != 0 && maximized(hwnd) {
			// Both RECT and NCCALCSIZE_PARAMS start with the proposed outer
			// rect. Windows maximizes that rect beyond all four work-area edges.
			var rect *NativeRect
			*(*uintptr)(unsafe.Pointer(&rect)) = l
			monitor, _, _ := User32DLL.NewProc("MonitorFromRect").Call(l, 2)
			if m, ok := MonitorDetails(monitor); ok {
				*rect = maximizedClient(*rect, m.Work)
			}
		}
		return 0, true
	case WmNCActivate:
		if minimized, _, _ := User32DLL.NewProc("IsIconic").Call(hwnd); minimized == 0 {
			// DefWindowProc retains activation behavior but skips repainting
			// the standard frame during the first WebView2 frame.
			l = ^uintptr(0)
		}
		return DefaultWindowEvent(hwnd, msg, w, l), true
	case WmNCHitTest:
		p := messagePoint(l)
		User32DLL.NewProc("ScreenToClient").Call(hwnd, uintptr(unsafe.Pointer(&p)))
		hit := cfg.windowHit(hwnd, p)
		if hit == HtClient || hit == HtMaxButton {
			if bar, ok := s.role.(NativeCaptionHandler); ok && (!s.PageInitialized() || s.roleAborted()) {
				return bar.NativeCaptionHit(s, p), true
			}
		}
		return hit, true
	case WmNCLButtonDown, WmNCLButtonDblClk:
		if w == HtMaxButton {
			User32DLL.NewProc("SetCapture").Call(hwnd)
			s.maxButtonPressed = true
			return 0, true
		}
	case WmLButtonUp:
		if s.maxButtonPressed {
			s.maxButtonPressed = false
			User32DLL.NewProc("ReleaseCapture").Call()
			if cfg.windowHit(hwnd, messagePoint(l)) == HtMaxButton {
				s.WindowAction("maximize_toggle")
			}
			return 0, true
		}
	case WmCaptureChanged:
		s.maxButtonPressed = false
	case WmGetMinMaxInfo:
		if l != 0 {
			var info *struct{ Reserved, MaxSize, MaxPosition, MinTrack, MaxTrack NativePoint }
			*(*uintptr)(unsafe.Pointer(&info)) = l
			dpi := windowDPI(hwnd)
			info.MinTrack = NativePoint{Scaled(cfg.MinWidth, dpi), Scaled(cfg.MinHeight, dpi)}
		}
		return 0, true
	case WmDPIChanged:
		if l != 0 && !s.Placing() {
			var r *NativeRect
			*(*uintptr)(unsafe.Pointer(&r)) = l
			User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(r.Left), uintptr(r.Top),
				uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), SwpNoZOrder|SwpNoActivate)
			s.SetWindowIcons()
			s.layoutHitWindow()
		}
	case WmSize:
		if w != SizeMinimized && s.controller != nil && !s.closing {
			rect := clientBounds(hwnd)
			_ = s.controller.Call(Wv2ControllerPutBounds, uintptr(unsafe.Pointer(&rect)))
			s.layoutHitWindow()
		}
	case WmSetFocus:
		if s.controller != nil && s.contentVisible && !s.closing {
			_ = s.controller.Call(Wv2ControllerMoveFocus, 0)
		}
	}
	// Roles still observe size/DPI changes for placement and suspension.
	return 0, false
}

func maximizedClient(outer, work WindowBounds) WindowBounds {
	return WindowBounds{
		Left:   max(outer.Left, work.Left),
		Top:    max(outer.Top, work.Top),
		Right:  min(outer.Right, work.Right),
		Bottom: min(outer.Bottom, work.Bottom),
	}
}

func clientBounds(hwnd uintptr) NativeRect {
	var r NativeRect
	User32DLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func messagePoint(l uintptr) NativePoint {
	// Keep negative coordinates on monitors left of or above the primary.
	return NativePoint{int32(int16(l)), int32(int16(l >> 16))}
}

func windowDPI(hwnd uintptr) uint32 {
	dpi, _, _ := User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
	return uint32(dpi)
}

func maximized(hwnd uintptr) bool {
	zoomed, _, _ := User32DLL.NewProc("IsZoomed").Call(hwnd)
	return zoomed != 0
}

func (cfg FramelessConfig) windowHit(hwnd uintptr, p NativePoint) uintptr {
	return cfg.hitTest(clientBounds(hwnd), p, windowDPI(hwnd), maximized(hwnd))
}

func (cfg FramelessConfig) hitTest(area NativeRect, p NativePoint, dpi uint32, zoomed bool) uintptr {
	if p.X < 0 || p.Y < 0 || p.X >= area.Right || p.Y >= area.Bottom {
		return 0 // HTNOWHERE, including a captured release outside the window.
	}
	if !zoomed {
		border := Scaled(resizeBorder, dpi)
		left, right := p.X < border, p.X >= area.Right-border
		top, bottom := p.Y < border, p.Y >= area.Bottom-border
		switch {
		case top && left:
			return htTopLeft
		case top && right:
			return htTopRight
		case bottom && left:
			return htBottomLeft
		case bottom && right:
			return htBottomRight
		case left:
			return htLeft
		case right:
			return htRight
		case top:
			return htTop
		case bottom:
			return htBottom
		}
	}
	button := cfg.maxButton(area, dpi)
	if p.Y < button.Bottom && p.X >= button.Left && p.X < button.Right {
		return HtMaxButton
	}
	return HtClient
}

// WindowAction dispatches only the four local title bar actions. In particular,
// close posts WM_CLOSE so the role still decides whether to allow it.
func (s *Surface) WindowAction(action string) bool {
	hwnd := s.HWND()
	if hwnd == 0 || s.closing {
		return false
	}
	msg, command := uintptr(WmSysCommand), uintptr(0)
	switch action {
	case "minimize":
		command = 0xf020 // SC_MINIMIZE
	case "maximize_toggle":
		command = ScMaximize
		if maximized(hwnd) {
			command = 0xf120 // SC_RESTORE
		}
	case "close":
		msg = WmClose
	case "start_drag":
		User32DLL.NewProc("ReleaseCapture").Call()
		command = ScMoveDrag
	default:
		return false
	}
	ok, _, _ := User32DLL.NewProc("PostMessageW").Call(hwnd, msg, command, 0)
	return ok != 0
}
