//go:build windows

package quickinput

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func TestTrayOnlyNativeLaunchFailureLeavesNoHost(t *testing.T) {
	c := New(t.TempDir())
	t.Cleanup(c.Close)
	c.UseTrayOnly()
	failure := errors.New("input host did not launch")
	launch := func() (hostProcess, error) { return nil, failure }
	s, err := nativeFactory(c, launch)()
	if s != nil || !errors.Is(err, failure) {
		t.Fatalf("launch failure returned a host to clean up: %T, %v", s, err)
	}
}

func TestTrayOnlyNativeWarmup(t *testing.T) {
	directory := os.Getenv("ASTERHAND_INPUT_HOST_TEST_DIRECTORY")
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" || directory == "" {
		t.Skip("requires built GUI host and explicit desktop validation")
	}
	c := New(t.TempDir())
	t.Cleanup(c.Close)
	c.UseTrayOnly()
	started := make(chan struct{})
	signalStart := sync.OnceFunc(func() { close(started) })
	begin := time.Now()
	c.Attach(nil, nativeFactory(c, func() (hostProcess, error) {
		signalStart()
		return launchWindowsHostFrom(directory)
	}))
	waitTrayWarmup(t, c, started)
	if st := c.Status(); st.Surface != "ready" || st.RuntimeVersion == "" || st.Registration != "disabled" {
		t.Fatalf("tray startup: %+v", st)
	}
	c.mu.Lock()
	s, ok := c.surface.(*remoteSurface)
	c.mu.Unlock()
	if !ok {
		t.Fatal("missing prewarmed host")
	}
	hwnd := quickInputHostWindow(s.process.(*windowsHostProcess).pid, false)
	if visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd); hwnd == 0 || visible != 0 {
		t.Fatal("expected a hidden native window before first open")
	}
	t.Logf("hidden host ready after %s", time.Since(begin))

	t.Run("FirstOpen", func(t *testing.T) {
		if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
			t.Skip("requires explicit foreground validation")
		}
		click := time.Now()
		if err := c.Open(); err != nil {
			t.Fatal(err)
		}
		for time.Since(click) < 3*time.Second {
			visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
			foreground, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
			if visible != 0 && foreground == hwnd {
				t.Logf("same window visible and foreground after one open in %s", time.Since(click))
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("prewarmed window did not become visible and foreground: %+v", c.Status())
	})
}
