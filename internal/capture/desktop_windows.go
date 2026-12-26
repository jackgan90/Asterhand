//go:build windows

package capture

import (
	"image"
	"runtime"
	"slices"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hdr"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

var displayCallback = windows.NewCallback(collectCaptureDisplay)

func collectCaptureDisplay(monitor, dc uintptr, rect *webviewhost.NativeRect, list *[]Display) uintptr {
	info, ok := webviewhost.MonitorDetails(monitor)
	if !ok || len(*list) >= 64 || rect.Right <= rect.Left || rect.Bottom <= rect.Top {
		return 0
	}
	*list = append(*list, Display{X: int(rect.Left), Y: int(rect.Top), Width: int(rect.Right - rect.Left), Height: int(rect.Bottom - rect.Top), DPI: info.DPI})
	return 1
}

func captureDisplays() []Display {
	var list []Display
	if ok, _, _ := webviewhost.User32DLL.NewProc("EnumDisplayMonitors").Call(0, 0, displayCallback, uintptr(unsafe.Pointer(&list))); ok == 0 {
		return nil
	}
	return list
}

func cursorPoint() image.Point {
	var point webviewhost.NativePoint
	webviewhost.User32DLL.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&point)))
	return image.Pt(int(point.X), int(point.Y))
}

func currentDisplay(list []Display) Display {
	point := cursorPoint()
	for _, m := range list {
		if point.In(m.Bounds()) {
			return m
		}
	}
	return list[0]
}

func (h *captureHost) freezeFrame(source []byte) (Frame, string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if webviewhost.CheckInteractiveDesktop() != nil {
		return Frame{}, "quickinput.capture.native.unavailable"
	}
	layout := captureDisplays()
	if len(layout) == 0 {
		return Frame{}, "quickinput.capture.native.unavailable"
	}
	if source != nil {
		if _, ok := PNGBounds(source); !ok {
			return Frame{}, "quickinput.capture.native.invalid"
		}
		m := currentDisplay(layout)
		return Frame{bounds: m.Bounds(), displays: []Display{m}, mime: "image/png", pixels: source}, ""
	}
	displays := layout
	bounds := DesktopBounds(displays)
	if !ValidFrameSize(bounds.Dx(), bounds.Dy()) {
		m := currentDisplay(layout)
		if !ValidFrameSize(m.Width, m.Height) {
			return Frame{}, "quickinput.capture.native.invalid"
		}
		if Alert(0, h.locale, "quickinput.capture.native.large", webviewhost.MbIconWarning|webviewhost.MbYesNo|webviewhost.MbTopmost) != webviewhost.IdYes {
			return Frame{}, "cancel"
		}
		displays = []Display{m}
		bounds = m.Bounds()
	}
	rects := make([]image.Rectangle, len(displays))
	for i, m := range displays {
		rects[i] = m.Bounds()
	}
	outputs := h.graphics.Prepare(rects)
	defer outputs.Close()
	if hr, _, _ := webviewhost.DwmDLL.NewProc("DwmFlush").Call(); int32(hr) < 0 {
		return Frame{}, "quickinput.capture.native.unavailable"
	}
	targets := desktopWindows(bounds.Min, displays)
	pixels := copyDesktopRects(0, bounds, displays, outputs)
	if pixels == nil || !slices.Equal(layout, captureDisplays()) || webviewhost.CheckInteractiveDesktop() != nil {
		return Frame{}, "quickinput.capture.native.unavailable"
	}
	return Frame{bounds: bounds, displays: displays, mime: "image/bmp", pixels: pixels, windows: targets}, ""
}

type desktopOutputs interface {
	Read(image.Rectangle, []byte, int) hdr.Result
}

// Each screen writes only its own rectangle. Tests supply a synthetic DC
// and may substitute outputs without accessing the interactive desktop.
func copyDesktopRects(screen uintptr, bounds image.Rectangle, displays []Display, outputs desktopOutputs) []byte {
	data := ScreenBitmap(bounds.Dx(), bounds.Dy())
	stride := bounds.Dx() * 4
	var ordinary []Display
	for _, m := range displays {
		if outputs != nil {
			pos := m.Bounds().Min.Sub(bounds.Min)
			switch outputs.Read(m.Bounds(), data[54+pos.Y*stride+pos.X*4:], stride) {
			case hdr.Captured:
				continue
			case hdr.Unavailable:
				return nil
			}
		}
		ordinary = append(ordinary, m)
	}
	if len(ordinary) > 0 {
		if screen == 0 {
			screen, _, _ = webviewhost.User32DLL.NewProc("GetDC").Call(0)
			if screen == 0 {
				return nil
			}
			defer webviewhost.User32DLL.NewProc("ReleaseDC").Call(0, screen)
		}
		if !blitDesktopRects(screen, bounds, ordinary, data) {
			return nil
		}
	}
	// GDI leaves alpha undefined. Uncovered space between screens is black.
	if len(ordinary) > 0 || len(displays) > 1 {
		for i := 57; i < len(data); i += 4 {
			data[i] = 255
		}
	}
	return data
}

func blitDesktopRects(screen uintptr, bounds image.Rectangle, displays []Display, data []byte) bool {
	dest, _, _ := webviewhost.Gdi32DLL.NewProc("CreateCompatibleDC").Call(screen)
	if dest == 0 {
		return false
	}
	defer webviewhost.Gdi32DLL.NewProc("DeleteDC").Call(dest)
	var pixels unsafe.Pointer
	bitmap, _, _ := webviewhost.Gdi32DLL.NewProc("CreateDIBSection").Call(screen, uintptr(unsafe.Pointer(&data[14])), 0, uintptr(unsafe.Pointer(&pixels)), 0, 0)
	if bitmap == 0 {
		return false
	}
	defer webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(bitmap)
	if pixels == nil {
		return false
	}
	old, _, _ := webviewhost.Gdi32DLL.NewProc("SelectObject").Call(dest, bitmap)
	if old == 0 || old == ^uintptr(0) {
		return false
	}
	defer webviewhost.Gdi32DLL.NewProc("SelectObject").Call(dest, old)
	blit := webviewhost.Gdi32DLL.NewProc("BitBlt")
	for _, m := range displays {
		if ok, _, _ := blit.Call(dest, uintptr(m.X-bounds.Min.X), uintptr(m.Y-bounds.Min.Y),
			uintptr(m.Width), uintptr(m.Height), screen, uintptr(m.X), uintptr(m.Y), webviewhost.SrcCopy|webviewhost.CaptureBlt); ok == 0 {
			return false
		}
	}
	if ok, _, _ := webviewhost.Gdi32DLL.NewProc("GdiFlush").Call(); ok == 0 {
		return false
	}
	// Copy only the GDI rectangles to preserve mapped HDR pixels on mixed desktops.
	src := unsafe.Slice((*byte)(pixels), len(data)-54)
	for _, m := range displays {
		area := m.Bounds().Sub(bounds.Min)
		for y := area.Min.Y; y < area.Max.Y; y++ {
			start := 4 * (y*bounds.Dx() + area.Min.X)
			copy(data[54+start:], src[start:start+4*m.Width])
		}
	}
	return true
}
