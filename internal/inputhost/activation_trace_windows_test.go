//go:build windows

package inputhost

import (
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

func TestShortcutCovered(t *testing.T) {
	covered := hostipc.ActivationSample{
		Stage: hostipc.ActivationReturned, Result: true, Window: 1, Foreground: 1, Visible: true, Hit: 2,
	}
	if !shortcutCovered(covered) {
		t.Fatal("successful foreground activation with an ordinary cover was missed")
	}
	for name, change := range map[string]func(*hostipc.ActivationSample){
		"denied":          func(a *hostipc.ActivationSample) { a.Result = false },
		"switched":        func(a *hostipc.ActivationSample) { a.Foreground = a.Hit },
		"no foreground":   func(a *hostipc.ActivationSample) { a.Foreground = 0 },
		"already exposed": func(a *hostipc.ActivationSample) { a.Hit = a.Window },
		"missing hit":     func(a *hostipc.ActivationSample) { a.Hit = 0 },
		"topmost cover":   func(a *hostipc.ActivationSample) { a.HitTopmost = true },
		"topmost chat":    func(a *hostipc.ActivationSample) { a.Topmost = true },
		"hidden":          func(a *hostipc.ActivationSample) { a.Visible = false },
		"minimized":       func(a *hostipc.ActivationSample) { a.Minimized = true },
	} {
		sample := covered
		change(&sample)
		if shortcutCovered(sample) {
			t.Errorf("%s should leave Z-order alone: %+v", name, sample)
		}
	}
}

func TestActivationTraceReportsTopmostCover(t *testing.T) {
	requireNativeDesktop(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	class, _ := windows.UTF16PtrFromString("Asterhand.ActivationTraceTest")
	instance, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	windowClass := webviewhost.NativeWindowClass{Procedure: windows.NewCallback(webviewhost.DefaultWindowEvent), Instance: instance, ClassName: class}
	windowClass.Size = uint32(unsafe.Sizeof(windowClass))
	if ok, _, err := webviewhost.User32DLL.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&windowClass))); ok == 0 {
		t.Fatal(err)
	}
	defer webviewhost.User32DLL.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(class)), instance)

	foreground, _ := webviewhost.ActivationInputState()
	chat := activationTestWindow(t, class, instance, 0)
	defer webviewhost.User32DLL.NewProc("DestroyWindow").Call(chat)
	cover := activationTestWindow(t, class, instance, webviewhost.WsExTopmost)
	defer webviewhost.User32DLL.NewProc("DestroyWindow").Call(cover)
	if !webviewhost.WindowTopmost(cover) {
		t.Fatal("cover fixture did not become topmost")
	}

	var got *hostipc.ActivationTrace
	role := &quickInputRole{activationTrace: &quickInputActivationTrace{
		report: hostipc.ActivationTrace{ReceivedMicros: time.Now().UnixMicro()},
		send:   func(report *hostipc.ActivationTrace) { got = report },
	}}
	s := webviewhost.NewSurface(webviewhost.Options{Role: role})
	s.SetHWND(chat)
	role.sampleActivation(s, hostipc.ActivationReturned, 0, false)
	role.finishActivationTrace(s, hostipc.ActivationSettled)
	if got == nil || len(got.Samples) != 2 || role.activationTrace != nil {
		t.Fatalf("trace did not complete: %+v", got)
	}
	for _, sample := range got.Samples {
		if !sample.Visible || sample.Topmost || sample.Result || sample.Window != uint64(chat) ||
			sample.Hit != uint64(cover) || !sample.HitTopmost || sample.HitPID != uint32(os.Getpid()) {
			t.Fatalf("unexpected window sample: %+v", sample)
		}
	}
	if current, _ := webviewhost.ActivationInputState(); current != foreground {
		t.Fatalf("foreground changed from %#x to %#x", foreground, current)
	}
}

func activationTestWindow(t *testing.T, class *uint16, instance, style uintptr) uintptr {
	t.Helper()
	const noActivate = 0x08000000
	hwnd, _, err := webviewhost.User32DLL.NewProc("CreateWindowExW").Call(noActivate|style, uintptr(unsafe.Pointer(class)), 0,
		0x80000000, 32, 32, 12, 12, 0, 0, instance, 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 4) // SW_SHOWNOACTIVATE
	return hwnd
}
