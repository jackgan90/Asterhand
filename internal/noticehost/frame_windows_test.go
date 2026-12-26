//go:build windows

package noticehost

import (
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
	"golang.org/x/sys/windows"
)

// Check both the page's composited pixels and the native window's hit area.
// A rounded foreground alone can hide an opaque rectangular page background.
func checkNotificationCorners(t *testing.T, home, theme string) {
	t.Helper()
	directory := os.Getenv("ASTERHAND_NOTIFICATION_CAPTURE")
	if directory == "" {
		directory = t.TempDir()
	} else if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	var surfaces []*webviewhost.Surface
	webviewhost.ForEachSurface(func(s *webviewhost.Surface) bool {
		if _, ok := s.Role().(*notificationSurface); ok && s.Home() == home {
			surfaces = append(surfaces, s)
		}
		return true
	})
	for _, s := range surfaces {
		n := s.Role().(*notificationSurface)
		webviewtest.WaitScript(t, s, `document.documentElement.dataset.theme==='`+theme+`'`)
		for deadline := time.Now().Add(3 * time.Second); ; {
			settled := false
			webviewtest.Sync(t, s, func() { settled = n.current == n.target && !n.waiting })
			if settled && webviewtest.Evaluate(t, s, `Math.abs(innerHeight-Math.ceil(document.querySelector('main').getBoundingClientRect().height))<=1`) == "true" {
				break
			}
			if time.Now().After(deadline) {
				t.Log("page layout", webviewtest.Evaluate(t, s, `({width:innerWidth,height:innerHeight,scale:devicePixelRatio,card:document.querySelector('main').getBoundingClientRect().toJSON()})`))
				webviewtest.Sync(t, s, func() {
					t.Logf("native layout: dpi=%d current=%+v target=%+v", n.dpi, n.current, n.target)
				})
				t.Fatal("notification layout did not settle before capture")
			}
			time.Sleep(10 * time.Millisecond)
		}
		filename := filepath.Join(directory, fmt.Sprintf("notification-%s-%d.png", theme, n.slot))
		webviewtest.CapturePreview(t, s, filename)
		checkNotificationImageCorners(t, filename)
		checkNotificationDesktopHit(t, s)
		webviewtest.Sync(t, s, func() {
			var bounds webviewhost.NativeRect
			hwnd := s.HWND()
			webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&bounds)))
			region, _, _ := webviewhost.Gdi32DLL.NewProc("CreateRectRgn").Call(0, 0, 0, 0)
			if region == 0 {
				t.Error("could not allocate test region")
				return
			}
			defer webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(region)
			if ok, _, _ := webviewhost.User32DLL.NewProc("GetWindowRgn").Call(hwnd, region); ok == 0 {
				t.Error("notification has no native clipping region")
				return
			}
			w, h := uintptr(bounds.Right-bounds.Left), uintptr(bounds.Bottom-bounds.Top)
			for _, p := range [][2]uintptr{{0, 0}, {w - 1, 0}, {0, h - 1}, {w - 1, h - 1}} {
				if inside, _, _ := webviewhost.Gdi32DLL.NewProc("PtInRegion").Call(region, p[0], p[1]); inside != 0 {
					t.Errorf("native corner %v still intercepts the desktop", p)
				}
			}
			if inside, _, _ := webviewhost.Gdi32DLL.NewProc("PtInRegion").Call(region, w/2, h/2); inside == 0 {
				t.Error("notification content missing from native region")
			}
		})
	}
	if len(surfaces) != 3 {
		t.Fatalf("expected three notification windows, got %d", len(surfaces))
	}
}

func checkNotificationDesktopHit(t *testing.T, s *webviewhost.Surface) {
	t.Helper()
	hwnd := s.HWND()
	for deadline := time.Now().Add(10 * time.Second); ; {
		var root, ex, coveringEx uintptr
		webviewtest.Sync(t, s, func() {
			var r webviewhost.NativeRect
			webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&r)))
			x, y := r.Left+(r.Right-r.Left)/2, r.Top+(r.Bottom-r.Top)/2
			point := uint64(uint32(x)) | uint64(uint32(y))<<32
			hit, _, _ := webviewhost.User32DLL.NewProc("WindowFromPoint").Call(uintptr(point))
			root, _, _ = webviewhost.User32DLL.NewProc("GetAncestor").Call(hit, 2) // GA_ROOT includes WebView2 child hits.
			ex, _, _ = webviewhost.User32DLL.NewProc("GetWindowLongPtrW").Call(hwnd, ^uintptr(19))
			coveringEx, _, _ = webviewhost.User32DLL.NewProc("GetWindowLongPtrW").Call(root, ^uintptr(19))
		})
		if ex&8 != 0 && root == hwnd {
			return
		}
		// Give an unrelated topmost shell popup time to leave the test point.
		if ex&8 == 0 || coveringEx&8 == 0 || time.Now().After(deadline) {
			t.Fatalf("card center obscured: hwnd=%#x ex=%#x hit root=%#x covering ex=%#x", hwnd, ex, root, coveringEx)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func checkNotificationImageCorners(t *testing.T, filename string) {
	t.Helper()
	file, err := os.Open(filename)
	// CapturePreview can retain its exclusive stream briefly after completion.
	for deadline := time.Now().Add(time.Second); errors.Is(err, windows.ERROR_SHARING_VIOLATION) && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		file, err = os.Open(filename)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	frame, err := png.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	w, h := frame.Bounds().Dx(), frame.Bounds().Dy()
	for _, p := range [][2]int{{0, 0}, {w - 1, 0}, {0, h - 1}, {w - 1, h - 1}} {
		if _, _, _, alpha := frame.At(p[0], p[1]).RGBA(); alpha != 0 {
			t.Errorf("%s: page corner %v has opaque backing (alpha=%d)", filepath.Base(filename), p, alpha)
		}
	}
	if _, _, _, alpha := frame.At(w/2, h/2).RGBA(); alpha != 65535 {
		t.Errorf("%s: card content lost its opaque theme background", filepath.Base(filename))
	}
}
