//go:build windows

package quickinput

import (
	"bytes"
	"context"
	"image/png"
	"runtime"
	"testing"
	"time"
	"unsafe"
)

// Draw into a known 32-bit DIB in place of the real GDI desktop.
func syntheticPixels(t *testing.T, displays []captureDisplay, outputs desktopOutputs) []byte {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	src, _, _ := captureGDI.NewProc("CreateCompatibleDC").Call(0)
	if src == 0 {
		t.Fatal("memory DC")
	}
	defer captureGDI.NewProc("DeleteDC").Call(src)
	var header [40]byte
	dibHeader(header[:], 900, -600)
	var pointer uintptr
	bitmap, _, _ := captureGDI.NewProc("CreateDIBSection").Call(src, uintptr(unsafe.Pointer(&header[0])), 0, uintptr(unsafe.Pointer(&pointer)), 0, 0)
	if bitmap == 0 {
		t.Fatal("synthetic DIB")
	}
	defer captureGDI.NewProc("DeleteObject").Call(bitmap)
	old, _, _ := captureGDI.NewProc("SelectObject").Call(src, bitmap)
	defer captureGDI.NewProc("SelectObject").Call(src, old)
	// COLORREF stores red in its low byte.
	brush, _, _ := captureGDI.NewProc("CreateSolidBrush").Call(0x5126e3)
	defer captureGDI.NewProc("DeleteObject").Call(brush)
	rect := nativeRect{Right: 900, Bottom: 600}
	uiDLL.NewProc("FillRect").Call(src, uintptr(unsafe.Pointer(&rect)), brush)
	return copyDesktopRects(src, desktopBounds(displays), displays, outputs)
}

func syntheticDesktop(t *testing.T) captureFrame {
	t.Helper()
	// The middle 100 columns intentionally have no monitor.
	displays := []captureDisplay{{0, 0, 400, 600, 96}, {500, 0, 400, 600, 96}}
	bounds := desktopBounds(displays)
	pixels := syntheticPixels(t, displays, nil)
	if len(pixels) != 54+900*600*4 {
		t.Fatal("unexpected bitmap size", len(pixels))
	}
	for x, want := range map[int][]byte{0: {81, 38, 227, 255}, 450: {0, 0, 0, 255}, 899: {81, 38, 227, 255}} {
		if !bytes.Equal(pixels[54+x*4:54+x*4+4], want) {
			t.Fatal("bad pixel", x)
		}
	}
	return captureFrame{bounds: bounds, displays: displays, mime: "image/bmp", pixels: pixels}
}

func TestCaptureNativeDesktopCrop(t *testing.T) {
	requireNativeDesktop(t)
	if len(captureDisplays()) == 0 {
		t.Fatal("no displays enumerated")
	}
	frame := syntheticDesktop(t)
	events := make(chan captureEvent, 8)
	s := newWindowSurface(t.TempDir(), nil, func(err error) { t.Errorf("renderer: %v", err) }, nil, nil)
	s.capture = &captureSurface{id: "synthetic-screen", mode: "chat", frame: frame, events: events}
	go s.run()
	defer s.Close()
	select {
	case err := <-s.ready:
		if err != nil {
			t.Fatal(err)
		}
	case e := <-events:
		t.Fatal("startup", e.action)
	case <-time.After(12 * time.Second):
		t.Fatal("desktop overlay timeout")
	}
	result := evaluate(t, s, `(()=>{
 const canvas=document.querySelector('#surface');
 canvas.setPointerCapture=()=>{};
 const drag=(kind,x,y)=>canvas.dispatchEvent(new PointerEvent(kind,{pointerId:1,button:0,isPrimary:true,bubbles:true,clientX:x,clientY:y}));
 drag('pointerdown',0,0);
 drag('pointermove',innerWidth-0.1,innerHeight-0.1);
 drag('pointerup',innerWidth-0.1,innerHeight-0.1);
 document.querySelector('[data-action=append]').click();
 return true;
 })()`)
	if result != "true" {
		t.Fatal(result)
	}
	select {
	case event := <-events:
		if event.action != "append" {
			t.Fatal(event.action)
		}
		img, err := png.Decode(bytes.NewReader(event.png))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds() != frame.bounds {
			t.Fatal("full-screen pixels", img.Bounds())
		}
		for _, x := range []int{0, 399, 400, 499, 500, 899} {
			r, g, b, a := img.At(x, 599).RGBA()
			if x >= 400 && x < 500 {
				if r|g|b != 0 || a != 65535 {
					t.Fatal("monitor gap", x)
				}
			} else if r>>8 != 227 || g>>8 != 38 || b>>8 != 81 || a != 65535 {
				t.Fatal("color", x)
			}
		}
		if err := s.dispatch(context.Background(), func() { s.capture.retry(s, "cancel") }); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no output", evaluate(t, s, `document.querySelector('#feedback').textContent`))
	}
}
