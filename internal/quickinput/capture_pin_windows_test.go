//go:build windows

package quickinput

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"runtime"
	"slices"
	"testing"
	"time"
	"unsafe"
)

func TestCapturePinWindowBounds(t *testing.T) {
	area := image.Rect(-204, 30, 0, 134)
	p := pinWindow{source: image.Pt(400, 200), pos: area.Min, opacity: 50}
	p.scale = p.fit(area)
	p.keepFrameInside(area)
	if p.size() != image.Pt(200, 100) || p.pos != image.Pt(-202, 32) || p.windowBounds() != area {
		t.Fatalf("fit: image %v at %v, window %v", p.size(), p.pos, p.windowBounds())
	}
	for _, opacity := range []int{0, 5, 100} {
		p.opacity = opacity
		if p.size() != image.Pt(200, 100) || p.windowBounds() != area {
			t.Fatalf("opacity %d%%: image %v, window %v, want 200x100 inside %v", p.opacity, p.size(), p.windowBounds(), area)
		}
	}
	p.scale = 1
	if got := p.windowBounds(); got != image.Rect(-204, 30, 200, 234) {
		t.Fatalf("unexpected restored window %v", got)
	}
}

func TestCapturePinBorderPixels(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	img.SetRGBA(1, 0, color.RGBA{G: 255, A: 255})
	img.SetRGBA(0, 1, color.RGBA{B: 255, A: 255})
	img.SetRGBA(1, 1, color.RGBA{R: 255, G: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	dib := pngDIB(buf.Bytes())
	p := pinWindow{png: bytes.Clone(buf.Bytes()), dib: bytes.Clone(dib), source: img.Bounds().Size(), scale: 1, opacity: 100}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dc, _, _ := captureGDI.NewProc("CreateCompatibleDC").Call(0)
	if dc == 0 {
		t.Fatal("CreateCompatibleDC")
	}
	defer captureGDI.NewProc("DeleteDC").Call(dc)
	var header [40]byte
	dibHeader(header[:], 6, -6)
	var bits uintptr
	bitmap, _, _ := captureGDI.NewProc("CreateDIBSection").Call(dc, uintptr(unsafe.Pointer(&header[0])), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 {
		t.Fatal("CreateDIBSection")
	}
	defer captureGDI.NewProc("DeleteObject").Call(bitmap)
	old, _, _ := captureGDI.NewProc("SelectObject").Call(dc, bitmap)
	if old == 0 || old == ^uintptr(0) {
		t.Fatal("SelectObject")
	}
	defer captureGDI.NewProc("SelectObject").Call(dc, old)

	getPixel := captureGDI.NewProc("GetPixel")
	checkPixel := func(x, y int, want color.RGBA) {
		t.Helper()
		// GetPixel returns a COLORREF with red in the low byte.
		got, _, _ := getPixel.Call(dc, uintptr(x), uintptr(y))
		if got != uintptr(want.R)|uintptr(want.G)<<8|uintptr(want.B)<<16 {
			t.Fatalf("opacity %d%% pixel (%d,%d): COLORREF %#x, want RGB #%02x%02x%02x", p.opacity, x, y, got, want.R, want.G, want.B)
		}
	}
	p.drawImage(dc)
	for y := range 2 {
		for x := range 2 {
			checkPixel(x, y, img.RGBAAt(x, y))
		}
	}
	for _, opacity := range []int{100, 50, 0} {
		p.opacity = opacity
		if ok, _, _ := captureGDI.NewProc("PatBlt").Call(dc, 0, 0, 6, 6, 0x00000042); ok == 0 { // BLACKNESS
			t.Fatal("PatBlt")
		}
		for _, focused := range []bool{false, true, false} {
			p.drawFrame(dc, focused)
			border := color.RGBA{R: 0x52, G: 0xbd, B: 0xf5, A: 255}
			if focused {
				border = color.RGBA{R: 0x9a, G: 0xea, B: 0xff, A: 255}
			}
			for y := range 6 {
				for x := range 6 {
					want := border
					if image.Pt(x-2, y-2).In(img.Bounds()) {
						want = color.RGBA{A: 255}
					}
					checkPixel(x, y, want)
				}
			}
		}
	}
	if !bytes.Equal(p.dib, dib) || !bytes.Equal(p.png, buf.Bytes()) {
		t.Fatal("drawing the pin changed the clipboard image")
	}
}

func TestCaptureNativePinOpacity(t *testing.T) {
	requireNativeDesktop(t)
	img := image.NewGray(image.Rect(0, 0, 64, 40))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pins := newPinCollection(t.Context())
	if code := pins.add(buf.Bytes(), image.Pt(100, 100), true); code != "" {
		t.Fatal(code)
	}
	defer func() {
		pins.closeAll()
		select {
		case e := <-pins.events:
			if e.action != "closed" {
				t.Errorf("unexpected pin event %q", e.action)
			}
		case <-time.After(3 * time.Second):
			t.Error("pin did not close")
		}
	}()
	pin := pins.windows[0]
	frame, picture, hitArea := pin.hwnd, pin.picture, pin.hitArea
	for _, hwnd := range []uintptr{picture, hitArea} {
		if owner, _, _ := uiDLL.NewProc("GetWindow").Call(hwnd, 4); owner != frame || frame == 0 { // GW_OWNER
			t.Fatalf("popup %#x owner %#x, want frame %#x", hwnd, owner, frame)
		}
	}
	// Match the pin thread's coordinate system when reading window bounds.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dpi, _, _ := uiDLL.NewProc("GetWindowDpiAwarenessContext").Call(frame)
	previous, _, err := uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(dpi)
	if previous == 0 {
		t.Fatal("SetThreadDpiAwarenessContext", err)
	}
	defer uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(previous)
	bounds := func(hwnd uintptr) image.Rectangle {
		t.Helper()
		var r nativeRect
		if ok, _, err := uiDLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
			t.Fatal("GetWindowRect", err)
		}
		return image.Rect(int(r.Left), int(r.Top), int(r.Right), int(r.Bottom))
	}
	want := bounds(picture)
	if want.Size() != img.Bounds().Size() {
		t.Fatalf("initial image size %v, want %v", want.Size(), img.Bounds().Size())
	}
	checkBounds := func(opacity int) {
		t.Helper()
		if got := bounds(frame); got != want.Inset(-2) {
			t.Fatalf("opacity %d%%: frame %v, want %v", opacity, got, want.Inset(-2))
		}
		if pic, hit := bounds(picture), bounds(hitArea); pic != want || hit != want {
			t.Fatalf("opacity %d%%: picture %v, hit area %v, want %v", opacity, pic, hit, want)
		}
	}
	for _, step := range []struct {
		wheel, drag    uintptr
		ticks, opacity int
	}{
		{picture, 0, 0, 100},
		{picture, picture, -10, 50},
		{picture, picture, -5, 25},
		{picture, hitArea, -5, 0},
		{frame, 0, 1, 5},
		{frame, 0, 19, 100},
	} {
		if step.ticks != 0 {
			ctrlWheelPin(step.wheel, step.ticks)
		}
		checkBounds(step.opacity)
		checkPinWindowTarget(t, frame, picture, hitArea, step.opacity)
		checkPinFrameRegion(t, frame, want.Inset(-2).Size(), step.opacity)
		if show, _, _ := uiDLL.NewProc("IsWindowVisible").Call(hitArea); (show != 0) != (step.opacity == 0) {
			t.Fatalf("opacity %d%%: hit area visible=%v", step.opacity, show != 0)
		}
		visible, _, _ := uiDLL.NewProc("IsWindowVisible").Call(picture)
		var alpha byte
		var flags uint32
		ok, _, err := uiDLL.NewProc("GetLayeredWindowAttributes").Call(picture, 0, uintptr(unsafe.Pointer(&alpha)), uintptr(unsafe.Pointer(&flags)))
		if ok == 0 {
			t.Fatal("GetLayeredWindowAttributes", err)
		}
		if (visible != 0) != (step.opacity > 0) || flags&2 == 0 || alpha != byte(step.opacity*255/100) {
			t.Fatalf("opacity %d%%: picture visible=%v flags=%#x alpha=%d", step.opacity, visible != 0, flags, alpha)
		}
		if step.drag != 0 {
			want = dragPinFromCenter(t, step.drag, want, step.opacity)
			checkBounds(step.opacity)
		}
	}
}

func ctrlWheelPin(hwnd uintptr, ticks int) {
	w := uintptr(uint16(ticks*120))<<16 | 8 // MK_CONTROL
	uiDLL.NewProc("SendMessageW").Call(hwnd, 0x020a, w, 0)
}

func dragPinFromCenter(t *testing.T, target uintptr, rect image.Rectangle, opacity int) image.Rectangle {
	t.Helper()
	center := rect.Size().Div(2)
	screen := rect.Min.Add(center)
	point := uint64(uint32(screen.X)) | uint64(uint32(screen.Y))<<32
	hit, _, _ := uiDLL.NewProc("WindowFromPoint").Call(uintptr(point))
	if hit == 0 || hit != target {
		t.Fatalf("opacity %d%%: center %v hit %#x, want %#x", opacity, screen, hit, target)
	}
	// Cross the top edge to exercise negative client coordinates. Once the
	// window moves, the release point is back at its client center.
	delta := image.Pt(12, -24)
	client := func(p image.Point) uintptr { return uintptr(uint16(p.X)) | uintptr(uint16(p.Y))<<16 }
	send := uiDLL.NewProc("SendMessageW")
	send.Call(target, 0x0201, 1, client(center))            // WM_LBUTTONDOWN
	send.Call(target, 0x0200, 1, client(center.Add(delta))) // WM_MOUSEMOVE
	send.Call(target, 0x0202, 0, client(center))            // WM_LBUTTONUP
	return rect.Add(delta)
}

func checkPinFrameRegion(t *testing.T, frame uintptr, size image.Point, opacity int) {
	t.Helper()
	visible, _, _ := uiDLL.NewProc("IsWindowVisible").Call(frame)
	ex, _, _ := uiDLL.NewProc("GetWindowLongPtrW").Call(frame, ^uintptr(19)) // GWL_EXSTYLE
	if visible == 0 || ex&0x80000 != 0 {                                     // WS_EX_LAYERED
		t.Fatalf("opacity %d%%: frame visible=%v extended style=%#x", opacity, visible != 0, ex)
	}
	region, _, _ := captureGDI.NewProc("CreateRectRgn").Call(0, 0, 0, 0)
	if region == 0 {
		t.Fatal("CreateRectRgn")
	}
	defer captureGDI.NewProc("DeleteObject").Call(region)
	if ok, _, _ := uiDLL.NewProc("GetWindowRgn").Call(frame, region); ok == 0 {
		t.Fatalf("opacity %d%%: frame has no window region", opacity)
	}
	inner := image.Rect(0, 0, size.X, size.Y).Inset(2)
	contains := captureGDI.NewProc("PtInRegion")
	for y := range size.Y {
		for x := range size.X {
			hit, _, _ := contains.Call(region, uintptr(x), uintptr(y))
			if (hit != 0) == image.Pt(x, y).In(inner) {
				t.Fatalf("opacity %d%%: wrong frame hit area at (%d,%d), inside region=%v", opacity, x, y, hit != 0)
			}
		}
	}
}

// Only send messages to our synthetic windows. Never move the system mouse
// or inject Escape into whatever application had focus before the test.
func TestCaptureNativePinFocus(t *testing.T) {
	requireNativeDesktop(t)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 64, 40))); err != nil {
		t.Fatal(err)
	}
	pins := newPinCollection(t.Context())
	defer pins.closeAll()
	add := func(x int) *pinWindow {
		t.Helper()
		if code := pins.add(buf.Bytes(), image.Pt(x, 100), false); code != "" {
			t.Fatal(code)
		}
		return pins.windows[len(pins.windows)-1]
	}
	send := uiDLL.NewProc("SendMessageW")
	click := func(hwnd uintptr) {
		send.Call(hwnd, 0x201, 1, 0x10001)
		send.Call(hwnd, 0x202, 0, 0x10001)
	}
	first := add(100)
	requirePinFocus(t, first.hwnd, false)
	requirePinBorder(t, first.hwnd, pinFocusedBorderColor)
	second := add(220)
	requirePinFocus(t, second.hwnd, false)
	requirePinBorder(t, first.hwnd, pinBorderColor)
	requirePinBorder(t, second.hwnd, pinFocusedBorderColor)
	click(first.picture)
	ctrlWheelPin(second.picture, -20)
	requirePinFocus(t, first.hwnd, false)
	click(second.hitArea)
	requirePinFocus(t, second.hwnd, false)
	requirePinBorder(t, first.hwnd, pinBorderColor)
	requirePinBorder(t, second.hwnd, pinFocusedBorderColor)
	ctrlWheelPin(second.hitArea, 1)
	requirePinFocus(t, second.hwnd, false)
	click(first.hwnd)
	requirePinFocus(t, first.hwnd, false)

	const keyDown, escape = 0x100, 0x1b
	send.Call(second.hwnd, keyDown, escape, 1)      // inactive
	send.Call(first.hwnd, keyDown, escape, 1<<30|1) // auto-repeat
	send.Call(first.hwnd, keyDown, 'A', 1)
	send.Call(second.picture, 0x204, 2, 0x10001) // right button
	requirePinFocus(t, second.hwnd, false)
	post := uiDLL.NewProc("PostMessageW")
	post.Call(second.picture, 0x205, 0, 0x10001)
	requirePinFocus(t, second.hwnd, true)
	post.Call(second.hwnd, keyDown, escape, 1)
	requirePinFocus(t, second.hwnd, false)
	ctrlWheelPin(second.picture, -1)
	requirePinFocus(t, second.hwnd, false)
	requirePinBorder(t, second.hwnd, pinFocusedBorderColor)
	closePinByEscape(t, &pins, second)
	requirePinFocus(t, first.hwnd, false)
	requirePinBorder(t, first.hwnd, pinFocusedBorderColor)
	// Closing the middle pin chooses its predecessor in creation order,
	// even after clicking it out of order. The oldest wraps to the newest.
	middle := add(220)
	last := add(340)
	requirePinFocus(t, last.hwnd, false)
	click(middle.picture)
	requirePinFocus(t, middle.hwnd, false)
	closePinByEscape(t, &pins, middle)
	requirePinFocus(t, first.hwnd, false)
	closePinByEscape(t, &pins, first)
	requirePinFocus(t, last.hwnd, false)
	closePinByEscape(t, &pins, last)
}

func TestCaptureNativePinCloseChain(t *testing.T) {
	requireNativeDesktop(t)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 64, 40))); err != nil {
		t.Fatal(err)
	}
	pins := newPinCollection(t.Context())
	defer pins.closeAll()
	for i := range 3 {
		if code := pins.add(buf.Bytes(), image.Pt(100+i*120, 100), false); code != "" {
			t.Fatal(code)
		}
	}
	// The host may still be releasing the editor. Do not drain closed events
	// until all three presses have been processed by the pin windows.
	for i := len(pins.windows) - 1; i >= 0; i-- {
		p := pins.windows[i]
		requirePinFocus(t, p.hwnd, false)
		uiDLL.NewProc("PostMessageW").Call(p.hwnd, 0x100, 0x1b, 1)
	}
	for len(pins.windows) > 0 {
		select {
		case event := <-pins.events:
			if event.action != "closed" || !slices.Contains(pins.windows, event.pin) {
				t.Fatalf("unexpected event %s for %p", event.action, event.pin)
			}
			pins.remove(event.pin)
		case <-time.After(3 * time.Second):
			t.Fatal("chain of Escape presses did not close all pins")
		}
	}
}

func closePinByEscape(t *testing.T, pins *pinCollection, p *pinWindow) {
	t.Helper()
	uiDLL.NewProc("PostMessageW").Call(p.hwnd, 0x100, 0x1b, 1) // WM_KEYDOWN, VK_ESCAPE
	select {
	case event := <-pins.events:
		if event.action != "closed" || event.pin != p {
			t.Fatalf("got %s for %p, want closed for %p", event.action, event.pin, p)
		}
		pins.remove(p)
	case <-time.After(3 * time.Second):
		t.Fatal("focused pin did not close")
	}
}

func requirePinBorder(t *testing.T, frame, want uintptr) {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dpi, _, _ := uiDLL.NewProc("GetWindowDpiAwarenessContext").Call(frame)
	previous, _, _ := uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(dpi)
	defer uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(previous)
	// Reacquire the frame DC after each composition. The two pins repaint
	// on separate UI threads after a focus change.
	deadline := time.Now().Add(2 * time.Second)
	for {
		dwmDLL.NewProc("DwmFlush").Call()
		dc, _, err := uiDLL.NewProc("GetDC").Call(frame)
		if dc == 0 {
			t.Fatal("pin DC", err)
		}
		pixel, _, _ := captureGDI.NewProc("GetPixel").Call(dc, 20, 0)
		uiDLL.NewProc("ReleaseDC").Call(frame, dc)
		if pixel == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("frame %#x: border COLORREF %#x, want %#x", frame, pixel, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func requirePinFocus(t *testing.T, hwnd uintptr, menu bool) {
	t.Helper()
	// Query the foreground queue, not the test goroutine's keyboard state.
	var info struct {
		size, flags                                    uint32
		active, focus, capture, menuOwner, move, caret uintptr
		caretRect                                      nativeRect
	}
	info.size = uint32(unsafe.Sizeof(info))
	deadline := time.Now().Add(2 * time.Second)
	for {
		ok, _, err := uiDLL.NewProc("GetGUIThreadInfo").Call(0, uintptr(unsafe.Pointer(&info)))
		if ok != 0 && info.active == hwnd && info.focus == hwnd && (info.menuOwner == hwnd) == menu {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("want foreground focus %#x (menu=%v), got active=%#x focus=%#x menu=%#x, ok=%d err=%v",
				hwnd, menu, info.active, info.focus, info.menuOwner, ok, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
