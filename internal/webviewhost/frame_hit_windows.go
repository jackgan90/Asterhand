//go:build windows

package webviewhost

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var hitWindowCallback = windows.NewCallback(hitWindowProc)

// A full-client WebView2 child receives mouse hit tests before the top-level
// HWND. Give the resize edges and maximize button a sibling HWND on our STA.
// Its region leaves all other controls, including the drag area, to WebView2.
// The child has no backing bitmap, draws nothing, and dies with its parent.
func (s *Surface) createHitWindow() error {
	if _, ok := s.role.(FramelessWindowConfigurator); !ok {
		return nil
	}
	const wsChild = 0x40000000
	hwnd, _, err := User32DLL.NewProc("CreateWindowExW").Call(
		WsExTransparent|WsExNoActivate|WsExNoRedirectionBitmap,
		uintptr(unsafe.Pointer(s.class)), 0, wsChild, 0, 0, 0, 0, s.HWND(), 0, s.instance, 0)
	if hwnd == 0 {
		return err
	}
	// Reuse this surface's private class. Only our own child is subclassed,
	// never any window belonging to Chromium.
	const gwlpWndProc = ^uintptr(3)
	previous, _, err := User32DLL.NewProc("SetWindowLongPtrW").Call(hwnd, gwlpWndProc, hitWindowCallback)
	if previous == 0 {
		return err
	}
	s.hitWindow = hwnd
	s.layoutHitWindow()
	return nil
}

func hitWindowProc(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	switch msg {
	case WmNCHitTest, WmNCLButtonDown, WmNCLButtonDblClk:
		parent, _, _ := User32DLL.NewProc("GetParent").Call(hwnd)
		result, _, _ := User32DLL.NewProc("SendMessageW").Call(parent, uintptr(msg), w, l)
		return result
	case WmEraseBkgnd:
		return 1
	}
	return DefaultWindowEvent(hwnd, msg, w, l)
}

func (s *Surface) layoutHitWindow() {
	if s.hitWindow == 0 {
		return
	}
	parent := s.HWND()
	cfg := s.role.(FramelessWindowConfigurator).FramelessWindow()
	area, dpi := clientBounds(parent), windowDPI(parent)
	button := cfg.maxButton(area, dpi)
	region := rectRegion(button)
	if !maximized(parent) {
		border := Scaled(resizeBorder, dpi)
		outer := rectRegion(area)
		inner := rectRegion(NativeRect{border, border, area.Right - border, area.Bottom - border})
		combine := Gdi32DLL.NewProc("CombineRgn")
		combine.Call(outer, outer, inner, 4)   // RGN_DIFF
		combine.Call(region, region, outer, 2) // RGN_OR
		Gdi32DLL.NewProc("DeleteObject").Call(outer)
		Gdi32DLL.NewProc("DeleteObject").Call(inner)
	}
	// SetWindowRgn takes ownership on success.
	if ok, _, _ := User32DLL.NewProc("SetWindowRgn").Call(s.hitWindow, region, 0); ok == 0 {
		Gdi32DLL.NewProc("DeleteObject").Call(region)
		return
	}
	User32DLL.NewProc("SetWindowPos").Call(s.hitWindow, HwndTop, 0, 0, uintptr(area.Right), uintptr(area.Bottom),
		SwpNoActivate|SwpShowWindow)
}

func rectRegion(r NativeRect) uintptr {
	region, _, _ := Gdi32DLL.NewProc("CreateRectRgn").Call(uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom))
	return region
}

func (cfg FramelessConfig) maxButton(area NativeRect, dpi uint32) NativeRect {
	return NativeRect{
		Left:   area.Right - Scaled(2*captionButtonWidth, dpi),
		Right:  area.Right - Scaled(captionButtonWidth, dpi),
		Bottom: Scaled(cfg.TitlebarHeight, dpi),
	}
}
