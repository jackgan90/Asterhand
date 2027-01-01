//go:build windows

package quickinput

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/localcommands"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/logwindow"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

type logTestOutput struct {
	writer io.Writer
	lines  chan string
}

func (w logTestOutput) Write(data []byte) (int, error) {
	select {
	case w.lines <- string(data):
	default:
	}
	return w.writer.Write(data)
}

type isolatedLogFixture struct {
	mu      sync.Mutex
	records []localcommands.RunRecord
}

func newIsolatedLogFixture(command string) *isolatedLogFixture {
	f := &isolatedLogFixture{}
	node := model.ID()
	for i := 1; i <= 2; i++ {
		f.records = append(f.records, localcommands.RunRecord{
			Version: 1, ID: model.ID(), RoundID: "native-round", Sequence: uint64(i),
			Command: localcommands.Command{ID: command, Name: "parallel_demo"}, Phase: "running", Started: time.Now(), LogComplete: true,
			Nodes: []localcommands.NodeRecord{{NodeID: node, Kind: "script", Name: "build", Phase: "running", LogComplete: true}},
		})
	}
	return f
}

func (f *isolatedLogFixture) reply(request commandswire.Request) commandswire.Response {
	f.mu.Lock()
	defer f.mu.Unlock()
	if request.Action == "runs" {
		data, _ := json.Marshal(localcommands.RunList{RoundID: "native-round", LatestID: f.records[len(f.records)-1].ID, Runs: f.records})
		return commandswire.Response{Runs: data}
	}
	for i := range f.records {
		record := &f.records[i]
		if record.ID != request.RunID {
			continue
		}
		if request.Action == "status" {
			data, _ := json.Marshal(record)
			return commandswire.Response{Run: data}
		}
		chunks := []localcommands.LogChunk{}
		if request.Action == "tail_log" || request.Cursor == 0 {
			chunks = append(chunks, localcommands.LogChunk{NodeID: record.Nodes[0].NodeID, Stream: "stdout", Data: []byte(fmt.Sprintf("native-log %d\n", record.Sequence))})
		}
		data, _ := json.Marshal(localcommands.LogPage{Run: record, Start: 0, Next: 100, End: true, Chunks: chunks})
		return commandswire.Response{Log: data}
	}
	return commandswire.Response{Error: commandswire.FailKey("conflict", "err.localcmd.run_changed")}
}

func desktopLogHost(t *testing.T, home, commandID string) (*logwindow.ManagedHost, <-chan struct{}) {
	t.Helper()
	directory := os.Getenv("ASTERHAND_INPUT_HOST_TEST_DIRECTORY")
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" || directory == "" {
		t.Skip("requires isolated host and interactive Windows desktop")
	}
	fixture := newIsolatedLogFixture(commandID)
	status := make(chan struct{}, 64)
	h := logwindow.NewHost(home, func(_ context.Context, request commandswire.Request) commandswire.Response {
		if request.Action == "status" {
			select {
			case status <- struct{}{}:
			default:
			}
		}
		return fixture.reply(request)
	}, func() (logwindow.Process, error) { return launchWindowsHostMode(directory, true) }).(*logwindow.ManagedHost)
	t.Cleanup(func() {
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	})
	return h, status
}

func visibleLogWindow(t *testing.T, h *logwindow.ManagedHost) uintptr {
	t.Helper()
	p := h.ActiveProcess().(*windowsHostProcess)
	result := quickInputHostWindow(p.pid, true)
	if result == 0 {
		t.Fatal("Open succeeded without a visible native window")
	}
	return result
}

func quickInputHostWindow(hostPID uint32, visibleOnly bool) uintptr {
	var result uintptr
	callback := windows.NewCallback(func(hwnd, _ uintptr) uintptr {
		var pid uint32
		webviewhost.User32DLL.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid != hostPID {
			return 1
		}
		var name [256]uint16
		webviewhost.User32DLL.NewProc("GetClassNameW").Call(hwnd, uintptr(unsafe.Pointer(&name[0])), 256)
		visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
		if (!visibleOnly || visible != 0) && strings.HasPrefix(windows.UTF16ToString(name[:]), "Asterhand.QuickInput.") {
			result = hwnd
			return 0
		}
		return 1
	})
	webviewhost.User32DLL.NewProc("EnumWindows").Call(callback, 0)
	return result
}

func openDesktopLog(t *testing.T, h *logwindow.ManagedHost, id string, anchor *hostipc.WindowAnchor) uintptr {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if anchor != nil {
		ctx = logwindow.WithAnchor(ctx, *anchor)
	}
	start := time.Now()
	if err := h.Open(ctx, id); err != nil {
		t.Fatal(err)
	}
	t.Logf("native window open: %s", time.Since(start))
	return visibleLogWindow(t, h)
}

func waitLogHidden(t *testing.T, hwnd uintptr) {
	t.Helper()
	webviewhost.User32DLL.NewProc("PostMessageW").Call(hwnd, webviewhost.WmClose, 0, 0)
	waitLogInvisible(t, hwnd)
}

func waitLogInvisible(t *testing.T, hwnd uintptr) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
		if visible == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("close did not promptly hide window")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestManagedLogReusesWindowAndRestoresMinimized(t *testing.T) {
	id := model.ID()
	h, status := desktopLogHost(t, t.TempDir(), id)
	hwnd := openDesktopLog(t, h, id, nil)
	select {
	case <-status:
	case <-time.After(16 * time.Second):
		t.Fatal("visible cold initialization did not complete")
	}
	for range 5 {
		waitLogHidden(t, hwnd)
		start := time.Now()
		if next := openDesktopLog(t, h, id, nil); next != hwnd {
			t.Fatal("reopen created a new window")
		}
		if time.Since(start) > time.Second {
			t.Fatal("warm open exceeded one second")
		}
	}
	anchor := logwindow.AnchorForWindow(hwnd)
	monitor, ok := webviewhost.MonitorDetails(logwindow.MonitorForAnchor(anchor))
	if !ok {
		t.Fatal("no target monitor")
	}
	want := logwindow.FitWindow(monitor.Work, monitor.DPI, webviewhost.WindowPoint{X: 1000, Y: 700}, &webviewhost.WindowPoint{X: monitor.Work.Left + 80, Y: monitor.Work.Top + 100})
	webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(want.Left), uintptr(want.Top), uintptr(want.Right-want.Left), uintptr(want.Bottom-want.Top), 0x14)
	webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 6)
	if next := openDesktopLog(t, h, id, anchor); next != hwnd {
		t.Fatal("minimized window replaced")
	}
	if minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(hwnd); minimized != 0 {
		t.Fatal("still minimized")
	}
	var restored webviewhost.NativeRect
	webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&restored)))
	if restored != want {
		t.Fatalf("lost restored bounds: want=%+v got=%+v", want, restored)
	}
}

func TestManagedLogInitializationFailureCanRebuild(t *testing.T) {
	lines := make(chan string, 32)
	previous := log.Writer()
	log.SetOutput(logTestOutput{writer: previous, lines: lines})
	defer log.SetOutput(previous)
	home := t.TempDir()
	blocker := filepath.Join(home, "command-log-profiles")
	if err := os.WriteFile(blocker, []byte("profile creation failure fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	id := model.ID()
	h, status := desktopLogHost(t, home, id)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = h.Open(ctx, id)
	cancel()
	hwnd := visibleLogWindow(t, h)
	wait := time.NewTimer(5 * time.Second)
	defer wait.Stop()
failed:
	for {
		select {
		case line := <-lines:
			if strings.Contains(line, "command_id="+id) && strings.Contains(line, "stage=initialization_failed") {
				break failed
			}
		case <-wait.C:
			t.Fatal("profile failure was not reported")
		}
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	closeFailedLogByCaption(t, hwnd)
	next := openDesktopLog(t, h, id, nil)
	if next == hwnd {
		t.Fatal("failed surface reused")
	}
	select {
	case <-status:
	case <-time.After(16 * time.Second):
		t.Fatal("replacement did not initialize")
	}
}

// The profile failure leaves no WebView. Exercise the actual top-level hit
// test and native close button without injecting system-wide mouse input.
func closeFailedLogByCaption(t *testing.T, hwnd uintptr) {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	user := webviewhost.User32DLL
	previous, _, _ := user.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	if previous != 0 {
		defer user.NewProc("SetThreadDpiAwarenessContext").Call(previous)
	}
	dpi, _, _ := user.NewProc("GetDpiForWindow").Call(hwnd)
	var rect webviewhost.NativeRect
	user.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
	if dpi == 0 || rect.Right == 0 {
		t.Fatal("no failure shell bounds")
	}
	point := func(x, y int32) uintptr { return uintptr(uint16(x)) | uintptr(uint16(y))<<16 }
	y := webviewhost.Scaled(18, uint32(dpi))
	x := rect.Right - webviewhost.Scaled(23, uint32(dpi))
	hit := func(clientX int32, want uintptr) {
		p := webviewhost.NativePoint{X: clientX, Y: y}
		user.NewProc("ClientToScreen").Call(hwnd, uintptr(unsafe.Pointer(&p)))
		got, _, _ := user.NewProc("SendMessageW").Call(hwnd, webviewhost.WmNCHitTest, 0, point(p.X, p.Y))
		if got != want {
			t.Fatalf("failure shell WM_NCHITTEST x=%d: got %d want %d", clientX, got, want)
		}
	}
	hit(rect.Right/2, 2)                                   // HTCAPTION
	hit(rect.Right-webviewhost.Scaled(69, uint32(dpi)), 2) // no maximize button on the placeholder
	hit(x, webviewhost.HtClient)
	for _, msg := range []uintptr{webviewhost.WmMouseMove, webviewhost.WmLButtonDown, webviewhost.WmLButtonUp} {
		if ok, _, err := user.NewProc("PostMessageW").Call(hwnd, msg, 0, point(x, y)); ok == 0 {
			t.Fatalf("post close button message %#x: %v", msg, err)
		}
	}
	waitLogInvisible(t, hwnd)
}

func TestManagedLogFollowsRealMonitors(t *testing.T) {
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" {
		t.Skip("requires interactive desktop")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previous, _, _ := webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	if previous != 0 {
		defer webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(previous)
	}
	var monitors []uintptr
	callback := windows.NewCallback(func(monitor, _, _, _ uintptr) uintptr { monitors = append(monitors, monitor); return 1 })
	webviewhost.User32DLL.NewProc("EnumDisplayMonitors").Call(0, 0, callback, 0)
	if len(monitors) < 2 {
		t.Skip("requires two physical display work areas")
	}
	id := model.ID()
	h, _ := desktopLogHost(t, t.TempDir(), id)
	var hwnd uintptr
	for _, index := range []int{1, 0, 1} {
		info, ok := webviewhost.MonitorDetails(monitors[index])
		if !ok {
			t.Fatal("monitor details unavailable")
		}
		anchor := &hostipc.WindowAnchor{X: (info.Work.Left + info.Work.Right) / 2, Y: (info.Work.Top + info.Work.Bottom) / 2}
		next := openDesktopLog(t, h, id, anchor)
		if hwnd != 0 && hwnd != next {
			t.Fatal("moving across monitors recreated window")
		}
		hwnd = next
		actual, _, _ := webviewhost.User32DLL.NewProc("MonitorFromWindow").Call(hwnd, 2)
		var rect webviewhost.NativeRect
		webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
		if actual != monitors[index] || rect.Left < info.Work.Left || rect.Top < info.Work.Top || rect.Right > info.Work.Right || rect.Bottom > info.Work.Bottom {
			t.Fatalf("window %+v outside target %+v", rect, info.Work)
		}
		if got := logwindow.AnchorForWindow(hwnd); got == nil || *got != *anchor {
			t.Fatal("native input monitor capture disagrees", got, anchor)
		}
		t.Logf("target work area=%+v DPI=%d window=%+v", info.Work, info.DPI, rect)
		waitLogHidden(t, hwnd)
	}
}
