//go:build windows

package noticehost

import (
	"context"
	"runtime"
	"testing"
	"unsafe"

	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
	"golang.org/x/sys/windows"
)

func TestNotificationStackAvoidsWorkerActionPopup(t *testing.T) {
	work := webviewhost.WindowBounds{Left: 0, Top: 0, Right: 1920, Bottom: 1040}
	cards := []notifwire.Card{
		{ID: 1, Phase: "visible"},
		{ID: 2, Phase: "visible"},
	}
	heights := map[uint64]int32{1: 100, 2: 110}

	for _, dpi := range []uint32{96, 144} {
		actionHeight := int32(280)
		ab := workerActionBounds(work, dpi, actionHeight)
		baseBelow := actionHeight + workerActionGap
		placed := notificationStackBoundsWithBase(work, dpi, cards, notifwire.MaxVisible, heights, baseBelow)
		if len(placed) != 2 {
			t.Fatalf("dpi=%d: expected 2 notification placements, got %d", dpi, len(placed))
		}
		// Bottom-most local command notification (placed[1]) must sit strictly ABOVE
		// the worker action center popup with zero vertical overlap.
		if placed[1].Bottom >= ab.Top {
			t.Fatalf("dpi=%d: notification overlaps worker action popup: notif.Bottom=%d >= action.Top=%d", dpi, placed[1].Bottom, ab.Top)
		}
		// Upper notification (placed[0]) sits strictly above placed[1].
		if placed[0].Bottom >= placed[1].Top {
			t.Fatalf("dpi=%d: stacked notifications overlap: upper.Bottom=%d >= lower.Top=%d", dpi, placed[0].Bottom, placed[1].Top)
		}
	}
}

func TestWorkerActionRevealVerifiesTopmostOrder(t *testing.T) {
	webviewtest.RequireNativeDesktop(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var reset, demoting bool
	proc := windows.NewCallback(func(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
		if msg == 0x0047 && !demoting {
			var pos *struct {
				window, after uintptr
				x, y, cx, cy  int32
				flags         uint32
			}
			*(*uintptr)(unsafe.Pointer(&pos)) = l
			if pos.flags&0x0004 == 0 {
				ex, _, _ := webviewhost.User32DLL.NewProc("GetWindowLongPtrW").Call(hwnd, ^uintptr(19))
				visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
				if ex&8 == 0 && visible == 0 {
					reset = true
				} else if ex&8 != 0 && !reset {
					demoting = true
					webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, ^uintptr(1), 0, 0, 0, 0, 0x0013)
					demoting = false
				}
			}
		}
		return webviewhost.DefaultWindowEvent(hwnd, msg, w, l)
	})
	class, _ := windows.UTF16PtrFromString("Asterhand.WorkerActionOrderTest")
	instance, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	wc := webviewhost.NativeWindowClass{Procedure: proc, Instance: instance, ClassName: class}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if ok, _, err := webviewhost.User32DLL.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc))); ok == 0 {
		t.Fatal(err)
	}
	defer webviewhost.User32DLL.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(class)), instance)

	// Interactive popup style: TOOLWINDOW | LAYERED (without permanent WS_EX_NOACTIVATE).
	hwnd, _, err := webviewhost.User32DLL.NewProc("CreateWindowExW").Call(0x00080080, uintptr(unsafe.Pointer(class)), 0,
		0x80000000, 0, 0, 420, 280, 0, 0, instance, 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	defer webviewhost.User32DLL.NewProc("DestroyWindow").Call(hwnd)

	peer := &hostipc.Peer{Ctx: context.Background(), Out: make(chan hostipc.Delivery, 1), Failures: make(chan error, 1)}
	role := &workerActionSurface{
		desktop: &notificationDesktop{peer: peer},
		items:   []notifwire.WorkerInteraction{{RequestID: "wir_1", Kind: "approval", Summary: "Run cmd"}},
		target:  webviewhost.NativeRect{Left: 100, Top: 100, Right: 520, Bottom: 380},
	}
	s := webviewhost.NewSurface(webviewhost.Options{Role: role})
	s.SetHWND(hwnd)
	role.revealWorkerAction(s)

	ex, _, _ := webviewhost.User32DLL.NewProc("GetWindowLongPtrW").Call(hwnd, ^uintptr(19))
	visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
	if !reset || ex&webviewhost.WsExTopmost == 0 || visible == 0 || len(peer.Failures) != 0 {
		t.Fatalf("worker action reveal failed z-order verification: reset=%t ex=%#x visible=%d failures=%d", reset, ex, visible, len(peer.Failures))
	}
}
