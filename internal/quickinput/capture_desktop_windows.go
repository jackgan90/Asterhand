//go:build windows

package quickinput

import (
	"image"
	"runtime"
	"slices"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hdr"
	"golang.org/x/sys/windows"
)

var (
	captureGDI      = windows.NewLazySystemDLL("gdi32.dll")
	captureKernel   = windows.NewLazySystemDLL("kernel32.dll")
	captureCopy     = captureKernel.NewProc("RtlMoveMemory")
	displayCallback = windows.NewCallback(collectCaptureDisplay)
)

func collectCaptureDisplay(monitor, dc uintptr, rect *nativeRect, list *[]captureDisplay) uintptr {
	info, ok := monitorDetails(monitor)
	if !ok || len(*list) >= 64 || rect.Right <= rect.Left || rect.Bottom <= rect.Top {
		return 0
	}
	*list = append(*list, captureDisplay{int(rect.Left), int(rect.Top), int(rect.Right - rect.Left), int(rect.Bottom - rect.Top), info.dpi})
	return 1
}

func captureDisplays() []captureDisplay {
	var list []captureDisplay
	if ok, _, _ := uiDLL.NewProc("EnumDisplayMonitors").Call(0, 0, displayCallback, uintptr(unsafe.Pointer(&list))); ok == 0 {
		return nil
	}
	return list
}

func cursorPoint() image.Point {
	var point nativePoint
	uiDLL.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&point)))
	return image.Pt(int(point.X), int(point.Y))
}

func currentDisplay(list []captureDisplay) captureDisplay {
	point := cursorPoint()
	for _, m := range list {
		if point.In(m.bounds()) {
			return m
		}
	}
	return list[0]
}

func (h *captureHost) freezeFrame(source []byte) (captureFrame, string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if checkInteractiveDesktop() != nil {
		return captureFrame{}, "quickinput.capture.native.unavailable"
	}
	layout := captureDisplays()
	if len(layout) == 0 {
		return captureFrame{}, "quickinput.capture.native.unavailable"
	}
	if source != nil {
		if _, ok := pngBounds(source); !ok {
			return captureFrame{}, "quickinput.capture.native.invalid"
		}
		m := currentDisplay(layout)
		return captureFrame{bounds: m.bounds(), displays: []captureDisplay{m}, mime: "image/png", pixels: source}, ""
	}
	displays := layout
	bounds := desktopBounds(displays)
	if !validFrameSize(bounds.Dx(), bounds.Dy()) {
		m := currentDisplay(layout)
		if !validFrameSize(m.Width, m.Height) {
			return captureFrame{}, "quickinput.capture.native.invalid"
		}
		if captureAlert(0, h.locale, "quickinput.capture.native.large", mbIconWarning|mbYesNo|mbTopmost) != idYes {
			return captureFrame{}, "cancel"
		}
		displays = []captureDisplay{m}
		bounds = m.bounds()
	}
	rects := make([]image.Rectangle, len(displays))
	for i, m := range displays {
		rects[i] = m.bounds()
	}
	outputs := h.graphics.Prepare(rects)
	defer outputs.Close()
	if hr, _, _ := dwmDLL.NewProc("DwmFlush").Call(); int32(hr) < 0 {
		return captureFrame{}, "quickinput.capture.native.unavailable"
	}
	targets := desktopWindows(bounds.Min, displays)
	pixels := copyDesktopRects(0, bounds, displays, outputs)
	if pixels == nil || !slices.Equal(layout, captureDisplays()) || checkInteractiveDesktop() != nil {
		return captureFrame{}, "quickinput.capture.native.unavailable"
	}
	return captureFrame{bounds: bounds, displays: displays, mime: "image/bmp", pixels: pixels, windows: targets}, ""
}

type desktopOutputs interface {
	Read(image.Rectangle, []byte, int) hdr.Result
}

// Each screen writes only its own rectangle. Tests supply a synthetic DC
// and may substitute outputs without accessing the interactive desktop.
func copyDesktopRects(screen uintptr, bounds image.Rectangle, displays []captureDisplay, outputs desktopOutputs) []byte {
	data := screenBitmap(bounds.Dx(), bounds.Dy())
	stride := bounds.Dx() * 4
	var ordinary []captureDisplay
	for _, m := range displays {
		if outputs != nil {
			pos := m.bounds().Min.Sub(bounds.Min)
			switch outputs.Read(m.bounds(), data[54+pos.Y*stride+pos.X*4:], stride) {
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
			screen, _, _ = uiDLL.NewProc("GetDC").Call(0)
			if screen == 0 {
				return nil
			}
			defer uiDLL.NewProc("ReleaseDC").Call(0, screen)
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

func blitDesktopRects(screen uintptr, bounds image.Rectangle, displays []captureDisplay, data []byte) bool {
	dest, _, _ := captureGDI.NewProc("CreateCompatibleDC").Call(screen)
	if dest == 0 {
		return false
	}
	defer captureGDI.NewProc("DeleteDC").Call(dest)
	var pixels unsafe.Pointer
	bitmap, _, _ := captureGDI.NewProc("CreateDIBSection").Call(screen, uintptr(unsafe.Pointer(&data[14])), 0, uintptr(unsafe.Pointer(&pixels)), 0, 0)
	if bitmap == 0 {
		return false
	}
	defer captureGDI.NewProc("DeleteObject").Call(bitmap)
	if pixels == nil {
		return false
	}
	old, _, _ := captureGDI.NewProc("SelectObject").Call(dest, bitmap)
	if old == 0 || old == ^uintptr(0) {
		return false
	}
	defer captureGDI.NewProc("SelectObject").Call(dest, old)
	blit := captureGDI.NewProc("BitBlt")
	for _, m := range displays {
		if ok, _, _ := blit.Call(dest, uintptr(m.X-bounds.Min.X), uintptr(m.Y-bounds.Min.Y),
			uintptr(m.Width), uintptr(m.Height), screen, uintptr(m.X), uintptr(m.Y), srcCopy|captureBlt); ok == 0 {
			return false
		}
	}
	if ok, _, _ := captureGDI.NewProc("GdiFlush").Call(); ok == 0 {
		return false
	}
	// Copy only the GDI rectangles to preserve mapped HDR pixels on mixed desktops.
	src := unsafe.Slice((*byte)(pixels), len(data)-54)
	for _, m := range displays {
		area := m.bounds().Sub(bounds.Min)
		for y := area.Min.Y; y < area.Max.Y; y++ {
			start := 4 * (y*bounds.Dx() + area.Min.X)
			copy(data[54+start:], src[start:start+4*m.Width])
		}
	}
	return true
}
