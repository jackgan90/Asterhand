//go:build windows

package quickinput

import (
	"image"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	captureTopWindow       = uiDLL.NewProc("GetTopWindow")
	captureNextWindow      = uiDLL.NewProc("GetWindow")
	captureVisible         = uiDLL.NewProc("IsWindowVisible")
	captureIconic          = uiDLL.NewProc("IsIconic")
	captureClassName       = uiDLL.NewProc("GetClassNameW")
	captureExStyle         = uiDLL.NewProc("GetWindowLongPtrW")
	captureLayerAttributes = uiDLL.NewProc("GetLayeredWindowAttributes")
	captureDWMAttribute    = dwmDLL.NewProc("DwmGetWindowAttribute")
	captureWindowRect      = uiDLL.NewProc("GetWindowRect")
)

// Walk the desktop Z order once, before the overlay is shown. Windows can
// move or disappear during traversal. Bound both work and page metadata and
// fall back to manual selection if the walk cannot be trusted.
func desktopWindows(origin image.Point, displays []captureDisplay) []captureWindow {
	const next = 2 // GW_HWNDNEXT
	seen := make(map[uintptr]bool)
	var targets []captureWindow
	hwnd, _, _ := captureTopWindow.Call(0)
	for hwnd != 0 {
		if seen[hwnd] || len(seen) >= 4096 || len(targets) >= 512 {
			return nil
		}
		seen[hwnd] = true
		if target, ok := desktopWindow(hwnd, origin, displays); ok {
			targets = append(targets, target)
		}
		hwnd, _, _ = captureNextWindow.Call(hwnd, next)
	}
	return targets
}

func desktopWindow(hwnd uintptr, origin image.Point, displays []captureDisplay) (captureWindow, bool) {
	const (
		dwmCloaked    = 14
		extendedStyle = ^uintptr(19) // GWL_EXSTYLE
		layered       = 0x80000      // WS_EX_LAYERED
		transparent   = 0x20         // WS_EX_TRANSPARENT
	)
	if visible, _, _ := captureVisible.Call(hwnd); visible == 0 {
		return captureWindow{}, false
	}
	if iconic, _, _ := captureIconic.Call(hwnd); iconic != 0 {
		return captureWindow{}, false
	}
	var cloaked uint32
	captureDWMAttribute.Call(hwnd, dwmCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	if cloaked != 0 {
		return captureWindow{}, false
	}
	var name [256]uint16
	if n, _, _ := captureClassName.Call(hwnd, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name))); n == 0 {
		return captureWindow{}, false
	}
	class := windows.UTF16ToString(name[:])
	style, _, _ := captureExStyle.Call(hwnd, extendedStyle)
	taskbar := false
	switch class {
	case "Progman", "WorkerW", "SysShadow", "tooltips_class32":
		return captureWindow{}, false
	case "Shell_TrayWnd", "Shell_SecondaryTrayWnd":
		// Keep the real hit area in Z order. Only the resulting crop expands.
		taskbar = true
	}
	if style&layered != 0 {
		if style&transparent != 0 || invisibleLayer(hwnd) {
			return captureWindow{}, false
		}
	} else if strings.HasPrefix(class, pinClassPrefix) {
		// Only the picture popup is layered. The border and transparent
		// input popup must never select the entire area of a hidden pin.
		return captureWindow{}, false
	}
	return clippedWindow(visibleWindowBounds(hwnd), origin, displays, taskbar)
}

func invisibleLayer(hwnd uintptr) bool {
	const alphaFlag = 2 // LWA_ALPHA
	var flags uint32
	var alpha byte
	ok, _, _ := captureLayerAttributes.Call(hwnd, 0, uintptr(unsafe.Pointer(&alpha)), uintptr(unsafe.Pointer(&flags)))
	return ok != 0 && flags&alphaFlag != 0 && alpha == 0
}

func visibleWindowBounds(hwnd uintptr) image.Rectangle {
	const extendedFrameBounds = 9 // DWMWA_EXTENDED_FRAME_BOUNDS
	var r nativeRect
	if hr, _, _ := captureDWMAttribute.Call(hwnd, extendedFrameBounds, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r)); int32(hr) < 0 {
		if ok, _, _ := captureWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
			return image.Rectangle{}
		}
	}
	return image.Rectangle{Min: image.Pt(int(r.Left), int(r.Top)), Max: image.Pt(int(r.Right), int(r.Bottom))}
}

func clippedWindow(rect image.Rectangle, origin image.Point, displays []captureDisplay, taskbar bool) (captureWindow, bool) {
	var visible image.Rectangle
	for _, display := range displays {
		visible = visible.Union(rect.Intersect(display.bounds()))
	}
	if visible.Empty() {
		return captureWindow{}, false
	}
	r := visible.Sub(origin)
	return captureWindow{X: r.Min.X, Y: r.Min.Y, Width: r.Dx(), Height: r.Dy(), Taskbar: taskbar}, true
}

type captureDragDisplay struct {
	captureDisplay
	DragX int `json:"dragX"`
	DragY int `json:"dragY"`
}

func captureDragMetrics(displays []captureDisplay) []captureDragDisplay {
	const cxDrag, cyDrag = 68, 69 // SM_CXDRAG, SM_CYDRAG
	metric := uiDLL.NewProc("GetSystemMetricsForDpi")
	list := make([]captureDragDisplay, len(displays))
	for i, m := range displays {
		x, _, _ := metric.Call(cxDrag, uintptr(m.DPI))
		y, _, _ := metric.Call(cyDrag, uintptr(m.DPI))
		list[i] = captureDragDisplay{m, int(x), int(y)}
	}
	return list
}
