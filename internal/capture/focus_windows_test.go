//go:build windows

package capture

import (
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
	"golang.org/x/sys/windows"
)

func TestCaptureStartupFocusShortcut(t *testing.T) {
	keys := map[uint32]bool{0x11: true, 0x12: true, 'S': true}
	down := func(vk uint32) bool { return keys[vk] }
	if captureSwitchInProgress(down) {
		t.Fatal("hotkey mistaken for a switch")
	}
	keys[0x12], keys['S'] = false, false
	if captureSwitchInProgress(down) {
		t.Fatal("release with Ctrl held mistaken for a switch")
	}
	keys[9] = true
	if captureSwitchInProgress(down) {
		t.Fatal("Ctrl+Tab is a valid custom hotkey")
	}
	keys[0x12] = true
	if !captureSwitchInProgress(down) {
		t.Fatal("Alt+Tab did not interrupt launch")
	}
}

func TestCaptureStartupFocusInput(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state captureSwitchState
		want  string
	}{
		{"Alt+Tab held", captureSwitchState{keys: 0x8000}, "switch_key"},
		{"switch tapped", captureSwitchState{keys: 1}, "switch_key"},
		{"mouse down", captureSwitchState{buttons: 0x8000}, "pointer_button"},
		{"click released", captureSwitchState{buttons: 1}, "pointer_button"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.state.reason(false); got != tc.want {
				t.Fatalf("switch: got %q, want %q", got, tc.want)
			}
		})
	}
	if (captureSwitchState{keys: 1, buttons: 1}).reason(true) != "" {
		t.Fatal("an old press before showing the overlay blocked recovery")
	}
	if (captureSwitchState{keys: 0x8000}).reason(true) != "switch_key" {
		t.Fatal("a switch already in progress allowed recovery")
	}
}

func TestCaptureStartupFocusCancellation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		focus captureStartupFocus
		want  string
	}{
		{"ordinary", captureStartupFocus{blocked: "not_fullscreen"}, "not_fullscreen"},
		{"switch while opening", captureStartupFocus{blocked: "switch_key"}, "switch_key"},
		{"expired", captureStartupFocus{armed: true, shown: time.Now().Add(-time.Second)}, "expired"},
		{"second loss", captureStartupFocus{pending: true}, "lost_again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := make(chan captureEvent, 2)
			c := &captureSurface{id: "active", mode: "screen", events: events, startupFocus: tc.focus}
			s := webviewhost.NewSurface(webviewhost.Options{Role: c})
			s.SetPageInitialized(true)
			c.windowEvent(s, 0, webviewhost.WmActivateApp, 0, 0)
			c.windowEvent(s, 0, webviewhost.WmActivateApp, 0, 0)
			if s.PendingCommands() != 0 || !c.closed || len(events) != 1 || (<-events).action != "cancel" {
				t.Fatal("expected immediate cancellation without queued activation")
			}
			if got := c.startupFocus; got.recovery != tc.want || got.exit != "focus_lost" {
				t.Fatalf("wrong cancellation report: %+v", got)
			}
		})
	}
}

func TestCaptureStartupFocusDiagnostics(t *testing.T) {
	for _, f := range []captureStartupFocus{
		{initial: "editor", verified: "editor"},
		{exit: "cancel"},
		{exit: "source_changed"},
		{exit: "focus_lost", recovery: "switch_key"},
		{exit: "focus_lost", recovery: "not_fullscreen"},
		{exit: "focus_lost", recovery: "expired"},
	} {
		if got := f.diagnostic(); got != nil {
			t.Errorf("unexpected focus log for ordinary capture: %+v", got)
		}
	}
	f := captureStartupFocus{initial: "source", verified: "source", recovery: "switch_key", exit: "initial_focus"}
	if got := f.diagnostic(); got == nil || got.Exit != "initial_focus" || got.Recovery != "switch_key" {
		t.Fatalf("missing startup failure: %+v", got)
	}
}

func TestCaptureStartupFocusReusedWindow(t *testing.T) {
	events := make(chan captureEvent, 2)
	old := &captureSurface{id: "prior", events: events, startupFocus: captureStartupFocus{pending: true}}
	current := &captureSurface{id: "active", events: events}
	s := webviewhost.NewSurface(webviewhost.Options{Role: current})
	s.SetPageInitialized(true)
	old.recoverStartupFocus(s, 0)
	old.startupFocus.timer, current.startupFocus.timer = 101, 102
	old.checkFocusTimer(s, 101)
	current.checkFocusTimer(s, 101)
	if current.startupFocus.timer != 102 {
		t.Fatal("stale timer cleared a newer check")
	}
	if old.closed || current.closed || len(events) != 0 {
		t.Fatal("stale activation affected a reused window")
	}
}

func TestCaptureInitialFocusRetry(t *testing.T) {
	for _, tc := range []struct {
		initial, observed string
		retry             bool
	}{
		{"source", "source", true},
		{"none", "source", true},
		{"source", "overlay", true},
		{"overlay", "overlay", true},
		{"editor", "source", false},
		{"overlay", "source", false},
		{"source", "other", false},
		{"source", "none", false},
		{"other", "source", false},
	} {
		var f captureStartupFocus
		f.initial = tc.initial
		if got := f.canRetry(tc.observed); got != tc.retry {
			t.Errorf("retry %s -> %s: got %v", tc.initial, tc.observed, got)
		}
	}
}

func TestCaptureInitialFocusVerification(t *testing.T) {
	for _, reason := range []string{"switch_key", "pointer_button", "not_fullscreen", "retry_foreground", "retry_editor", "restored"} {
		t.Run(reason, func(t *testing.T) {
			events := make(chan captureEvent, 1)
			c := &captureSurface{id: "active", mode: "screen", events: events}
			f := &c.startupFocus
			if reason == "switch_key" || reason == "pointer_button" || reason == "not_fullscreen" {
				f.blocked = reason
			} else {
				f.recovery = reason
			}
			s := webviewhost.NewSurface(webviewhost.Options{Role: c})
			c.verifyFocus(s, "editor")
			if c.closed || f.verified != "editor" {
				t.Fatal("confirmed keyboard focus canceled the edit")
			}
			c.verifyFocus(s, "source")
			if !c.closed || len(events) != 1 || (<-events).action != "cancel" ||
				f.exit != "initial_focus" || f.verified != "source" || f.recovery != reason {
				t.Fatalf("unfocused overlay survived or lost diagnostics: %+v", f)
			}
		})
	}
}

func TestCaptureNativeFullscreenFocus(t *testing.T) {
	webviewtest.RequireNativeDesktop(t)
	for _, scenario := range []string{
		"minimized", "still visible", "immediate switch", "missed activation", "missing keyboard focus", "concurrent click",
		"switch before grant",
	} {
		t.Run(scenario, func(t *testing.T) { checkFullscreenFocus(t, scenario) })
	}
}

func checkFullscreenFocus(t *testing.T, scenario string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	old, _, _ := webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	defer webviewhost.User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(old)
	frame := syntheticDesktop(t)
	class, _ := windows.UTF16PtrFromString("STATIC")
	create := func(x, w, h uintptr) uintptr {
		hwnd, _, err := webviewhost.User32DLL.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), 0,
			0x80000000, x, 0, w, h, 0, 0, 0, 0)
		if hwnd == 0 {
			t.Fatal(err)
		}
		webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 4)
		return hwnd
	}
	other := create(500, 120, 80)
	defer webviewhost.User32DLL.NewProc("DestroyWindow").Call(other)
	source := create(0, 400, 600)
	defer webviewhost.User32DLL.NewProc("DestroyWindow").Call(source)
	webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(source)
	waitCaptureForeground(t, source)
	events := make(chan captureEvent, 4)
	c := &captureSurface{id: "full-test", mode: "screen", frame: frame, source: captureSource{window: source}, events: events}
	s := webviewhost.NewSurface(webviewhost.Options{Home: t.TempDir(), Role: c})
	go s.Run()
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		} else if t.Failed() {
			t.Logf("capture focus report: %+v", c.startupFocus)
		}
	}()
	waitCaptureGrant(t, s, events, scenario, other)
	if scenario == "switch before grant" {
		return
	}
	waitCaptureReady(t, s, events)
	waitCaptureForeground(t, s.HWND())

	switch scenario {
	case "minimized":
		webviewhost.User32DLL.NewProc("ShowWindow").Call(source, 7)
		if ok, _, _ := webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(other); ok == 0 {
			t.Fatal("could not activate the intervening window")
		}
		waitCaptureRecovery(t, s)
		waitCaptureForeground(t, s.HWND())
		if len(events) != 0 {
			t.Fatal("fullscreen minimization canceled the edit")
		}
	case "missed activation", "concurrent click":
		simulateMissedActivation(t, s, source, scenario == "concurrent click")
	case "missing keyboard focus":
		webviewtest.Sync(t, s, func() {
			webviewhost.User32DLL.NewProc("SetFocus").Call(0)
			cur, _ := surfaceCapture(s)
			cur.startupFocus.initial = cur.focusTarget(s.HWND())
			if cur.startupFocus.initial != "overlay" {
				t.Error("could not remove editor keyboard focus")
			}
			cur.scheduleFocusCheck(s)
		})
	}
	if scenario != "concurrent click" && scenario != "immediate switch" {
		waitCaptureKeyboardFocus(t, s)
	}
	if scenario != "concurrent click" {
		webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(other)
		waitCaptureForeground(t, other)
	}
	checkFocusCancellation(t, s, events, scenario, source)
}

func waitCaptureGrant(t *testing.T, s *webviewhost.Surface, events <-chan captureEvent, scenario string, other uintptr) {
	t.Helper()
	h := &captureHost{peer: &hostipc.Peer{Ctx: t.Context(), Out: make(chan hostipc.Delivery, 2)}}
	j := h.newJob("full-test", "screen", "")
	defer j.cancel()
	j.screen, j.ready = s, s.Ready()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		pumpCaptureWindow()
		select {
		case e := <-events:
			visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND())
			if e.action != "prepared" || visible != 0 {
				t.Fatalf("expected hidden, ready editor, got %s visible=%d", e.action, visible)
			}
			h.event(e)
			if len(h.peer.Out) != 1 || (<-h.peer.Out).Message.Capture.Op != "prepared" {
				t.Fatal("missing foreground request")
			}
			if scenario == "switch before grant" {
				webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(other)
				waitCaptureForeground(t, other)
			}
			h.command(capturePacket{Op: "activate_screen", ID: "old-test"})
			if !j.awaitingActivation {
				t.Fatal("stale grant acknowledged")
			}
			h.command(capturePacket{Op: "activate_screen", ID: j.id})
			h.command(capturePacket{Op: "activate_screen", ID: j.id})
			if scenario == "switch before grant" {
				select {
				case event := <-events:
					if event.action != "cancel" {
						t.Fatal(event.action)
					}
				case <-time.After(time.Second):
					t.Fatal("switch before grant did not cancel")
				}
				webviewtest.Sync(t, s, func() {
					cur, _ := surfaceCapture(s)
					if f := cur.startupFocus; f.exit != "source_changed" || !f.shown.IsZero() {
						t.Errorf("late grant after switch: %+v", f)
					}
				})
				if captureForeground() != other {
					t.Fatal("editor took foreground after switching")
				}
			}
			return
		case err := <-s.Ready():
			t.Fatal("editor returned before grant", err)
		default:
			time.Sleep(time.Millisecond)
		}
	}
	t.Fatal("no foreground request")
}

func checkFocusCancellation(t *testing.T, s *webviewhost.Surface, events <-chan captureEvent, scenario string, source uintptr) {
	t.Helper()
	select {
	case e := <-events:
		if e.action != "cancel" {
			t.Fatalf("unexpected result after switching apps: %s", e.action)
		}
	case <-time.After(time.Second):
		t.Fatal("unfocused overlay did not cancel")
	}
	h := &captureHost{}
	_, report := h.park(&captureJob{id: "full-test", screen: s, ctx: t.Context()}, false)
	if scenario == "still visible" || scenario == "immediate switch" {
		if report != nil {
			t.Fatalf("logged an ordinary application switch: %+v", report)
		}
		return
	}
	if report == nil {
		t.Fatal("missing focus report")
	}
	if scenario == "concurrent click" {
		fg, _ := webviewhost.ActivationInputState()
		visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND())
		if fg != source || visible != 0 || report.Exit != "initial_focus" ||
			report.Recovery != "pointer_button" || report.Verified != "source" {
			t.Fatalf("overlay did not yield to the original window: %+v", report)
		}
		return
	}
	if report.Exit != "focus_lost" {
		t.Fatalf("switching apps did not cancel: %+v", report)
	}
	if scenario == "minimized" && report.Recovery != "restored" {
		t.Fatalf("missing recovery: %+v", report)
	}
	if scenario == "missed activation" && report.Recovery != "retry_foreground" {
		t.Fatalf("initial activation retry: %+v", report)
	}
	if scenario == "missing keyboard focus" && report.Recovery != "retry_editor" {
		t.Fatalf("missing editor focus retry: %+v", report)
	}
}

func simulateMissedActivation(t *testing.T, s *webviewhost.Surface, source uintptr, click bool) {
	t.Helper()
	webviewtest.Sync(t, s, func() {
		cur, _ := surfaceCapture(s)
		cur.stopFocusCheck(s)
		s.SetPageInitialized(false)
	})
	webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(source)
	waitCaptureForeground(t, source)
	webviewtest.Sync(t, s, func() {
		cur, _ := surfaceCapture(s)
		cur.startupFocus = captureStartupFocus{}
		cur.armStartupFocus()
		if click {
			cur.startupFocus.blocked = (captureSwitchState{buttons: 0x8000}).reason(true)
			cur.startupFocus.armed = false
		}
		s.SetPageInitialized(true)
		cur.startupFocus.initial = cur.focusTarget(s.HWND())
		cur.scheduleFocusCheck(s)
	})
}

func waitCaptureKeyboardFocus(t *testing.T, s *webviewhost.Surface) {
	t.Helper()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		pumpCaptureWindow()
		var f captureStartupFocus
		webviewtest.Sync(t, s, func() {
			cur, _ := surfaceCapture(s)
			f = cur.startupFocus
		})
		if f.timer == 0 && !f.pending {
			if f.initial == "" || f.verified != "editor" ||
				webviewtest.Evaluate(t, s, "document.hasFocus()") != "true" {
				t.Fatalf("missing keyboard focus or activation report: %+v", f)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("editor did not verify focus")
}

func waitCaptureRecovery(t *testing.T, s *webviewhost.Surface) {
	t.Helper()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		pumpCaptureWindow()
		var result string
		webviewtest.Sync(t, s, func() {
			cur, _ := surfaceCapture(s)
			result = cur.startupFocus.recovery
		})
		if result != "" {
			if result != "restored" {
				t.Fatal("unexpected recovery result", result)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no recovery result")
}

func waitCaptureReady(t *testing.T, s *webviewhost.Surface, events <-chan captureEvent) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		pumpCaptureWindow()
		select {
		case err := <-s.Ready():
			if err != nil {
				t.Fatal(err)
			}
			return
		case e := <-events:
			t.Fatal("editor exited during startup", e.action)
		default:
			time.Sleep(time.Millisecond)
		}
	}
	t.Fatal("editor startup timed out")
}

func waitCaptureForeground(t *testing.T, want uintptr) {
	t.Helper()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		pumpCaptureWindow()
		if fg, _ := webviewhost.ActivationInputState(); fg == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("expected foreground change did not arrive")
}

func pumpCaptureWindow() {
	var msg webviewhost.NativeMessage
	for {
		ok, _, _ := webviewhost.User32DLL.NewProc("PeekMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 1)
		if ok == 0 {
			return
		}
		webviewhost.User32DLL.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
	}
}
