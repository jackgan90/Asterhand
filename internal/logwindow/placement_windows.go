//go:build windows

package logwindow

import (
	"runtime"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

// AnchorForWindow returns the monitor work-area center for hwnd.
func AnchorForWindow(hwnd uintptr) *hostipc.WindowAnchor {
	monitor, _, _ := webviewhost.User32DLL.NewProc("MonitorFromWindow").Call(hwnd, 2)
	info, ok := webviewhost.MonitorDetails(monitor)
	if !ok {
		return nil
	}
	return &hostipc.WindowAnchor{
		X: info.Work.Left + (info.Work.Right-info.Work.Left)/2,
		Y: info.Work.Top + (info.Work.Bottom-info.Work.Top)/2,
	}
}

func defaultLogAnchor() *hostipc.WindowAnchor {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previous, _, _ := webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	if previous != 0 {
		defer webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(previous)
	}
	hwnd, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
	return AnchorForWindow(hwnd)
}

// MonitorForAnchor resolves the HMONITOR matching anchor or foreground fallback.
func MonitorForAnchor(anchor *hostipc.WindowAnchor) uintptr {
	if anchor == nil {
		return webviewhost.ForegroundMonitor()
	}
	point := uint64(uint32(anchor.X)) | uint64(uint32(anchor.Y))<<32
	monitor, _, _ := webviewhost.User32DLL.NewProc("MonitorFromPoint").Call(uintptr(point), 2)
	return monitor
}

func (l *logSurface) positionLogWindow(s *webviewhost.Surface, anchor *hostipc.WindowAnchor) bool {
	if anchor == nil {
		anchor = l.anchor
	}
	l.anchor = anchor
	target := MonitorForAnchor(anchor)
	monitor, ok := webviewhost.MonitorDetails(target)
	if !ok {
		return false
	}
	hwnd := s.HWND()
	current, _, _ := webviewhost.User32DLL.NewProc("MonitorFromWindow").Call(hwnd, 2)
	maximized, _, _ := webviewhost.User32DLL.NewProc("IsZoomed").Call(hwnd)
	minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(hwnd)
	if l.positioned && current == target && maximized != 0 {
		return false
	}
	if maximized != 0 || minimized != 0 {
		// Read the restored normal rectangle, rather than the minimized icon or
		// maximized work area. Keep user size and position on the same monitor.
		webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 4)
	}
	var size webviewhost.WindowPoint
	var origin *webviewhost.WindowPoint
	var bounds webviewhost.NativeRect
	if l.positioned {
		webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&bounds)))
		size = webviewhost.WindowPoint{X: bounds.Right - bounds.Left, Y: bounds.Bottom - bounds.Top}
		if current == target {
			origin = &webviewhost.WindowPoint{X: bounds.Left, Y: bounds.Top}
		} else {
			oldDPI, _, _ := webviewhost.User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
			if oldDPI != 0 {
				size.X = int32(int64(size.X) * int64(monitor.DPI) / int64(oldDPI))
				size.Y = int32(int64(size.Y) * int64(monitor.DPI) / int64(oldDPI))
			}
		}
	}
	bounds = FitWindow(monitor.Work, monitor.DPI, size, origin)
	s.SetPlacing(true)
	webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(bounds.Left), uintptr(bounds.Top), uintptr(bounds.Right-bounds.Left), uintptr(bounds.Bottom-bounds.Top), webviewhost.SwpNoActivate|webviewhost.SwpNoZOrder)
	s.SetPlacing(false)
	l.positioned = true
	return maximized != 0
}
