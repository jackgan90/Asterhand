//go:build windows

package quickinput

import (
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"golang.org/x/sys/windows"
)

func TestActivationTraceReportsTopmostCover(t *testing.T) {
	requireNativeDesktop(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	class, _ := windows.UTF16PtrFromString("Asterhand.ActivationTraceTest")
	instance, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	windowClass := nativeWindowClass{Procedure: windows.NewCallback(defaultWindowEvent), Instance: instance, ClassName: class}
	windowClass.Size = uint32(unsafe.Sizeof(windowClass))
	if ok, _, err := uiDLL.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&windowClass))); ok == 0 {
		t.Fatal(err)
	}
	defer uiDLL.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(class)), instance)

	foreground, _ := activationInputState()
	chat := activationTestWindow(t, class, instance, 0)
	defer uiDLL.NewProc("DestroyWindow").Call(chat)
	cover := activationTestWindow(t, class, instance, wsExTopmost)
	defer uiDLL.NewProc("DestroyWindow").Call(cover)
	if !windowTopmost(cover) {
		t.Fatal("cover fixture did not become topmost")
	}

	var got *hostipc.ActivationTrace
	s := &nativeSurface{activationTrace: &quickInputActivationTrace{
		report: hostipc.ActivationTrace{ReceivedMicros: time.Now().UnixMicro()},
		send:   func(report *hostipc.ActivationTrace) { got = report },
	}}
	s.hwnd.Store(chat)
	s.sampleActivation(hostipc.ActivationReturned, 0, false)
	s.finishActivationTrace(hostipc.ActivationSettled)
	if got == nil || len(got.Samples) != 2 || s.activationTrace != nil {
		t.Fatalf("trace did not complete: %+v", got)
	}
	for _, sample := range got.Samples {
		if !sample.Visible || sample.Topmost || sample.Result || sample.Window != uint64(chat) ||
			sample.Hit != uint64(cover) || !sample.HitTopmost || sample.HitPID != uint32(os.Getpid()) {
			t.Fatalf("unexpected window sample: %+v", sample)
		}
	}
	if current, _ := activationInputState(); current != foreground {
		t.Fatalf("foreground changed from %#x to %#x", foreground, current)
	}
}

func activationTestWindow(t *testing.T, class *uint16, instance, style uintptr) uintptr {
	t.Helper()
	const noActivate = 0x08000000
	hwnd, _, err := uiDLL.NewProc("CreateWindowExW").Call(noActivate|style, uintptr(unsafe.Pointer(class)), 0,
		0x80000000, 32, 32, 12, 12, 0, 0, instance, 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	uiDLL.NewProc("ShowWindow").Call(hwnd, 4) // SW_SHOWNOACTIVATE
	return hwnd
}
