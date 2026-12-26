//go:build windows

package capture

import (
	"bytes"
	"context"
	"image/png"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
)

// Draw into a known 32-bit DIB in place of the real GDI desktop.
func syntheticPixels(t *testing.T, displays []Display, outputs desktopOutputs) []byte {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	src, _, _ := webviewhost.Gdi32DLL.NewProc("CreateCompatibleDC").Call(0)
	if src == 0 {
		t.Fatal("memory DC")
	}
	defer webviewhost.Gdi32DLL.NewProc("DeleteDC").Call(src)
	var header [40]byte
	DIBHeader(header[:], 900, -600)
	var pointer uintptr
	bitmap, _, _ := webviewhost.Gdi32DLL.NewProc("CreateDIBSection").Call(src, uintptr(unsafe.Pointer(&header[0])), 0, uintptr(unsafe.Pointer(&pointer)), 0, 0)
	if bitmap == 0 {
		t.Fatal("synthetic DIB")
	}
	defer webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(bitmap)
	old, _, _ := webviewhost.Gdi32DLL.NewProc("SelectObject").Call(src, bitmap)
	defer webviewhost.Gdi32DLL.NewProc("SelectObject").Call(src, old)
	// COLORREF stores red in its low byte.
	brush, _, _ := webviewhost.Gdi32DLL.NewProc("CreateSolidBrush").Call(0x5126e3)
	defer webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(brush)
	rect := webviewhost.NativeRect{Right: 900, Bottom: 600}
	webviewhost.User32DLL.NewProc("FillRect").Call(src, uintptr(unsafe.Pointer(&rect)), brush)
	return copyDesktopRects(src, DesktopBounds(displays), displays, outputs)
}

func syntheticDesktop(t *testing.T) Frame {
	t.Helper()
	// The middle 100 columns intentionally have no monitor.
	displays := []Display{{X: 0, Y: 0, Width: 400, Height: 600, DPI: 96}, {X: 500, Y: 0, Width: 400, Height: 600, DPI: 96}}
	bounds := DesktopBounds(displays)
	pixels := syntheticPixels(t, displays, nil)
	if len(pixels) != 54+900*600*4 {
		t.Fatal("unexpected bitmap size", len(pixels))
	}
	for x, want := range map[int][]byte{0: {81, 38, 227, 255}, 450: {0, 0, 0, 255}, 899: {81, 38, 227, 255}} {
		if !bytes.Equal(pixels[54+x*4:54+x*4+4], want) {
			t.Fatal("bad pixel", x)
		}
	}
	return Frame{bounds: bounds, displays: displays, mime: "image/bmp", pixels: pixels}
}

func TestCaptureNativeDesktopCrop(t *testing.T) {
	webviewtest.RequireNativeDesktop(t)
	if len(captureDisplays()) == 0 {
		t.Fatal("no displays enumerated")
	}
	frame := syntheticDesktop(t)
	events := make(chan captureEvent, 8)
	c := &captureSurface{id: "synthetic-screen", mode: "chat", frame: frame, events: events}
	s := webviewhost.NewSurface(webviewhost.Options{Home: t.TempDir(), Role: c, OnFailure: func(err error) { t.Errorf("renderer: %v", err) }})
	go s.Run()
	defer s.Close()
	select {
	case err := <-s.Ready():
		if err != nil {
			t.Fatal(err)
		}
	case e := <-events:
		t.Fatal("startup", e.action)
	case <-time.After(12 * time.Second):
		t.Fatal("desktop overlay timeout")
	}
	result := webviewtest.Evaluate(t, s, `(()=>{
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
		if err := s.Dispatch(context.Background(), func() { c.retry(s, "cancel") }); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no output", webviewtest.Evaluate(t, s, `document.querySelector('#feedback').textContent`))
	}
}
