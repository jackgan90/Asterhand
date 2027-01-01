//go:build windows

// Package webviewtest holds test-only helpers (including ExecuteScript) shared
// across native desktop surface test packages. It must never be imported by
// production packages.
package webviewtest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/wailsapp/go-webview2/pkg/combridge"
	"golang.org/x/sys/windows"
)

type scriptCallback interface{ webviewhost.ComCallback }
type captureCallback interface{ webviewhost.ComCallback }

func init() {
	webviewhost.RegisterCallback[scriptCallback]("{49511172-cc67-4bca-9923-137112f4c4cc}")
	combridge.RegisterVTable[combridge.IUnknown, captureCallback]("{697e05e9-3d8f-45fa-96f4-8ffe1ededaf5}", func(this, code uintptr) uintptr {
		return combridge.Resolve[captureCallback](this).Invoke(code, nil)
	})
}

// Evaluate runs a JavaScript snippet via ICoreWebView2::ExecuteScript.
// Arbitrary script evaluation is test-only. The production drop bridge
// installs a fixed listener and never accepts script source from callers.
func Evaluate(t *testing.T, s *webviewhost.Surface, script string) string {
	t.Helper()
	result := make(chan string, 1)
	err := s.Dispatch(context.Background(), func() {
		s.Resume()
		h := webviewhost.NewCallback[scriptCallback](func(code uintptr, text *webviewhost.ComRef) uintptr {
			if int32(code) < 0 {
				result <- fmt.Sprintf("HRESULT %x", code)
			} else {
				result <- windows.UTF16PtrToString((*uint16)(unsafe.Pointer(text)))
			}
			return 0
		})
		// WebView2 retains the callback until completion.
		defer h.Close()
		value, _ := windows.UTF16PtrFromString(script)
		if err := s.Core().Call(29, uintptr(unsafe.Pointer(value)), h.Ref()); err != nil {
			result <- err.Error()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case value := <-result:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("script completion timeout")
		return ""
	}
}

// RequireNativeDesktop skips unless ASTERHAND_DESKTOP_TEST=1 and the process
// runs non-elevated on an interactive desktop.
func RequireNativeDesktop(t *testing.T) {
	t.Helper()
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" {
		t.Skip("explicit desktop required")
	}
	if err := webviewhost.CheckInteractiveDesktop(); err != nil {
		t.Skip("direct STA test requires a non-elevated test runner; production restricted host tested separately")
	}
}

// Sync runs fn synchronously on the Surface's Win32 STA thread.
func Sync(t *testing.T, s *webviewhost.Surface, fn func()) {
	t.Helper()
	done := make(chan struct{})
	if err := s.Dispatch(context.Background(), func() {
		defer close(done)
		fn()
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("UI thread dispatch timed out")
	}
}

// WindowState captures native Win32 window state queried on the STA thread.
type WindowState struct {
	Bounds      webviewhost.WindowBounds
	Visible     bool
	Minimized   bool
	Topmost     bool
	Taskbar     bool
	Foreground  uintptr
	DPI         uint32
	NativeRound bool
}

// ReadWindowState snapshots the HWND geometry and state on the STA thread.
func ReadWindowState(t *testing.T, s *webviewhost.Surface) WindowState {
	t.Helper()
	var state WindowState
	Sync(t, s, func() {
		hwnd := s.HWND()
		webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&state.Bounds)))
		visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
		minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(hwnd)
		ex, _, _ := webviewhost.User32DLL.NewProc("GetWindowLongPtrW").Call(hwnd, webviewhost.GwlExStyle)
		fg, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
		dpi, _, _ := webviewhost.User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
		state.Visible = visible != 0
		state.Minimized = minimized != 0
		state.Topmost = ex&webviewhost.WsExTopmost != 0
		state.Taskbar = ex&webviewhost.WsExAppWindow != 0 && ex&webviewhost.WsExToolWindow == 0
		state.Foreground = fg
		state.DPI = uint32(dpi)
		state.NativeRound = s.NativeCorners()
	})
	return state
}

// RunAtMedium re-executes the current test at Medium integrity via OrdinaryToken.
func RunAtMedium(t *testing.T) {
	t.Helper()
	token, err := userprocess.OrdinaryToken()
	if err != nil {
		t.Fatal(err)
	}
	if token != 0 {
		defer token.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v", "-test.timeout=50s")
	cmd.Env = append(os.Environ(), "ASTERHAND_CHAT_GATE_CHILD=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, Token: syscall.Token(token)}
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("medium UI gate: %v\n%s", err, output)
	}
	t.Log(string(output))
}

// ProcessCost summarizes process tree counts, private commit, and CPU time.
type ProcessCost struct {
	Count   int               `json:"process_count"`
	Commit  uint64            `json:"private_commit_bytes"`
	CPU     uint64            `json:"cpu_100ns"`
	Samples map[uint32]uint64 `json:"-"`
}

// ProcessTreeCost snapshots the current process and all of its descendants.
func ProcessTreeCost() ProcessCost {
	var entries []windows.ProcessEntry32
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ProcessCost{}
	}
	defer windows.CloseHandle(snapshot)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &e); err == nil; err = windows.Process32Next(snapshot, &e) {
		entries = append(entries, e)
	}
	owned := map[uint32]bool{uint32(os.Getpid()): true}
	for changed := true; changed; {
		changed = false
		for _, p := range entries {
			if owned[p.ParentProcessID] && !owned[p.ProcessID] {
				owned[p.ProcessID] = true
				changed = true
			}
		}
	}
	total := ProcessCost{Samples: map[uint32]uint64{}}
	for id := range owned {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, id)
		if err != nil {
			continue
		}
		var counters struct {
			Size, Faults                                                                                          uint32
			PeakWorkingSet, WorkingSet, PeakPaged, Paged, PeakNonPaged, NonPaged, Pagefile, PeakPagefile, Private uintptr
		}
		counters.Size = uint32(unsafe.Sizeof(counters))
		ok, _, _ := windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo").Call(uintptr(h), uintptr(unsafe.Pointer(&counters)), uintptr(counters.Size))
		if ok != 0 {
			total.Commit += uint64(counters.Private)
			total.Count++
		}
		var created, exited, kernel, user windows.Filetime
		if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) == nil {
			cpu := (uint64(kernel.HighDateTime)<<32 | uint64(kernel.LowDateTime)) + (uint64(user.HighDateTime)<<32 | uint64(user.LowDateTime))
			total.CPU += cpu
			total.Samples[id] = cpu
		}
		windows.CloseHandle(h)
	}
	return total
}

// WaitScript polls a JavaScript expression until it evaluates to "true".
func WaitScript(t *testing.T, s *webviewhost.Surface, expr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if Evaluate(t, s, expr) == "true" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("script predicate timed out: %s (got %s)", expr, Evaluate(t, s, expr))
}

// CapturePreview saves a real WebView2 compositor PNG frame after two rAF ticks.
func CapturePreview(t *testing.T, s *webviewhost.Surface, filename string) {
	t.Helper()
	Evaluate(t, s, `window.__painted=false;requestAnimationFrame(()=>requestAnimationFrame(()=>window.__painted=true));true`)
	deadline := time.Now().Add(3 * time.Second)
	for Evaluate(t, s, `window.__painted`) != `true` {
		if time.Now().After(deadline) {
			t.Fatal("no compositor frame")
		}
	}
	completed := make(chan error, 1)
	path, err := windows.UTF16PtrFromString(filename)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Dispatch(context.Background(), func() {
		var stream *webviewhost.ComRef
		hr, _, _ := webviewhost.ShlwapiDLL.NewProc("SHCreateStreamOnFileEx").Call(uintptr(unsafe.Pointer(path)), 0x1012, 0, 1, 0, uintptr(unsafe.Pointer(&stream)))
		if int32(hr) < 0 {
			completed <- fmt.Errorf("capture stream HRESULT %x", hr)
			return
		}
		h := webviewhost.NewCallback[captureCallback](func(code uintptr, _ *webviewhost.ComRef) uintptr {
			stream.Release()
			if int32(code) < 0 {
				completed <- fmt.Errorf("capture HRESULT %x", code)
			} else {
				completed <- nil
			}
			return 0
		})
		defer h.Close()
		if err := s.Core().Call(30, 0, uintptr(unsafe.Pointer(stream)), h.Ref()); err != nil {
			stream.Release()
			completed <- err
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-completed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("capture timed out")
	}
}
