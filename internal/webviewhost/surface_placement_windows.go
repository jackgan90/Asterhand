//go:build windows

package webviewhost

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Monitor describes a display, its work area, effective DPI, and GDI device name.
type Monitor struct {
	Bounds WindowBounds
	Work   WindowBounds
	DPI    uint32
	Name   string
}

// MonitorDetails queries work area, DPI, and device name for an HMONITOR.
func MonitorDetails(monitor uintptr) (Monitor, bool) {
	var info struct {
		Size          uint32
		Monitor, Work NativeRect
		Flags         uint32
		Device        [32]uint16
	}
	info.Size = uint32(unsafe.Sizeof(info))
	if ok, _, _ := User32DLL.NewProc("GetMonitorInfoW").Call(monitor, uintptr(unsafe.Pointer(&info))); ok == 0 {
		return Monitor{}, false
	}
	var x, y uint32
	hr, _, _ := ShcoreDLL.NewProc("GetDpiForMonitor").Call(monitor, 0, uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&y)))
	if int32(hr) < 0 || x == 0 {
		x = BaseDPI
	}
	return Monitor{Bounds: info.Monitor, Work: info.Work, DPI: x, Name: windows.UTF16ToString(info.Device[:])}, true
}

// ForegroundMonitor returns the HMONITOR of the foreground window or cursor.
func ForegroundMonitor() uintptr {
	foreground, _, _ := User32DLL.NewProc("GetForegroundWindow").Call()
	monitor, _, _ := User32DLL.NewProc("MonitorFromWindow").Call(foreground, 0)
	if monitor == 0 {
		var cursor NativePoint
		User32DLL.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&cursor)))
		point := uint64(uint32(cursor.X)) | uint64(uint32(cursor.Y))<<32
		monitor, _, _ = User32DLL.NewProc("MonitorFromPoint").Call(uintptr(point), 2)
	}
	return monitor
}
