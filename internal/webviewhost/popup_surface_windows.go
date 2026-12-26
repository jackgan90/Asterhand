//go:build windows

package webviewhost

import (
	"errors"
	"unsafe"
)

// PopupEnvironmentHandler receives display/session/power notifications for
// topmost layered popup hosts.
type PopupEnvironmentHandler interface {
	RefreshEnvironment()
	Suspend(paused bool)
}

// WindowTopmost reports whether hwnd carries WS_EX_TOPMOST.
func WindowTopmost(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	ex, _, _ := User32DLL.NewProc("GetWindowLongPtrW").Call(hwnd, GwlExStyle)
	return ex&WsExTopmost != 0
}

// ShowNotificationWindow promotes hwnd to topmost without activating and
// verifies both visibility and topmost state.
func ShowNotificationWindow(hwnd uintptr) error {
	const keepBounds = SwpNoSize | SwpNoMove | SwpNoActivate
	setPos := User32DLL.NewProc("SetWindowPos")
	if !WindowTopmost(hwnd) {
		// A direct HWND_TOPMOST request can succeed without promoting the HWND.
		// Reset its Z position while hidden, before showing any content.
		if ok, _, err := setPos.Call(hwnd, HwndBottom, 0, 0, 0, 0, keepBounds); ok == 0 {
			return err
		}
	}
	if ok, _, err := setPos.Call(hwnd, HwndTopmost, 0, 0, 0, 0, keepBounds|SwpShowWindow); ok == 0 {
		return err
	}
	return CheckNotificationWindow(hwnd)
}

// CheckNotificationWindow verifies that hwnd is visible and topmost.
func CheckNotificationWindow(hwnd uintptr) error {
	visible, _, _ := User32DLL.NewProc("IsWindowVisible").Call(hwnd)
	if visible == 0 || !WindowTopmost(hwnd) {
		return errors.New("notification window did not become visible and topmost")
	}
	return nil
}

// PositionLayeredPopup updates the bounds and alpha of a layered popup window.
func (s *Surface) PositionLayeredPopup(r NativeRect, alpha byte, onFail func(error)) bool {
	s.placing = true
	hwnd := s.hwnd.Load()
	ok, _, err := User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), SwpNoActivate|SwpNoZOrder)
	s.placing = false
	if ok != 0 {
		ok, _, err = User32DLL.NewProc("SetLayeredWindowAttributes").Call(hwnd, 0, uintptr(alpha), LwaAlpha)
	}
	if ok == 0 {
		if onFail != nil {
			onFail(err)
		}
		return false
	}
	return true
}

// ApplyRoundedPopupBounds resizes the WebView2 controller and clips hwnd to a
// DPI-scaled rounded region.
func (s *Surface) ApplyRoundedPopupBounds(hwnd uintptr) {
	if s.controller == nil || s.closing {
		return
	}
	var rect NativeRect
	User32DLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
	_ = s.controller.Call(Wv2ControllerPutBounds, uintptr(unsafe.Pointer(&rect)))
	// Real rounded native hit area, including Windows 10; no invisible
	// full-screen overlay or click-catching gaps between popup windows.
	dpi, _, _ := User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
	radius := max(1, 24*dpi/BaseDPI)
	region, _, _ := Gdi32DLL.NewProc("CreateRoundRectRgn").Call(0, 0, uintptr(rect.Right+1), uintptr(rect.Bottom+1), radius, radius)
	if region != 0 {
		if ok, _, _ := User32DLL.NewProc("SetWindowRgn").Call(hwnd, region, 1); ok == 0 {
			Gdi32DLL.NewProc("DeleteObject").Call(region)
		}
	}
}

// PopupWindowEvent handles standard Win32 messages for layered popup windows.
func (s *Surface) PopupWindowEvent(hwnd uintptr, message uint32, wParam, lParam uintptr, env PopupEnvironmentHandler, interactive bool) uintptr {
	switch message {
	case WmMouseActivate:
		if !interactive {
			return MaNoActivate // Clicks never steal focus from the current app.
		}
		return DefaultWindowEvent(hwnd, message, wParam, lParam)
	case WmSize:
		s.ApplyRoundedPopupBounds(hwnd)
	case WmSetFocus:
		if interactive {
			// Allow keyboard & IME input when the user clicks an interactive popup.
			if s.controller != nil && s.contentVisible && !s.closing {
				_ = s.controller.Call(Wv2ControllerMoveFocus, 0)
			}
			return 0
		}
		return DefaultWindowEvent(hwnd, message, wParam, lParam)
	case WmDisplayChange, WmSettingChange, WmDPIChanged:
		if !s.placing && env != nil {
			env.RefreshEnvironment()
		}
	case WmWTSSessionChange:
		if wParam >= 1 && wParam <= 8 && env != nil {
			// WTS messages signal a change; query connection and lock together.
			env.RefreshEnvironment()
		}
	case WmPowerBroadcast:
		if env != nil {
			if wParam == PbtAPMSuspend {
				env.Suspend(true)
			}
			if wParam == PbtAPMResumeSuspend || wParam == PbtAPMResumeAutomatic {
				env.Suspend(false)
			}
		}
	default:
		return DefaultWindowEvent(hwnd, message, wParam, lParam)
	}
	return 0
}
