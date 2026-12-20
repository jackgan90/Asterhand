//go:build windows

package quickinput

import (
	"bytes"
	"image"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hdr"
)

type testDesktopOutput func(image.Rectangle, []byte, int) hdr.Result

func (f testDesktopOutput) Read(rect image.Rectangle, dst []byte, pitch int) hdr.Result {
	return f(rect, dst, pitch)
}

func TestCaptureMixedHDRDesktop(t *testing.T) {
	displays := []captureDisplay{{-3, -1, 2, 3, 144}, {0, 0, 1, 1, 96}}
	bounds := desktopBounds(displays)
	mapped := []byte{31, 80, 234, 255}
	outputs := testDesktopOutput(func(rect image.Rectangle, dst []byte, stride int) hdr.Result {
		if rect == displays[1].bounds() {
			return hdr.UseGDI
		}
		if rect != displays[0].bounds() || stride != 16 {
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

// Explicit opt-in: read two live frames but never log or persist desktop data.
// A GDI fallback must not make this test pass on an HDR screen.
func TestCaptureNativeHDROutput(t *testing.T) {
	if os.Getenv("ASTERHAND_HDR_TEST") != "1" {
		t.Skip("requires an HDR desktop and explicit capture permission")
	}
	requireNativeDesktop(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	setDPI := uiDLL.NewProc("SetThreadDpiAwarenessContext")
	old, _, _ := setDPI.Call(^uintptr(3))
	if old != 0 {
		defer setDPI.Call(old)
	}
	layout := captureDisplays()
	var rects []image.Rectangle
	for _, d := range layout {
		rects = append(rects, d.bounds())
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
			if !validFrameSize(rect.Dx(), rect.Dy()) {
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
