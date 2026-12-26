//go:build windows

package quickinput

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/capture"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func testWindowPID(hwnd uintptr) uint32 {
	var pid uint32
	if hwnd != 0 {
		webviewhost.User32DLL.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	}
	return pid
}

func requireIsolatedPinBorder(t *testing.T, frame, want uintptr) {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dpi, _, _ := webviewhost.User32DLL.NewProc("GetWindowDpiAwarenessContext").Call(frame)
	previous, _, _ := webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(dpi)
	defer webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(previous)
	deadline := time.Now().Add(2 * time.Second)
	for {
		webviewhost.DwmDLL.NewProc("DwmFlush").Call()
		dc, _, err := webviewhost.User32DLL.NewProc("GetDC").Call(frame)
		if dc == 0 {
			t.Fatal("pin DC", err)
		}
		pixel, _, _ := webviewhost.Gdi32DLL.NewProc("GetPixel").Call(dc, 20, 0)
		webviewhost.User32DLL.NewProc("ReleaseDC").Call(frame, dc)
		if pixel == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("frame %#x: border COLORREF %#x, want %#x", frame, pixel, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func requireIsolatedPinFocus(t *testing.T, hwnd uintptr, menu bool) {
	t.Helper()
	var info struct {
		size, flags                                    uint32
		active, focus, capture, menuOwner, move, caret uintptr
		caretRect                                      webviewhost.NativeRect
	}
	info.size = uint32(unsafe.Sizeof(info))
	deadline := time.Now().Add(2 * time.Second)
	for {
		ok, _, err := webviewhost.User32DLL.NewProc("GetGUIThreadInfo").Call(0, uintptr(unsafe.Pointer(&info)))
		if ok != 0 && info.active == hwnd && info.focus == hwnd && (info.menuOwner == hwnd) == menu {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pin focus not active (ok=%d err=%v active=%#x focus=%#x menu=%#x want=%#x)", ok, err, info.active, info.focus, info.menuOwner, hwnd)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Validate the shipping executable, restricted token startup, both ends of
// the framed pipe, and closing the editor while a native pin stays alive.
func TestCaptureIsolatedProcess(t *testing.T) {
	dir := os.Getenv("ASTERHAND_INPUT_HOST_TEST_DIRECTORY")
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" || dir == "" {
		t.Skip("requires matching input host and an interactive test desktop")
	}
	stopCursorProbe := sampleCaptureStartupCursor(t)
	started := time.Now()
	launch := func() (hostProcess, error) { return launchWindowsHostKind(dir, "--capture-host") }
	host, err := startRemoteSurface(t.TempDir(), "star", &Draft{}, launch, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	t.Logf("capture host ready in %v", time.Since(started))
	packets := make(chan capturePacket, 16)
	host.mu.Lock()
	host.captureOnly = true
	host.onCapture = func(_ *remoteSurface, p capturePacket) { packets <- p }
	host.mu.Unlock()
	receive := func(op, id string) {
		t.Helper()
		select {
		case p := <-packets:
			if p.Op != op || p.ID != id {
				t.Fatalf("expected %s %s, got %s %s %s", op, id, p.Op, p.ID, p.Code)
			}
		case <-host.done:
			t.Fatal(host.failure())
		case <-time.After(18 * time.Second):
			t.Fatal("timeout", op)
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 120, 80))); err != nil {
		t.Fatal(err)
	}
	var editor uintptr
	for i, op := range []string{"view", "view", "pin", "view"} {
		id := fmt.Sprintf("synthetic-%s-%d", op, i)
		_ = host.process.GrantForeground()
		if err := host.sendCapture(capturePacket{Op: op, ID: id, Total: data.Len(), Data: data.Bytes()}); err != nil {
			t.Fatal(err)
		}
		receive("ack", id)
		if op == "view" {
			receive("editing", id)
			if i == 0 {
				t.Logf("host and synthetic PNG editor ready in %v", time.Since(started))
				stopCursorProbe()
			}
			hwnd, _ := activationInputState()
			if testWindowPID(hwnd) != host.process.(*windowsHostProcess).pid || editor != 0 && editor != hwnd {
				t.Fatal("viewer did not reuse and activate its original editor")
			}
			editor = hwnd
			if err := host.Update("frost"); err != nil {
				t.Fatal(err)
			}
			if err := host.sendCapture(capturePacket{ID: id, Op: "cancel"}); err != nil {
				t.Fatal(err)
			}
		}
		receive("end", id)
		if op == "pin" {
			frame, _ := activationInputState()
			if testWindowPID(frame) != host.process.(*windowsHostProcess).pid {
				t.Fatal("direct pin did not activate the capture host")
			}
			requireIsolatedPinFocus(t, frame, false)
			requireIsolatedPinBorder(t, frame, capture.PinFocusedBorderColor)
		}
	}
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
}

func sampleCaptureStartupCursor(t *testing.T) func() {
	t.Helper()
	var info struct {
		size, flags uint32
		cursor      uintptr
		x, y        int32
	}
	get := webviewhost.User32DLL.NewProc("GetCursorInfo")
	load := webviewhost.User32DLL.NewProc("LoadCursorW")
	starting, _, _ := load.Call(0, 32650)
	wait, _, _ := load.Call(0, 32514)
	if starting == 0 || wait == 0 {
		t.Fatal("system cursor handles unavailable")
	}
	stop, done := make(chan struct{}), make(chan struct{})
	var samples, busy, waiting int
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			info.size = uint32(unsafe.Sizeof(info))
			if ok, _, _ := get.Call(uintptr(unsafe.Pointer(&info))); ok != 0 && info.flags&1 != 0 {
				samples++
				switch info.cursor {
				case starting:
					busy++
				case wait:
					waiting++
				}
			}
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
		}
	}()
	finish := sync.OnceFunc(func() {
		close(stop)
		<-done
		t.Logf("visible cursor samples=%d, IDC_APPSTARTING=%d, IDC_WAIT=%d", samples, busy, waiting)
	})
	t.Cleanup(finish)
	return finish
}
