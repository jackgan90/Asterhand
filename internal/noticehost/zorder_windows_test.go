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

// The test window accepts placement but suppresses Z-order changes until it
// receives HWND_BOTTOM. This models the observed Win32 result on any desktop.
func TestNotificationRevealVerifiesWindowOrder(t *testing.T) {
	webviewtest.RequireNativeDesktop(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var reset, denyAll, demoting bool
	proc := windows.NewCallback(func(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
		if msg == 0x0047 && !demoting { // WM_WINDOWPOSCHANGED, valid only during this call.
			var pos *struct {
				window, after uintptr
				x, y, cx, cy  int32
				flags         uint32
			}
			*(*uintptr)(unsafe.Pointer(&pos)) = l
			if pos.flags&0x0004 == 0 { // Windows resolves HWND_BOTTOM to an actual predecessor.
				ex, _, _ := webviewhost.User32DLL.NewProc("GetWindowLongPtrW").Call(hwnd, ^uintptr(19))
				visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
				if ex&8 == 0 && visible == 0 {
					reset = true
				} else if ex&8 != 0 && (!reset || denyAll) {
					demoting = true
					webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, ^uintptr(1), 0, 0, 0, 0, 0x0013)
					demoting = false
				}
			}
		}
		return webviewhost.DefaultWindowEvent(hwnd, msg, w, l)
	})
	class, _ := windows.UTF16PtrFromString("Asterhand.NotificationOrderTest")
	instance, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	wc := webviewhost.NativeWindowClass{Procedure: proc, Instance: instance, ClassName: class}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if ok, _, err := webviewhost.User32DLL.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc))); ok == 0 {
		t.Fatal(err)
	}
	defer webviewhost.User32DLL.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(class)), instance)
	for _, blocked := range []bool{false, true} {
		hwnd, _, err := webviewhost.User32DLL.NewProc("CreateWindowExW").Call(0x08080080, uintptr(unsafe.Pointer(class)), 0,
			0x80000000, 0, 0, 1, 1, 0, 0, instance, 0)
		if hwnd == 0 {
			t.Fatal(err)
		}
		reset, denyAll = false, blocked
		peer := &hostipc.Peer{Ctx: context.Background(), Out: make(chan hostipc.Delivery, 1), Failures: make(chan error, 1)}
		role := &notificationSurface{
			desktop: &notificationDesktop{peer: peer},
			card:    notifwire.Card{ID: 1, Phase: "entering"},
			target:  webviewhost.NativeRect{Right: 1, Bottom: 1},
			reduced: true,
		}
		s := webviewhost.NewSurface(webviewhost.Options{Role: role})
		s.SetHWND(hwnd)
		role.revealNotification(s)
		ex, _, _ := webviewhost.User32DLL.NewProc("GetWindowLongPtrW").Call(hwnd, ^uintptr(19))
		visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
		webviewhost.User32DLL.NewProc("DestroyWindow").Call(hwnd)
		if blocked {
			if len(peer.Failures) != 1 || len(peer.Out) != 0 || visible != 0 {
				t.Errorf("refused placement: ex=%#x failures=%d events=%d visible=%d", ex, len(peer.Failures), len(peer.Out), visible)
			}
		} else if !reset || ex&8 == 0 || visible == 0 || len(peer.Failures) != 0 || len(peer.Out) != 1 {
			t.Errorf("recoverable placement: reset=%t ex=%#x visible=%d failures=%d events=%d", reset, ex, visible, len(peer.Failures), len(peer.Out))
		} else if event := (<-peer.Out).Message.Notification; event.Kind != "entered" {
			t.Errorf("unexpected event %+v", event)
		}
	}
}
