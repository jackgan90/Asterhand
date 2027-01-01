//go:build windows

package webviewhost

import (
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
)

// CheckInteractiveDesktop verifies the process is non-elevated and attached to
// an interactive Windows window station.
func CheckInteractiveDesktop() error {
	if windows.GetCurrentProcessToken().IsElevated() {
		return i18n.Err("err.quickinput.host_privilege_error")
	}
	return CheckInteractiveSession()
}

// CheckInteractiveSession checks whether the current process window station
// has WSF_VISIBLE set.
func CheckInteractiveSession() error {
	station, _, _ := User32DLL.NewProc("GetProcessWindowStation").Call()
	var flags struct{ Inherit, Reserved, Flags uint32 }
	var size uint32
	ok, _, _ := User32DLL.NewProc("GetUserObjectInformationW").Call(station, 1, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || flags.Flags&1 == 0 {
		return i18n.Err("err.quickinput.no_interactive_desktop")
	}
	return nil
}

// LastInputTick returns the Win32 GetLastInputInfo tick count.
func LastInputTick() uint32 {
	var info struct{ Size, Time uint32 }
	info.Size = uint32(unsafe.Sizeof(info))
	if ok, _, _ := User32DLL.NewProc("GetLastInputInfo").Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		return 0
	}
	return info.Time
}

// ActivationInputState snapshots the current foreground HWND and last input tick.
func ActivationInputState() (uintptr, uint32) {
	window, _, _ := User32DLL.NewProc("GetForegroundWindow").Call()
	return window, LastInputTick()
}

// ShowContent toggles WebView2 visibility, renderer resume/suspend, and page
// visibility notifications.
func (s *Surface) ShowContent(visible bool) {
	if s.core == nil || !s.pageInitialized || s.contentVisible == visible {
		return
	}
	s.contentVisible = visible
	if visible {
		s.Resume()
		_ = s.controller.Call(Wv2ControllerPutIsVisible, 1)
		s.layoutHitWindow()
		_ = s.PostJSON(map[string]any{"kind": "visibility", "visible": true})
	} else {
		_ = s.PostJSON(map[string]any{"kind": "visibility", "visible": false})
		s.Suspend(nil)
	}
}

// Hide conceals the native HWND, suspends WebView2 when permitted, and
// optionally restores foreground to the prior window.
func (s *Surface) Hide(restore bool) {
	if hook, ok := s.role.(HideHandler); ok {
		hook.OnBeforeHide(s)
	}
	s.StopAttention()
	foreground, _, _ := User32DLL.NewProc("GetForegroundWindow").Call()
	// Keep the WebView covering the native frame until the whole window
	// is hidden. Hiding the controller first can expose a bare sizing border.
	User32DLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 0) // SW_HIDE
	if policy, ok := s.role.(SuspendPolicy); ok && policy.SkipSuspendOnHide(s) {
		return
	}
	if s.core != nil && s.pageInitialized && s.contentVisible {
		s.ShowContent(false)
	} else {
		// Snapshot/initialization may have resumed an already hidden WebView.
		s.Suspend(nil)
	}
	if restore && foreground == s.hwnd.Load() && s.previous != 0 {
		if valid, _, _ := User32DLL.NewProc("IsWindow").Call(s.previous); valid != 0 {
			User32DLL.NewProc("SetForegroundWindow").Call(s.previous)
		}
	}
}

// DefaultWindowEvent delegates unhandled Win32 messages to DefWindowProcW.
func DefaultWindowEvent(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	result, _, _ := User32DLL.NewProc("DefWindowProcW").Call(hwnd, uintptr(message), wParam, lParam)
	return result
}
