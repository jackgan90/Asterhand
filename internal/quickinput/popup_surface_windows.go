//go:build windows

package quickinput

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var popupGDI = windows.NewLazySystemDLL("gdi32.dll")

func windowTopmost(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	ex, _, _ := uiDLL.NewProc("GetWindowLongPtrW").Call(hwnd, gwlExStyle)
	return ex&wsExTopmost != 0
}

func showNotificationWindow(hwnd uintptr) error {
	const keepBounds = swpNoSize | swpNoMove | swpNoActivate
	setPos := uiDLL.NewProc("SetWindowPos")
	if !windowTopmost(hwnd) {
		// A direct HWND_TOPMOST request can succeed without promoting the HWND.
		// Reset its Z position while hidden, before showing any content.
		if ok, _, err := setPos.Call(hwnd, hwndBottom, 0, 0, 0, 0, keepBounds); ok == 0 {
			return err
		}
	}
	if ok, _, err := setPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, keepBounds|swpShowWindow); ok == 0 {
		return err
	}
	return checkNotificationWindow(hwnd)
}

func checkNotificationWindow(hwnd uintptr) error {
	visible, _, _ := uiDLL.NewProc("IsWindowVisible").Call(hwnd)
	if visible == 0 || !windowTopmost(hwnd) {
		return errors.New("notification window did not become visible and topmost")
	}
	return nil
}

func (s *nativeSurface) positionLayeredPopup(r nativeRect, alpha byte, onFail func(error)) bool {
	s.placing = true
	hwnd := s.hwnd.Load()
	ok, _, err := uiDLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), swpNoActivate|swpNoZOrder)
	s.placing = false
	if ok != 0 {
		ok, _, err = uiDLL.NewProc("SetLayeredWindowAttributes").Call(hwnd, 0, uintptr(alpha), lwaAlpha)
	}
	if ok == 0 {
		if onFail != nil {
			onFail(err)
		}
		return false
	}
	return true
}

func (s *nativeSurface) applyRoundedPopupBounds(hwnd uintptr) {
	if s.controller == nil || s.closing {
		return
	}
	var rect nativeRect
	uiDLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
	_ = s.controller.call(wv2ControllerPutBounds, uintptr(unsafe.Pointer(&rect)))
	// Real rounded native hit area, including Windows 10; no invisible
	// full-screen overlay or click-catching gaps between popup windows.
	dpi, _, _ := uiDLL.NewProc("GetDpiForWindow").Call(hwnd)
	radius := max(1, 24*dpi/baseDPI)
	region, _, _ := popupGDI.NewProc("CreateRoundRectRgn").Call(0, 0, uintptr(rect.Right+1), uintptr(rect.Bottom+1), radius, radius)
	if region != 0 {
		if ok, _, _ := uiDLL.NewProc("SetWindowRgn").Call(hwnd, region, 1); ok == 0 {
			popupGDI.NewProc("DeleteObject").Call(region)
		}
	}
}

func (s *nativeSurface) popupWindowEvent(hwnd uintptr, message uint32, wParam, lParam uintptr, desktop *notificationDesktop, interactive bool) uintptr {
	switch message {
	case wmMouseActivate:
		if !interactive {
			return maNoActivate // Clicks never steal focus from the current app.
		}
		return defaultWindowEvent(hwnd, message, wParam, lParam)
	case wmSize:
		s.applyRoundedPopupBounds(hwnd)
	case wmSetFocus:
		if interactive {
			// Allow keyboard & IME input when the user clicks an interactive popup.
			if s.controller != nil && s.contentVisible && !s.closing {
				_ = s.controller.call(wv2ControllerMoveFocus, 0)
			}
			return 0
		}
		return defaultWindowEvent(hwnd, message, wParam, lParam)
	case wmDisplayChange, wmSettingChange, wmDPIChanged:
		if !s.placing {
			desktop.refreshEnvironment()
		}
	case wmWTSSessionChange:
		if wParam >= 1 && wParam <= 8 {
			// WTS messages signal a change; query connection and lock together.
			desktop.refreshEnvironment()
		}
	case wmPowerBroadcast:
		if wParam == pbtAPMSuspend {
			desktop.suspend(true)
		}
		if wParam == pbtAPMResumeSuspend || wParam == pbtAPMResumeAutomatic {
			desktop.suspend(false)
		}
	default:
		return defaultWindowEvent(hwnd, message, wParam, lParam)
	}
	return 0
}
