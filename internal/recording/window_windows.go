//go:build windows

package recording

import (
	"image"
	"sync"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

func foregroundWindow() uintptr {
	hwnd, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
	return hwnd
}

func (r *Session) PrepareWindow(s *webviewhost.Surface) bool {
	hwnd := s.HWND()
	// Fail closed if the floating window cannot be excluded. On older
	// systems WDA_MONITOR alone can replace the underlying content with black.
	set := webviewhost.User32DLL.NewProc("SetWindowDisplayAffinity")
	var affinity uint32
	if ok, _, _ := set.Call(hwnd, webviewhost.WdaExcludeFromCapture); ok == 0 {
		return false
	}
	ok, _, _ := webviewhost.User32DLL.NewProc("GetWindowDisplayAffinity").Call(hwnd, uintptr(unsafe.Pointer(&affinity)))
	if ok == 0 || affinity != webviewhost.WdaExcludeFromCapture {
		return false
	}
	if !PlaceWindow(s, r.plan, false) {
		return false
	}
	r.border = recordingBorder(s, r.plan)
	return true
}

func (r *Session) Detach(s *webviewhost.Surface) {
	r.Cancel()
	r.CloseBorder()
	SetPreviewFrame(s.HWND(), false)
	webviewhost.User32DLL.NewProc("SetWindowDisplayAffinity").Call(s.HWND(), 0)
}

func (r *Session) CloseBorder() {
	if r.border != 0 {
		webviewhost.User32DLL.NewProc("DestroyWindow").Call(r.border)
		r.border = 0
	}
}

func RecordPlacement(p Plan, work image.Rectangle, dpi uint32, preview bool) image.Rectangle {
	px := func(dip int) int { return (dip*int(dpi) + webviewhost.BaseDPI - 1) / webviewhost.BaseDPI }
	margin := px(8)
	w, h := px(436), px(54)
	if preview {
		w, h = px(820), px(584)
	}
	w, h = min(w, work.Dx()-2*margin), min(h, work.Dy()-2*margin)
	if w <= 0 || h <= 0 {
		return image.Rectangle{}
	}
	x := (p.Rect.Min.X + p.Rect.Max.X - w) / 2
	y := p.Rect.Max.Y + margin
	if preview {
		x, y = work.Min.X+(work.Dx()-w)/2, work.Min.Y+(work.Dy()-h)/2
	} else if y+h+margin > work.Max.Y {
		y = p.Rect.Min.Y - margin - h
		if y < work.Min.Y+margin {
			y = p.Rect.Max.Y - h - margin
		}
	}
	x = max(work.Min.X+margin, min(x, work.Max.X-w-margin))
	y = max(work.Min.Y+margin, min(y, work.Max.Y-h-margin))
	return image.Rect(x, y, x+w, y+h)
}

func SetPreviewFrame(hwnd uintptr, preview bool) {
	current, _, _ := webviewhost.User32DLL.NewProc("GetWindowLongPtrW").Call(hwnd, webviewhost.GwlStyle)
	next := current &^ uintptr(webviewhost.WsThickFrame)
	if preview {
		next |= webviewhost.WsThickFrame
	}
	if next != current {
		webviewhost.User32DLL.NewProc("SetWindowLongPtrW").Call(hwnd, webviewhost.GwlStyle, next)
		webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, 0, 0, 0, 0, webviewhost.SwpNoSize|webviewhost.SwpNoMove|webviewhost.SwpNoZOrder|webviewhost.SwpNoActivate|webviewhost.SwpFrameChanged)
	}
}

func PlaceWindow(s *webviewhost.Surface, p Plan, preview bool) bool {
	pt := uint64(uint32(p.Rect.Min.X)) | uint64(uint32(p.Rect.Min.Y))<<32
	id, _, _ := webviewhost.User32DLL.NewProc("MonitorFromPoint").Call(uintptr(pt), 0)
	m, ok := webviewhost.MonitorDetails(id)
	if !ok {
		return false
	}
	work := image.Rect(int(m.Work.Left), int(m.Work.Top), int(m.Work.Right), int(m.Work.Bottom))
	b := RecordPlacement(p, work, m.DPI, preview)
	if b.Empty() {
		return false
	}
	s.SetPlacing(true)
	defer s.SetPlacing(false)
	hwnd := s.HWND()
	SetPreviewFrame(hwnd, preview)
	okSet, _, _ := webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, webviewhost.HwndTopmost, uintptr(b.Min.X), uintptr(b.Min.Y), uintptr(b.Dx()), uintptr(b.Dy()), webviewhost.SwpNoActivate)
	return okSet != 0
}

// VisibleBounds clamps a recording window into the work area while preserving
// its dimensions whenever possible.
func VisibleBounds(b, work webviewhost.WindowBounds) webviewhost.WindowBounds {
	width := min(b.Right-b.Left, work.Right-work.Left)
	height := min(b.Bottom-b.Top, work.Bottom-work.Top)
	if width <= 0 || height <= 0 {
		return b
	}
	x := max(work.Left, min(b.Left, work.Right-width))
	y := max(work.Top, min(b.Top, work.Bottom-height))
	return webviewhost.WindowBounds{Left: x, Top: y, Right: x + width, Bottom: y + height}
}

func FitWindow(s *webviewhost.Surface) {
	if s.Placing() || s.Closing() {
		return
	}
	hwnd := s.HWND()
	var current webviewhost.NativeRect
	if ok, _, _ := webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&current))); ok == 0 {
		return
	}
	id, _, _ := webviewhost.User32DLL.NewProc("MonitorFromWindow").Call(hwnd, 2) // MONITOR_DEFAULTTONEAREST
	m, ok := webviewhost.MonitorDetails(id)
	if !ok {
		return
	}
	b := VisibleBounds(current, m.Work)
	if b == current {
		return
	}
	s.SetPlacing(true)
	defer s.SetPlacing(false)
	// Preserve Z order, focus, capture exclusion and the current WebView document.
	webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(b.Left), uintptr(b.Top),
		uintptr(b.Right-b.Left), uintptr(b.Bottom-b.Top), webviewhost.SwpNoActivate|webviewhost.SwpNoZOrder)
}

// Reveal brings the recording toolbar/preview to the foreground on an explicit
// global hotkey unless a native Save As dialog currently owns focus.
func (r *Session) Reveal(s *webviewhost.Surface, active bool) {
	if s.Closing() || !active || r.ctx == nil || r.ctx.Err() != nil || r.phase == "saving" {
		return
	}
	hwnd := s.HWND()
	if minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(hwnd); minimized != 0 {
		webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 9) // SW_RESTORE
	}
	FitWindow(s)
	webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(hwnd)
	if foregroundWindow() == hwnd && s.Controller() != nil {
		_ = s.Controller().Call(webviewhost.Wv2ControllerMoveFocus, 0)
	}
}

func (r *Session) WindowEvent(s *webviewhost.Surface, host Host, hwnd uintptr, msg uint32, w, l uintptr) bool {
	switch msg {
	case webviewhost.WmActivateApp, webviewhost.WmNCCalcSize: // Deactivation must not cancel a recording. Keep full client area.
		return true
	case webviewhost.WmExitSizeMove: // Allow free dragging, then keep the decision reachable.
		if r.confirming {
			FitWindow(s)
		}
		return false
	case webviewhost.WmGetMinMaxInfo:
		if r.result.URL == "" || l == 0 {
			return false
		}
		var info *struct{ Reserved, MaxSize, MaxPosition, MinTrack, MaxTrack webviewhost.NativePoint }
		*(*uintptr)(unsafe.Pointer(&info)) = l
		dpi, _, _ := webviewhost.User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
		info.MinTrack = webviewhost.NativePoint{X: webviewhost.Scaled(460, uint32(dpi)), Y: webviewhost.Scaled(332, uint32(dpi))}
		return true
	case webviewhost.WmDPIChanged: // The user may drag the toolbar onto another monitor.
		if !s.Placing() && l != 0 {
			var b *webviewhost.NativeRect
			*(*uintptr)(unsafe.Pointer(&b)) = l
			webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(b.Left), uintptr(b.Top), uintptr(b.Right-b.Left), uintptr(b.Bottom-b.Top), webviewhost.SwpNoActivate|webviewhost.SwpNoZOrder)
		}
		return true
	case webviewhost.WmDisplayChange:
		if r.result.URL != "" {
			FitWindow(s)
		}
		if !r.displayChanged {
			r.displayChanged = true
			if r.phase == "starting" {
				r.Reset(s, host, "device")
			} else if r.result.URL == "" {
				r.Control("stop")
			} else if r.phase == "preview" {
				r.Reply(s, host, "preview", "device")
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
func recordingBorder(s *webviewhost.Surface, p Plan) uintptr {
	if p.Rect == p.Display.Bounds() {
		return 0
	}
	borderClass.Do(func() {
		brush, _, _ := webviewhost.Gdi32DLL.NewProc("CreateSolidBrush").Call(0xdbb62b)
		cls := webviewhost.NativeWindowClass{
			Procedure:  webviewhost.User32DLL.NewProc("DefWindowProcW").Addr(),
			Instance:   s.Instance(),
			ClassName:  recordingClassName,
			Background: brush,
		}
		cls.Size = uint32(unsafe.Sizeof(cls))
		webviewhost.User32DLL.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls)))
	})
	const exStyle = webviewhost.WsExNoActivate | webviewhost.WsExToolWindow | webviewhost.WsExTransparent | webviewhost.WsExLayered | webviewhost.WsExTopmost
	d := max(2, int(webviewhost.Scaled(2, p.Display.DPI)))
	b := p.Rect.Inset(-d)
	hwnd, _, _ := webviewhost.User32DLL.NewProc("CreateWindowExW").Call(exStyle, uintptr(unsafe.Pointer(recordingClassName)), 0, webviewhost.WsPopup,
		uintptr(b.Min.X), uintptr(b.Min.Y), uintptr(b.Dx()), uintptr(b.Dy()), 0, 0, s.Instance(), 0)
	if hwnd == 0 {
		return 0
	}
	box := webviewhost.Gdi32DLL.NewProc("CreateRectRgn")
	ring, _, _ := box.Call(0, 0, uintptr(b.Dx()), uintptr(b.Dy()))
	inner, _, _ := box.Call(uintptr(d), uintptr(d), uintptr(b.Dx()-d), uintptr(b.Dy()-d))
	defer webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(inner)
	ok, _, _ := webviewhost.Gdi32DLL.NewProc("CombineRgn").Call(ring, ring, inner, 4)
	var applied uintptr
	if ok != 0 {
		applied, _, _ = webviewhost.User32DLL.NewProc("SetWindowRgn").Call(hwnd, ring, 1)
	}
	if applied == 0 {
		webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(ring)
		webviewhost.User32DLL.NewProc("DestroyWindow").Call(hwnd)
		return 0
	}
	webviewhost.User32DLL.NewProc("SetLayeredWindowAttributes").Call(hwnd, 0, 208, webviewhost.LwaAlpha)
	webviewhost.User32DLL.NewProc("SetWindowDisplayAffinity").Call(hwnd, webviewhost.WdaExcludeFromCapture)
	webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 4)
	// Keep the control above the transparent border even at its initial position.
	webviewhost.User32DLL.NewProc("SetWindowPos").Call(s.HWND(), webviewhost.HwndTopmost, 0, 0, 0, 0, webviewhost.SwpNoSize|webviewhost.SwpNoMove|webviewhost.SwpNoActivate)
	return hwnd
}
