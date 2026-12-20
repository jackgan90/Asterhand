//go:build windows

package quickinput

import (
	"encoding/json"
	"image"
	"runtime"
	"slices"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestCaptureWindowClipping(t *testing.T) {
	displays := []captureDisplay{{-1200, -300, 1200, 900, 120}, {0, 0, 1920, 1080, 144}}
	origin := desktopBounds(displays).Min
	for _, tc := range []struct {
		rect image.Rectangle
		want captureWindow
	}{
		{image.Rect(-1530, -450, 320, 500), captureWindow{Width: 1520, Height: 800}},
		{image.Rect(-500, 220, 0, 800), captureWindow{X: 700, Y: 520, Width: 500, Height: 380}},
		{image.Rect(0, -200, 300, 0), captureWindow{}}, // Gap above the right display.
		{image.Rect(1920, 0, 2000, 400), captureWindow{}},
		{image.Rect(1919, 1079, 2100, 1200), captureWindow{X: 3119, Y: 1379, Width: 1, Height: 1}},
	} {
		got, ok := clippedWindow(tc.rect, origin, displays, false)
		if ok != (tc.want.Width != 0) || got != tc.want {
			t.Errorf("%v: got %+v (%v), want %+v", tc.rect, got, ok, tc.want)
		}
	}
}

func TestCaptureWindowInit(t *testing.T) {
	targets := []captureWindow{{Width: 400, Height: 30, Taskbar: true}, {X: 12, Width: 280, Height: 500}}
	c := &captureSurface{frame: captureFrame{
		bounds: image.Rect(-400, 0, 0, 600), displays: []captureDisplay{{-400, 0, 400, 600, 144}},
		windows: targets,
	}}
	for _, mode := range []string{"screen", "chat", "edit"} {
		c.mode = mode
		raw, err := json.Marshal(c.frameInit(&nativeSurface{}))
		if err != nil {
			t.Fatal(err)
		}
		var init struct {
			Windows  []captureWindow
			Monitors []captureDragDisplay
			Cursor   *struct{ X, Y int }
		}
		if err := json.Unmarshal(raw, &init); err != nil {
			t.Fatal(err)
		}
		if mode == "edit" {
			if init.Cursor != nil || init.Windows != nil {
				t.Fatal("desktop metadata in the viewer")
			}
			continue
		}
		if init.Cursor == nil || !slices.Equal(init.Windows, targets) || len(init.Monitors) != 1 {
			t.Fatal("missing window selection data for", mode)
		}
		m := init.Monitors[0]
		if m.captureDisplay != c.frame.displays[0] || m.DragX <= 0 || m.DragY <= 0 {
			t.Fatal("invalid display metrics", m)
		}
	}
}

func TestCaptureNativeTaskbar(t *testing.T) {
	requireNativeDesktop(t)
	for _, class := range []string{"Shell_TrayWnd", "Shell_SecondaryTrayWnd"} {
		t.Run(class, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			old, _, err := uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
			if old == 0 {
				t.Fatal(err)
			}
			defer uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(old)
			// Compare the real shell window to the ordered snapshot. Only
			// the taskbar strip, not the whole display, should win hits.
			name, _ := windows.UTF16PtrFromString(class)
			hwnd, _, _ := uiDLL.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(name)), 0)
			if hwnd == 0 {
				t.Skip("taskbar not present on this desktop")
			}
			displays := captureDisplays()
			origin := desktopBounds(displays).Min
			want, ok := clippedWindow(visibleWindowBounds(hwnd), origin, displays, true)
			if !ok {
				t.Skip("taskbar is outside the visible desktop")
			}
			if !slices.Contains(desktopWindows(origin, displays), want) {
				t.Fatal("taskbar hit area missing from window snapshot")
			}
		})
	}
}

// Use two non-activating test popups. Do not read any screen pixels or
// report details of unrelated applications that may also be on the desktop.
func TestCaptureNativeWindowOrder(t *testing.T) {
	requireNativeDesktop(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	old, _, _ := uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	defer uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(old)
	class, _ := windows.UTF16PtrFromString("STATIC")
	create := func(x, y, w, h, style uintptr) uintptr {
		t.Helper()
		const noActivateTool = 0x08000080
		const popup = 0x80000000
		hwnd, _, err := uiDLL.NewProc("CreateWindowExW").Call(noActivateTool|style,
			uintptr(unsafe.Pointer(class)), 0, popup, x, y, w, h, 0, 0, 0, 0)
		if hwnd == 0 {
			t.Fatal(err)
		}
		uiDLL.NewProc("ShowWindow").Call(hwnd, 4)
		return hwnd
	}
	back := create(23, 39, 358, 210, 0)
	defer uiDLL.NewProc("DestroyWindow").Call(back)
	front := create(74, 55, 231, 167, wsExTopmost)
	defer uiDLL.NewProc("DestroyWindow").Call(front)
	dwmDLL.NewProc("DwmFlush").Call()
	displays := []captureDisplay{{0, 0, 480, 320, 96}}
	targets := desktopWindows(image.Point{}, displays)
	i := slices.Index(targets, captureWindow{X: 74, Y: 55, Width: 231, Height: 167})
	j := slices.Index(targets, captureWindow{X: 23, Y: 39, Width: 358, Height: 210})
	if i < 0 || j <= i {
		t.Fatalf("front index %d, back index %d", i, j)
	}
	uiDLL.NewProc("ShowWindow").Call(front, 0)
	if _, ok := desktopWindow(front, image.Point{}, displays); ok {
		t.Fatal("hidden popup remained selectable")
	}
}

// The test pin can be DPI virtualized. Observe it from the same per-monitor
// context as the production capture host, including for the reference rect.
func checkPinWindowTarget(t *testing.T, frame, picture, hitArea uintptr, opacity int) {
	t.Helper()
	old, _, err := uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	if old == 0 {
		t.Fatal(err)
	}
	defer uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(old)
	dwmDLL.NewProc("DwmFlush").Call()
	var r nativeRect
	if ok, _, err := uiDLL.NewProc("GetWindowRect").Call(picture, uintptr(unsafe.Pointer(&r))); ok == 0 {
		t.Fatal(err)
	}
	want := captureWindow{X: int(r.Left), Y: int(r.Top), Width: int(r.Right - r.Left), Height: int(r.Bottom - r.Top)}
	displays := captureDisplays()
	for _, layer := range []uintptr{frame, picture, hitArea} {
		got, selected := desktopWindow(layer, image.Point{}, displays)
		if selected != (layer == picture && opacity > 0) || selected && got != want {
			t.Fatalf("pin at %d%%: picture=%v selected=%v target=%v picture bounds=%v", opacity, layer == picture, selected, got, want)
		}
	}
}

func BenchmarkCaptureWindowList(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	old, _, _ := uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	defer uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(old)
	displays := captureDisplays()
	if len(displays) == 0 {
		b.Skip("interactive display required")
	}
	origin := desktopBounds(displays).Min
	b.ResetTimer()
	for b.Loop() {
		desktopWindows(origin, displays)
	}
}
