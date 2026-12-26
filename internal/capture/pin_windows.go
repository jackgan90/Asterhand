//go:build windows

package capture

import (
	"context"
	"fmt"
	"image"
	"math"
	"runtime"
	"slices"
	"sync"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

var pinWindows sync.Map
var pinProcedure = windows.NewCallback(pinWindowProc)

const (
	pinClassPrefix        = "Asterhand.Pin."
	pinBorderWidth        = 2        // Physical pixels, independent of image zoom.
	PinBorderColor        = 0xf5bd52 // GDI COLORREF for #52BDF5.
	PinFocusedBorderColor = 0xffea9a // GDI COLORREF for #9AEAFF.
)

type pinEvent struct {
	pin    *pinWindow
	action string
}

type pinCollection struct {
	ctx    context.Context
	events chan pinEvent
	// The host owns the list in creation order. Window threads also consult
	// it when handing off focus, before their WM_CLOSE destroys the frame.
	mu      sync.Mutex
	windows []*pinWindow
}

func newPinCollection(ctx context.Context) pinCollection {
	return pinCollection{ctx: ctx, events: make(chan pinEvent, 32)}
}

func (pins *pinCollection) add(data []byte, at image.Point, center bool) string {
	bounds, ok := PNGBounds(data)
	if !ok {
		return "quickinput.capture.native.invalid"
	}
	used := bounds.Dx() * bounds.Dy() * 4
	for _, p := range pins.windows {
		used += len(p.dib) - 40
	}
	if len(pins.windows) >= 12 || used > 256<<20 {
		return "quickinput.capture.native.pin_limit"
	}
	dib := PNGDIB(data)
	if dib == nil {
		return "quickinput.capture.native.invalid"
	}
	p := &pinWindow{pins: pins, png: data, dib: dib, source: bounds.Size(), opacity: 100, pos: at}
	ready := make(chan bool, 1)
	go p.run(ready, center)
	if !<-ready {
		return "quickinput.capture.native.unavailable"
	}
	return ""
}

func (pins *pinCollection) register(p *pinWindow) {
	pins.mu.Lock()
	defer pins.mu.Unlock()
	pins.windows = append(pins.windows, p)
}

func (pins *pinCollection) remove(p *pinWindow) {
	pins.mu.Lock()
	defer pins.mu.Unlock()
	if i := slices.Index(pins.windows, p); i >= 0 {
		pins.windows = slices.Delete(pins.windows, i, i+1)
	}
}

// Skip pins awaiting their closed event, including all pins in a bulk close.
// Never call into a different UI thread while holding the collection lock.
func (pins *pinCollection) beginClose(p *pinWindow) *pinWindow {
	pins.mu.Lock()
	defer pins.mu.Unlock()
	if p.closing {
		return nil
	}
	p.closing = true
	i := slices.Index(pins.windows, p)
	if i < 0 {
		return nil
	}
	n := len(pins.windows)
	for step := 1; step < n; step++ {
		if previous := pins.windows[(i+n-step)%n]; !previous.closing {
			return previous
		}
	}
	return nil
}

func (pins *pinCollection) closeAll() {
	pins.mu.Lock()
	for _, p := range pins.windows {
		p.closing = true
	}
	pins.mu.Unlock()
	for _, p := range pins.windows {
		p.requestClose()
	}
}

type pinWindow struct {
	pins                      *pinCollection
	closing                   bool // protected by pins.mu
	png, dib                  []byte
	hwnd, picture, hitArea    uintptr
	framedSize                image.Point
	source, pos, grab         image.Point
	dragging, placing, locked bool
	menuOpen                  bool
	scale                     float64
	opacity                   int
}

func (p *pinWindow) requestClose() {
	webviewhost.User32DLL.NewProc("PostMessageW").Call(p.hwnd, webviewhost.WmClose, 0, 0)
}

func (p *pinWindow) emit(action string) {
	select {
	case p.pins.events <- pinEvent{p, action}:
	case <-p.pins.ctx.Done():
	}
}

func (p *pinWindow) run(ready chan<- bool, center bool) {
	runtime.LockOSThread()
	instance, _, _ := webviewhost.Kernel32DLL.NewProc("GetModuleHandleW").Call(0)
	name, _ := windows.UTF16PtrFromString(fmt.Sprintf("%s%d", pinClassPrefix, webviewhost.NextWindowSequence()))
	cursor, _, _ := webviewhost.User32DLL.NewProc("LoadCursorW").Call(0, 32512)
	cls := webviewhost.NativeWindowClass{Instance: instance, ClassName: name, Procedure: pinProcedure, Cursor: cursor}
	cls.Size = uint32(unsafe.Sizeof(cls))
	if ok, _, _ := webviewhost.User32DLL.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls))); ok == 0 {
		ready <- false
		return
	}
	defer webviewhost.User32DLL.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(name)), instance)
	if !p.createWindows(instance, name) {
		ready <- false
		return
	}
	defer pinWindows.Delete(p.hwnd)
	defer pinWindows.Delete(p.picture)
	defer pinWindows.Delete(p.hitArea)
	webviewhost.WtsDLL.NewProc("WTSRegisterSessionNotification").Call(p.hwnd, 0)
	area := pinWorkArea(p.pos)
	p.scale = p.fit(area)
	if center {
		p.pos = area.Min.Add(area.Size().Sub(p.size()).Div(2))
	}
	p.keepFrameInside(area)
	if !p.place(true) || !p.show() {
		webviewhost.User32DLL.NewProc("DestroyWindow").Call(p.hwnd)
		ready <- false
		return
	}
	// Activate only on creation. Session unlock also calls show() and must
	// leave focus with the application the user was working in.
	p.pins.register(p)
	webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(p.hwnd)
	ready <- true
	var msg webviewhost.NativeMessage
	for {
		result, _, _ := webviewhost.User32DLL.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) <= 0 {
			break
		}
		webviewhost.User32DLL.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
		webviewhost.User32DLL.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
	}
	p.emit("closed")
}

func pinWorkArea(at image.Point) image.Rectangle {
	point := uint64(uint32(at.X)) | uint64(uint32(at.Y))<<32
	mon, _, _ := webviewhost.User32DLL.NewProc("MonitorFromPoint").Call(uintptr(point), 2)
	m, ok := webviewhost.MonitorDetails(mon)
	if !ok {
		return image.Rect(0, 0, 800, 600)
	}
	return image.Rect(int(m.Work.Left), int(m.Work.Top), int(m.Work.Right), int(m.Work.Bottom))
}

func (p *pinWindow) fit(area image.Rectangle) float64 {
	area = area.Inset(pinBorderWidth)
	return min(1.0, float64(area.Dx())/float64(p.source.X), float64(area.Dy())/float64(p.source.Y))
}

func (p *pinWindow) size() image.Point {
	return image.Pt(max(1, int(math.Round(float64(p.source.X)*p.scale))), max(1, int(math.Round(float64(p.source.Y)*p.scale))))
}

func (p *pinWindow) windowBounds() image.Rectangle {
	bounds := image.Rectangle{Min: p.pos, Max: p.pos.Add(p.size())}
	return bounds.Inset(-pinBorderWidth)
}

func (p *pinWindow) keepFrameInside(area image.Rectangle) {
	bounds := p.windowBounds()
	p.pos.X += max(0, area.Min.X-bounds.Min.X) - max(0, bounds.Max.X-area.Max.X)
	p.pos.Y += max(0, area.Min.Y-bounds.Min.Y) - max(0, bounds.Max.Y-area.Max.Y)
}

func (p *pinWindow) zoom(at image.Point, scale float64) {
	old := p.scale
	p.scale = min(4.0, 16384/float64(max(p.source.X, p.source.Y)), max(.1, scale))
	var area image.Rectangle
	if scale == 0 {
		area = pinWorkArea(at)
		p.scale = p.fit(area)
	}
	offset := at.Sub(p.pos)
	p.pos = at.Sub(image.Pt(int(math.Round(float64(offset.X)*p.scale/old)), int(math.Round(float64(offset.Y)*p.scale/old))))
	if scale == 0 {
		p.keepFrameInside(area)
	}
	p.place(true)
}

func (p *pinWindow) place(clamp bool) bool {
	if p.placing {
		return true
	}
	p.placing = true
	defer func() { p.placing = false }()
	size := p.size()
	if clamp {
		area := pinWorkArea(p.pos.Add(size.Div(2)))
		visible := image.Pt(min(40, size.X), min(24, size.Y))
		p.pos.X = min(area.Max.X-visible.X, max(area.Min.X+visible.X-size.X, p.pos.X))
		p.pos.Y = min(area.Max.Y-visible.Y, max(area.Min.Y+visible.Y-size.Y, p.pos.Y))
	}
	return p.positionWindows()
}

func (p *pinWindow) focused() bool {
	focus, _, _ := webviewhost.User32DLL.NewProc("GetFocus").Call()
	foreground, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
	return !p.locked && focus == p.hwnd && foreground == p.hwnd
}

func (p *pinWindow) paint(hwnd uintptr) {
	var ps webviewhost.PaintStruct
	dc, _, _ := webviewhost.User32DLL.NewProc("BeginPaint").Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer webviewhost.User32DLL.NewProc("EndPaint").Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hwnd == p.hwnd {
		p.drawFrame(dc, p.focused())
	} else if hwnd == p.picture {
		p.drawImage(dc)
	}
}

func (p *pinWindow) drawImage(dc uintptr) {
	size := p.size()
	webviewhost.Gdi32DLL.NewProc("SetStretchBltMode").Call(dc, 4)
	webviewhost.Gdi32DLL.NewProc("SetBrushOrgEx").Call(dc, 0, 0, 0)
	webviewhost.Gdi32DLL.NewProc("StretchDIBits").Call(dc, 0, 0, uintptr(size.X), uintptr(size.Y), 0, 0, uintptr(p.source.X), uintptr(p.source.Y),
		uintptr(unsafe.Pointer(&p.dib[40])), uintptr(unsafe.Pointer(&p.dib[0])), 0, webviewhost.SrcCopy)
}

func (p *pinWindow) drawFrame(dc uintptr, focused bool) {
	size := p.size()
	brush, _, _ := webviewhost.Gdi32DLL.NewProc("GetStockObject").Call(18) // DC_BRUSH
	color := uintptr(PinBorderColor)
	if focused {
		color = PinFocusedBorderColor
	}
	webviewhost.Gdi32DLL.NewProc("SetDCBrushColor").Call(dc, color)
	frame := webviewhost.User32DLL.NewProc("FrameRect")
	for i := range pinBorderWidth {
		rect := webviewhost.NativeRect{Left: int32(i), Top: int32(i),
			Right: int32(size.X + 2*pinBorderWidth - i), Bottom: int32(size.Y + 2*pinBorderWidth - i)}
		frame.Call(dc, uintptr(unsafe.Pointer(&rect)), brush)
	}
}

func (p *pinWindow) dragOffset(hwnd, lParam uintptr) image.Point {
	point := image.Pt(int(int16(lParam)), int(int16(lParam>>16)))
	if hwnd == p.hwnd {
		return point.Sub(image.Pt(pinBorderWidth, pinBorderWidth))
	}
	return point
}

func pinWindowProc(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	value, found := pinWindows.Load(hwnd)
	if !found {
		return webviewhost.DefaultWindowEvent(hwnd, msg, w, l)
	}
	p := value.(*pinWindow)
	switch msg {
	case webviewhost.WmPaint:
		p.paint(hwnd)
	case webviewhost.WmClose: // Destroying the frame also closes both owned windows.
		if previous := p.pins.beginClose(p); previous != nil && p.focused() {
			webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(previous.hwnd)
		}
		webviewhost.User32DLL.NewProc("DestroyWindow").Call(p.hwnd)
	case webviewhost.WmSetFocus, webviewhost.WmKillFocus:
		webviewhost.User32DLL.NewProc("InvalidateRect").Call(p.hwnd, 0, 0)
	case webviewhost.WmMouseActivate: // Button presses explicitly activate the frame.
		return webviewhost.MaNoActivate
	case webviewhost.WmKeyDown: // Ignore auto-repeat and leave menus their Escape.
		if w != webviewhost.VkEscape {
			return webviewhost.DefaultWindowEvent(hwnd, msg, w, l)
		}
		if hwnd == p.hwnd && l&(1<<30) == 0 && !p.menuOpen && p.focused() {
			p.requestClose()
		}
	case webviewhost.WmLButtonDown, webviewhost.WmRButtonDown:
		webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(p.hwnd)
		if msg == webviewhost.WmRButtonDown {
			break
		}
		p.grab = p.dragOffset(hwnd, l)
		p.dragging = true
		webviewhost.User32DLL.NewProc("SetCapture").Call(hwnd)
	case webviewhost.WmMouseMove:
		if p.dragging && w&1 != 0 {
			p.pos = p.pos.Add(p.dragOffset(hwnd, l).Sub(p.grab))
			p.place(false)
		}
	case webviewhost.WmLButtonUp, webviewhost.WmCaptureChanged:
		if p.dragging {
			p.dragging = false
			webviewhost.User32DLL.NewProc("ReleaseCapture").Call()
			p.place(true)
		}
	case webviewhost.WmMouseWheel:
		delta := int(int16(w >> 16))
		if w&8 != 0 {
			p.setOpacity(p.opacity + 5*delta/120)
		} else {
			p.zoom(cursorPoint(), p.scale*math.Pow(1.1, float64(delta)/120))
		}
	case webviewhost.WmRButtonUp:
		p.menu(cursorPoint())
	case webviewhost.WmDisplayChange, webviewhost.WmDPIChanged:
		if hwnd == p.hwnd {
			p.place(true)
		}
	case webviewhost.WmWTSSessionChange:
		switch w {
		case 2, 4, 6, 7:
			p.locked = true
			webviewhost.User32DLL.NewProc("EndMenu").Call()
			webviewhost.User32DLL.NewProc("ShowWindow").Call(p.hitArea, 0)
			webviewhost.User32DLL.NewProc("ShowWindow").Call(p.picture, 0)
			webviewhost.User32DLL.NewProc("ShowWindow").Call(p.hwnd, 0)
		case 1, 3, 8:
			p.locked = false
			p.place(true)
			p.show()
		}
	case webviewhost.WmDestroy:
		if hwnd == p.hwnd {
			webviewhost.WtsDLL.NewProc("WTSUnRegisterSessionNotification").Call(hwnd)
			webviewhost.User32DLL.NewProc("PostQuitMessage").Call(0)
		}
	default:
		return webviewhost.DefaultWindowEvent(hwnd, msg, w, l)
	}
	return 0
}
