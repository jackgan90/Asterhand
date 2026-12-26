//go:build windows

package capture

import (
	"fmt"
	"image"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
)

func TestCaptureNativeReopen(t *testing.T) {
	if os.Getenv("ASTERHAND_CAPTURE_PERF") != "1" {
		t.Skip("requires ASTERHAND_CAPTURE_PERF=1")
	}
	webviewtest.RequireNativeDesktop(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	old, _, _ := webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	defer webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(old)
	h := &captureHost{
		peer: &hostipc.Peer{Ctx: t.Context(), Out: make(chan hostipc.Delivery, 64), Failures: make(chan error, 1)},
		home: t.TempDir(), theme: "star", locale: "zh-CN", events: make(chan captureEvent, 16), pins: newPinCollection(t.Context()),
	}
	defer h.release()
	data := ScreenBitmap(3840, 2160)
	for i := 54; i < len(data); i += 4 {
		data[i], data[i+1], data[i+2], data[i+3] = 81, 38, 227, 255
	}
	frame := Frame{bounds: image.Rect(0, 0, 3840, 2160), displays: []Display{{X: 0, Y: 0, Width: 3840, Height: 2160, DPI: 96}}, mime: "image/bmp", pixels: data}
	var window uintptr
	for i := range 21 {
		j := h.newJob(fmt.Sprintf("esc-%d", i), "screen", "")
		start := time.Now()
		h.openFrame(frame)
		s := j.screen
		if i > 0 && window != s.HWND() {
			t.Fatal("editor rebuilt")
		}
		var ready time.Time
		var stale, blank int
		for {
			select {
			case err := <-j.ready:
				if err != nil {
					t.Fatal(err)
				}
				ready = time.Now()
				j.ready = nil
			case e := <-h.events:
				grantTestCapture(t, h, e)
			default:
			}
			if time.Since(start) > 4*time.Second {
				t.Fatal("no mask", i, ready.IsZero())
			}
			stage := captureTestPoint(s.HWND())
			if stage == "selection" {
				stale++
			}
			if stage == "blank" {
				blank++
			}
			if stage == "mask" && !ready.IsZero() {
				break
			}
			time.Sleep(time.Millisecond)
		}
		t.Logf("round=%d ready=%v visible=%v old-selection=%d white=%d", i, ready.Sub(start), time.Since(start), stale, blank)
		if stale > 0 {
			t.Errorf("previous selection flashed on reopen %d", i)
		}
		window = s.HWND()
		if webviewtest.Evaluate(t, s, captureTestDrag(620, 360)) != "true" {
			t.Fatal("selection failed")
		}
		for captureTestPoint(window) != "selection" {
			if time.Since(ready) > 2*time.Second {
				t.Fatal("selection not presented")
			}
			time.Sleep(time.Millisecond)
		}
		capturePerfFlush(t)
		webviewtest.Evaluate(t, s, `window.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));true`)
		select {
		case e := <-h.events:
			if e.id != j.id || e.action != "cancel" {
				t.Fatal("unexpected action", e.action)
			}
			h.event(e)
			expectCaptureReply(t, h, "end", j.id)
		case <-time.After(2 * time.Second):
			t.Fatal("escape not accepted")
		}
		if i%2 == 0 {
			capturePerfSuspended(t, s)
		}
	}
}

func captureTestPoint(hwnd uintptr) string {
	const x, y = 280, 215
	if hwnd == 0 {
		return ""
	}
	point := uint64(x) | uint64(y)<<32
	hit, _, _ := webviewhost.User32DLL.NewProc("WindowFromPoint").Call(uintptr(point))
	root, _, _ := webviewhost.User32DLL.NewProc("GetAncestor").Call(hit, 2)
	if root != hwnd {
		return ""
	}
	dc, _, _ := webviewhost.User32DLL.NewProc("GetDC").Call(0)
	if dc == 0 {
		return ""
	}
	pixel, _, _ := webviewhost.Gdi32DLL.NewProc("GetPixel").Call(dc, x, y)
	webviewhost.User32DLL.NewProc("ReleaseDC").Call(0, dc)
	r, g, b := pixel&255, (pixel>>8)&255, (pixel>>16)&255
	switch {
	case r > 205 && g < 60 && b < 110:
		return "selection"
	case r > 95 && r < 135 && g < 50 && b < 80:
		return "mask"
	case r > 245 && g > 245 && b > 245 && pixel != 0xffffffff:
		return "blank"
	}
	return ""
}
