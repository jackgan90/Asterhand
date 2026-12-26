//go:build windows

package capture

import (
	"image"
	"strings"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

var (
	captureTopWindow       = webviewhost.User32DLL.NewProc("GetTopWindow")
	captureNextWindow      = webviewhost.User32DLL.NewProc("GetWindow")
	captureVisible         = webviewhost.User32DLL.NewProc("IsWindowVisible")
	captureIconic          = webviewhost.User32DLL.NewProc("IsIconic")
	captureClassName       = webviewhost.User32DLL.NewProc("GetClassNameW")
	captureExStyle         = webviewhost.User32DLL.NewProc("GetWindowLongPtrW")
	captureLayerAttributes = webviewhost.User32DLL.NewProc("GetLayeredWindowAttributes")
	captureDWMAttribute    = webviewhost.DwmDLL.NewProc("DwmGetWindowAttribute")
	captureWindowRect      = webviewhost.User32DLL.NewProc("GetWindowRect")
)

// Walk the desktop Z order once, before the overlay is shown. Windows can
// move or disappear during traversal. Bound both work and page metadata and
// fall back to manual selection if the walk cannot be trusted.
func desktopWindows(origin image.Point, displays []Display) []Window {
	const next = 2 // GW_HWNDNEXT
	seen := make(map[uintptr]bool)
	var targets []Window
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

func desktopWindow(hwnd uintptr, origin image.Point, displays []Display) (Window, bool) {
	const dwmCloaked = 14
	if visible, _, _ := captureVisible.Call(hwnd); visible == 0 {
		return Window{}, false
	}
	if iconic, _, _ := captureIconic.Call(hwnd); iconic != 0 {
		return Window{}, false
	}
	var cloaked uint32
	captureDWMAttribute.Call(hwnd, dwmCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	if cloaked != 0 {
		return Window{}, false
	}
	var name [256]uint16
	if n, _, _ := captureClassName.Call(hwnd, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name))); n == 0 {
		return Window{}, false
	}
	class := windows.UTF16ToString(name[:])
	style, _, _ := captureExStyle.Call(hwnd, webviewhost.GwlExStyle)
	taskbar := false
	switch class {
	case "Progman", "WorkerW", "SysShadow", "tooltips_class32":
		return Window{}, false
	case "Shell_TrayWnd", "Shell_SecondaryTrayWnd":
		// Keep the real hit area in Z order. Only the resulting crop expands.
		taskbar = true
	}
	if style&webviewhost.WsExLayered != 0 {
		if style&webviewhost.WsExTransparent != 0 || invisibleLayer(hwnd) {
			return Window{}, false
		}
	} else if strings.HasPrefix(class, pinClassPrefix) {
		// Only the picture popup is layered. The border and transparent
		// input popup must never select the entire area of a hidden pin.
		return Window{}, false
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
	var r webviewhost.NativeRect
	if hr, _, _ := captureDWMAttribute.Call(hwnd, extendedFrameBounds, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r)); int32(hr) < 0 {
		if ok, _, _ := captureWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
			return image.Rectangle{}
		}
	}
	return image.Rectangle{Min: image.Pt(int(r.Left), int(r.Top)), Max: image.Pt(int(r.Right), int(r.Bottom))}
}

func clippedWindow(rect image.Rectangle, origin image.Point, displays []Display, taskbar bool) (Window, bool) {
	var visible image.Rectangle
	for _, display := range displays {
		visible = visible.Union(rect.Intersect(display.Bounds()))
	}
	if visible.Empty() {
		return Window{}, false
	}
	r := visible.Sub(origin)
	return Window{X: r.Min.X, Y: r.Min.Y, Width: r.Dx(), Height: r.Dy(), Taskbar: taskbar}, true
}

type captureDragDisplay struct {
	Display
	DragX int `json:"dragX"`
	DragY int `json:"dragY"`
}

func captureDragMetrics(displays []Display) []captureDragDisplay {
	const cxDrag, cyDrag = 68, 69 // SM_CXDRAG, SM_CYDRAG
	metric := webviewhost.User32DLL.NewProc("GetSystemMetricsForDpi")
	list := make([]captureDragDisplay, len(displays))
	for i, m := range displays {
		x, _, _ := metric.Call(cxDrag, uintptr(m.DPI))
		y, _, _ := metric.Call(cyDrag, uintptr(m.DPI))
		list[i] = captureDragDisplay{m, int(x), int(y)}
	}
	return list
}
