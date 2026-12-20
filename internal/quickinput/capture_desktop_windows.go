//go:build windows

package quickinput

import (
	"image"
	"runtime"
	"slices"
	"unsafe"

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

func freezeFrame(locale string, source []byte) (captureFrame, string) {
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
		if captureAlert(0, locale, "quickinput.capture.native.large", 0x34|0x40000) != 6 {
			return captureFrame{}, "cancel"
		}
		displays = []captureDisplay{m}
		bounds = m.bounds()
	}
	if hr, _, _ := dwmDLL.NewProc("DwmFlush").Call(); int32(hr) < 0 {
		return captureFrame{}, "quickinput.capture.native.unavailable"
	}
	targets := desktopWindows(bounds.Min, displays)
	pixels := readDesktop(bounds, displays)
	if pixels == nil || !slices.Equal(layout, captureDisplays()) || checkInteractiveDesktop() != nil {
		return captureFrame{}, "quickinput.capture.native.unavailable"
	}
	return captureFrame{bounds: bounds, displays: displays, mime: "image/bmp", pixels: pixels, windows: targets}, ""
}

// Copy only physical monitor rectangles. The untouched space between them
// stays black, even with a non-rectangular monitor layout.
func readDesktop(bounds image.Rectangle, displays []captureDisplay) []byte {
	screen, _, _ := uiDLL.NewProc("GetDC").Call(0)
	if screen == 0 {
		return nil
	}
	defer uiDLL.NewProc("ReleaseDC").Call(0, screen)
	return copyDesktopRects(screen, bounds, displays)
}

func copyDesktopRects(screen uintptr, bounds image.Rectangle, displays []captureDisplay) []byte {
	dest, _, _ := captureGDI.NewProc("CreateCompatibleDC").Call(screen)
	if dest == 0 {
		return nil
	}
	defer captureGDI.NewProc("DeleteDC").Call(dest)
	data := screenBitmap(bounds.Dx(), bounds.Dy())
	var pixels uintptr
	bitmap, _, _ := captureGDI.NewProc("CreateDIBSection").Call(screen, uintptr(unsafe.Pointer(&data[14])), 0, uintptr(unsafe.Pointer(&pixels)), 0, 0)
	if bitmap == 0 {
		return nil
	}
	defer captureGDI.NewProc("DeleteObject").Call(bitmap)
	if pixels == 0 {
		return nil
	}
	old, _, _ := captureGDI.NewProc("SelectObject").Call(dest, bitmap)
	if old == 0 || old == ^uintptr(0) {
		return nil
	}
	defer captureGDI.NewProc("SelectObject").Call(dest, old)
	blit := captureGDI.NewProc("BitBlt")
	for _, m := range displays {
		if ok, _, _ := blit.Call(dest, uintptr(m.X-bounds.Min.X), uintptr(m.Y-bounds.Min.Y),
			uintptr(m.Width), uintptr(m.Height), screen, uintptr(m.X), uintptr(m.Y), 0x00cc0020|0x40000000); ok == 0 {
			return nil
		}
	}
	if ok, _, _ := captureGDI.NewProc("GdiFlush").Call(); ok == 0 {
		return nil
	}
	captureCopy.Call(uintptr(unsafe.Pointer(&data[54])), pixels, uintptr(len(data)-54))
	for i := 57; i < len(data); i += 4 {
		data[i] = 255
	}
	return data
}
