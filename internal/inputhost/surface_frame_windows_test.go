//go:build windows

package inputhost

import (
	"os"
	"testing"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

// Observe the native window at the point where the controller can disappear.
// Inspecting just the final state misses a frame exposed between the two calls.
type hideObserver struct {
	*quickInputRole
	suspends int
	exposed  bool
}

func (r *hideObserver) CanSuspend(s *webviewhost.Surface) bool {
	visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND())
	r.suspends++
	r.exposed = r.exposed || visible != 0
	return r.quickInputRole.CanSuspend(s)
}

func TestNativeChatWindowFrame(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit desktop gate required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	s := backgroundExperienceSurface(t)
	surfaceSync(t, s, func() {
		visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND())
		if visible == 0 || !s.ContentVisible() {
			t.Error("expected a visible input window and WebView before hiding")
			return
		}
		if err := s.Controller().Call(webviewhost.Wv2ControllerPutIsVisible, 0); err != nil {
			t.Error(err)
			return
		}
		checkActivationFrame(t, s.HWND())
		if err := s.Controller().Call(webviewhost.Wv2ControllerPutIsVisible, 1); err != nil {
			t.Error(err)
			return
		}
		probe := &hideObserver{quickInputRole: s.role}
		s.SetRole(probe)
		defer s.SetRole(s.role)
		s.Hide(false)
		visible, _, _ = webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND())
		if probe.exposed || probe.suspends != 1 || visible != 0 || s.ContentVisible() {
			t.Errorf("hide: visible at suspend=%v, suspend attempts=%d, final HWND=%d content=%v",
				probe.exposed, probe.suspends, visible, s.ContentVisible())
		}
		// Taking a snapshot can wake an already hidden renderer.
		probe.suspends, probe.exposed = 0, false
		s.Resume()
		s.Hide(false)
		if probe.suspends != 1 || probe.exposed {
			t.Errorf("hide after hidden resume: suspend attempts=%d exposed=%v", probe.suspends, probe.exposed)
		}
	})
}

// Mark the sizing edge in the host's own DC while the WebView is absent.
// A default nonclient repaint would overwrite it, regardless of theme color.
func checkActivationFrame(t *testing.T, hwnd uintptr) {
	t.Helper()
	user, gdi := webviewhost.User32DLL, webviewhost.Gdi32DLL
	var rect webviewhost.NativeRect
	if ok, _, err := user.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&rect))); ok == 0 {
		t.Errorf("window rect: %v", err)
		return
	}
	dc, _, err := user.NewProc("GetWindowDC").Call(hwnd)
	if dc == 0 {
		t.Errorf("window DC: %v", err)
		return
	}
	defer user.NewProc("ReleaseDC").Call(hwnd, dc)
	dpi, _, _ := user.NewProc("GetDpiForWindow").Call(hwnd)
	x := uintptr((rect.Right - rect.Left) / 2)
	y := uintptr(webviewhost.Scaled(3, uint32(dpi)))
	const marker = 0x2266bb
	if ok, _, err := gdi.NewProc("SetPixelV").Call(dc, x, y, marker); ok == 0 {
		t.Errorf("mark native edge: %v", err)
		return
	}
	read := gdi.NewProc("GetPixel")
	if got, _, _ := read.Call(dc, x, y); got != marker {
		t.Errorf("native edge setup: got %#x, want %#x", got, marker)
		return
	}
	for _, active := range []uintptr{1, 0} {
		user.NewProc("SendMessageW").Call(hwnd, webviewhost.WmNCActivate, active, 0)
		if got, _, _ := read.Call(dc, x, y); got != marker {
			t.Errorf("activation=%d repainted native frame at %d DPI: got %#x, want %#x", active, dpi, got, marker)
			return
		}
	}
}
