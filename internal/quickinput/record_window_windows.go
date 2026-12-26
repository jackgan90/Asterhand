//go:build windows

package quickinput

import (
	"image"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

func (r *recordingSession) prepareWindow(s *nativeSurface) bool {
	hwnd := s.hwnd.Load()
	// Fail closed if the floating window cannot be excluded. On older
	// systems WDA_MONITOR alone can replace the underlying content with black.
	set := uiDLL.NewProc("SetWindowDisplayAffinity")
	var affinity uint32
	if ok, _, _ := set.Call(hwnd, wdaExcludeFromCapture); ok == 0 {
		return false
	}
	ok, _, _ := uiDLL.NewProc("GetWindowDisplayAffinity").Call(hwnd, uintptr(unsafe.Pointer(&affinity)))
	if ok == 0 || affinity != wdaExcludeFromCapture {
		return false
	}
	if !placeRecordingWindow(s, r.plan, false) {
		return false
	}
	r.border = recordingBorder(s, r.plan)
	return true
}

func (r *recordingSession) detach(s *nativeSurface) {
	r.cancel()
	r.closeBorder()
	setPreviewFrame(s.hwnd.Load(), false)
	uiDLL.NewProc("SetWindowDisplayAffinity").Call(s.hwnd.Load(), 0)
}

func (r *recordingSession) closeBorder() {
	if r.border != 0 {
		uiDLL.NewProc("DestroyWindow").Call(r.border)
		r.border = 0
	}
}

func recordPlacement(p recordingPlan, work image.Rectangle, dpi uint32, preview bool) image.Rectangle {
	px := func(dip int) int { return (dip*int(dpi) + baseDPI - 1) / baseDPI }
	margin := px(8)
	w, h := px(436), px(54)
	if preview {
		w, h = px(820), px(584)
	}
	w, h = min(w, work.Dx()-2*margin), min(h, work.Dy()-2*margin)
	if w <= 0 || h <= 0 {
		return image.Rectangle{}
	}
	x := (p.rect.Min.X + p.rect.Max.X - w) / 2
	y := p.rect.Max.Y + margin
	if preview {
		x, y = work.Min.X+(work.Dx()-w)/2, work.Min.Y+(work.Dy()-h)/2
	} else if y+h+margin > work.Max.Y {
		y = p.rect.Min.Y - margin - h
		if y < work.Min.Y+margin {
			y = p.rect.Max.Y - h - margin
		}
	}
	x = max(work.Min.X+margin, min(x, work.Max.X-w-margin))
	y = max(work.Min.Y+margin, min(y, work.Max.Y-h-margin))
	return image.Rect(x, y, x+w, y+h)
}

func setPreviewFrame(hwnd uintptr, preview bool) {
	current, _, _ := uiDLL.NewProc("GetWindowLongPtrW").Call(hwnd, gwlStyle)
	next := current &^ uintptr(wsThickFrame)
	if preview {
		next |= wsThickFrame
	}
	if next != current {
		uiDLL.NewProc("SetWindowLongPtrW").Call(hwnd, gwlStyle, next)
		uiDLL.NewProc("SetWindowPos").Call(hwnd, 0, 0, 0, 0, 0, swpNoSize|swpNoMove|swpNoZOrder|swpNoActivate|swpFrameChanged)
	}
}

func placeRecordingWindow(s *nativeSurface, p recordingPlan, preview bool) bool {
	pt := uint64(uint32(p.rect.Min.X)) | uint64(uint32(p.rect.Min.Y))<<32
	id, _, _ := uiDLL.NewProc("MonitorFromPoint").Call(uintptr(pt), 0)
	m, ok := monitorDetails(id)
	if !ok {
		return false
	}
	work := image.Rect(int(m.work.Left), int(m.work.Top), int(m.work.Right), int(m.work.Bottom))
	b := recordPlacement(p, work, m.dpi, preview)
	if b.Empty() {
		return false
	}
	s.placing = true
	defer func() { s.placing = false }()
	hwnd := s.hwnd.Load()
	setPreviewFrame(hwnd, preview)
	okSet, _, _ := uiDLL.NewProc("SetWindowPos").Call(hwnd, hwndTopmost, uintptr(b.Min.X), uintptr(b.Min.Y), uintptr(b.Dx()), uintptr(b.Dy()), swpNoActivate)
	return okSet != 0
}

// Use the current window's monitor, which can differ from the captured region.
// Keep its size and position unless an edge falls outside the work area.
func recordingVisibleBounds(b, work windowBounds) windowBounds {
	width := min(b.Right-b.Left, work.Right-work.Left)
	height := min(b.Bottom-b.Top, work.Bottom-work.Top)
	if width <= 0 || height <= 0 {
		return b
	}
	x := max(work.Left, min(b.Left, work.Right-width))
	y := max(work.Top, min(b.Top, work.Bottom-height))
	return windowBounds{x, y, x + width, y + height}
}

func fitRecordingWindow(s *nativeSurface) {
	if s.placing || s.closing {
		return
	}
	hwnd := s.hwnd.Load()
	var current nativeRect
	if ok, _, _ := uiDLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&current))); ok == 0 {
		return
	}
	id, _, _ := uiDLL.NewProc("MonitorFromWindow").Call(hwnd, 2) // MONITOR_DEFAULTTONEAREST
	m, ok := monitorDetails(id)
	if !ok {
		return
	}
	b := recordingVisibleBounds(current, m.work)
	if b == current {
		return
	}
	s.placing = true
	defer func() { s.placing = false }()
	// Preserve Z order, focus, capture exclusion and the current WebView document.
	uiDLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(b.Left), uintptr(b.Top),
		uintptr(b.Right-b.Left), uintptr(b.Bottom-b.Top), swpNoActivate|swpNoZOrder)
}

// Only an explicit global hotkey can request activation. A native Save As
// dialog owns focus while saving, and must not be covered by its parent.
func (r *recordingSession) reveal(s *nativeSurface) {
	if s.closing || s.capture.hidden || s.capture.closed || r.ctx.Err() != nil || r.phase == "saving" {
		return
	}
	hwnd := s.hwnd.Load()
	if minimized, _, _ := uiDLL.NewProc("IsIconic").Call(hwnd); minimized != 0 {
		uiDLL.NewProc("ShowWindow").Call(hwnd, 9) // SW_RESTORE
	}
	fitRecordingWindow(s)
	uiDLL.NewProc("SetForegroundWindow").Call(hwnd)
	if captureForeground() == hwnd && s.controller != nil {
		_ = s.controller.call(wv2ControllerMoveFocus, 0)
	}
}

func (r *recordingSession) windowEvent(s *nativeSurface, hwnd uintptr, msg uint32, w, l uintptr) bool {
	switch msg {
	case wmActivateApp, wmNCCalcSize: // Deactivation must not cancel a recording. Keep full client area.
		return true
	case wmExitSizeMove: // Allow free dragging, then keep the decision reachable.
		if r.confirming {
			fitRecordingWindow(s)
		}
		return false
	case wmGetMinMaxInfo:
		if r.result.url == "" || l == 0 {
			return false
		}
		var info *struct{ Reserved, MaxSize, MaxPosition, MinTrack, MaxTrack nativePoint }
		*(*uintptr)(unsafe.Pointer(&info)) = l
		dpi, _, _ := uiDLL.NewProc("GetDpiForWindow").Call(hwnd)
		info.MinTrack = nativePoint{scaled(460, uint32(dpi)), scaled(332, uint32(dpi))}
		return true
	case wmDPIChanged: // The user may drag the toolbar onto another monitor.
		if !s.placing && l != 0 {
			var b *nativeRect
			*(*uintptr)(unsafe.Pointer(&b)) = l
			uiDLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(b.Left), uintptr(b.Top), uintptr(b.Right-b.Left), uintptr(b.Bottom-b.Top), swpNoActivate|swpNoZOrder)
		}
		return true
	case wmDisplayChange:
		if r.result.url != "" {
			fitRecordingWindow(s)
		}
		if !r.displayChanged {
			r.displayChanged = true
			if r.phase == "starting" {
				s.capture.resetRecording(s, "device")
			} else if r.result.url == "" {
				r.control("stop")
			} else if r.phase == "preview" {
				s.capture.recordReply(s, "preview", "device")
			}
		}
		return true
	}
	return false
}

var borderClass sync.Once
var recordingClassName, _ = windows.UTF16PtrFromString("Asterhand.RecordingBorder")

// A narrow click-through ring outside the exact crop, owned by the same UI
// thread. A full monitor already has a system capture outline.
func recordingBorder(s *nativeSurface, p recordingPlan) uintptr {
	if p.rect == p.display.bounds() {
		return 0
	}
	borderClass.Do(func() {
		brush, _, _ := captureGDI.NewProc("CreateSolidBrush").Call(0xdbb62b)
		cls := nativeWindowClass{Procedure: uiDLL.NewProc("DefWindowProcW").Addr(), Instance: s.instance, ClassName: recordingClassName, Background: brush}
		cls.Size = uint32(unsafe.Sizeof(cls))
		uiDLL.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls)))
	})
	const exStyle = wsExNoActivate | wsExToolWindow | wsExTransparent | wsExLayered | wsExTopmost
	d := max(2, int(scaled(2, p.display.DPI)))
	b := p.rect.Inset(-d)
	hwnd, _, _ := uiDLL.NewProc("CreateWindowExW").Call(exStyle, uintptr(unsafe.Pointer(recordingClassName)), 0, wsPopup,
		uintptr(b.Min.X), uintptr(b.Min.Y), uintptr(b.Dx()), uintptr(b.Dy()), 0, 0, s.instance, 0)
	if hwnd == 0 {
		return 0
	}
	box := captureGDI.NewProc("CreateRectRgn")
	ring, _, _ := box.Call(0, 0, uintptr(b.Dx()), uintptr(b.Dy()))
	inner, _, _ := box.Call(uintptr(d), uintptr(d), uintptr(b.Dx()-d), uintptr(b.Dy()-d))
	defer captureGDI.NewProc("DeleteObject").Call(inner)
	ok, _, _ := captureGDI.NewProc("CombineRgn").Call(ring, ring, inner, 4)
	var applied uintptr
	if ok != 0 {
		applied, _, _ = uiDLL.NewProc("SetWindowRgn").Call(hwnd, ring, 1)
	}
	if applied == 0 {
		captureGDI.NewProc("DeleteObject").Call(ring)
		uiDLL.NewProc("DestroyWindow").Call(hwnd)
		return 0
	}
	uiDLL.NewProc("SetLayeredWindowAttributes").Call(hwnd, 0, 208, lwaAlpha)
	uiDLL.NewProc("SetWindowDisplayAffinity").Call(hwnd, wdaExcludeFromCapture)
	uiDLL.NewProc("ShowWindow").Call(hwnd, 4)
	// Keep the control above the transparent border even at its initial position.
	uiDLL.NewProc("SetWindowPos").Call(s.hwnd.Load(), hwndTopmost, 0, 0, 0, 0, swpNoSize|swpNoMove|swpNoActivate)
	return hwnd
}
