//go:build windows

package capture

import (
	"bytes"
	"image"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hdr"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
)

type testDesktopOutput func(image.Rectangle, []byte, int) hdr.Result

func (f testDesktopOutput) Read(rect image.Rectangle, dst []byte, pitch int) hdr.Result {
	return f(rect, dst, pitch)
}

func TestCaptureMixedHDRDesktop(t *testing.T) {
	displays := []Display{{X: -3, Y: -1, Width: 2, Height: 3, DPI: 144}, {X: 0, Y: 0, Width: 1, Height: 1, DPI: 96}}
	bounds := DesktopBounds(displays)
	mapped := []byte{31, 80, 234, 255}
	outputs := testDesktopOutput(func(rect image.Rectangle, dst []byte, stride int) hdr.Result {
		if rect == displays[1].Bounds() {
			return hdr.UseGDI
		}
		if rect != displays[0].Bounds() || stride != 16 {
			t.Fatal("HDR output", rect, stride)
		}
		for y := range rect.Dy() {
			for x := range rect.Dx() {
				copy(dst[y*stride+4*x:], mapped)
			}
		}
		return hdr.Captured
	})
	got := syntheticPixels(t, displays, outputs)
	if len(got) != 54+4*4*3 {
		t.Fatal("bad frame length", len(got))
	}
	for y := range bounds.Dy() {
		for x := range bounds.Dx() {
			want := []byte{0, 0, 0, 255}
			if x < 2 {
				want = mapped
			}
			if x == 3 && y == 1 {
				want = []byte{81, 38, 227, 255}
			}
			i := 54 + 4*(y*bounds.Dx()+x)
			if !bytes.Equal(got[i:i+4], want) {
				t.Fatalf("pixel %d,%d: %v, want %v", x, y, got[i:i+4], want)
			}
		}
	}
	blocked := testDesktopOutput(func(image.Rectangle, []byte, int) hdr.Result { return hdr.Unavailable })
	if syntheticPixels(t, displays[1:], blocked) != nil {
		t.Fatal("retried a denied display")
	}
}

func TestCaptureNativeHDROutput(t *testing.T) {
	if os.Getenv("ASTERHAND_HDR_TEST") != "1" {
		t.Skip("requires an HDR desktop and explicit capture permission")
	}
	webviewtest.RequireNativeDesktop(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	setDPI := webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext")
	old, _, _ := setDPI.Call(^uintptr(3))
	if old != 0 {
		defer setDPI.Call(old)
	}
	layout := captureDisplays()
	var rects []image.Rectangle
	for _, d := range layout {
		rects = append(rects, d.Bounds())
	}
	var cache hdr.Cache
	defer cache.Close()
	for i := range 2 {
		start := time.Now()
		outputs := cache.Prepare(rects)
		if len(outputs) == 0 {
			t.Fatal("no usable HDR screen")
		}
		for rect := range outputs {
			if !ValidFrameSize(rect.Dx(), rect.Dy()) {
				outputs.Close()
				t.Fatal("oversize frame")
			}
			dst := make([]byte, 4*rect.Dx()*rect.Dy())
			if result := outputs.Read(rect, dst, 4*rect.Dx()); result != hdr.Captured {
				outputs.Close()
				t.Fatalf("native read returned %v", result)
			}
			for j := 3; j < len(dst); j += 4 {
				if dst[j] != 255 {
					outputs.Close()
					t.Fatal("incomplete BGRA frame")
				}
			}
		}
		outputs.Close()
		t.Logf("native frame %d in %v", i+1, time.Since(start))
	}
}
