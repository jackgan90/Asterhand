//go:build windows

package capture

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

// A fullscreen app can minimize as the overlay opens and activate a third
// window. Only that initial handoff can recover. Never re-arm on editor retry.
const captureFocusGrace = 150 * time.Millisecond

// Allow activation and WebView focus messages to settle without blocking
// the window thread. Each check uses a fresh ID, even on a reused HWND.
const captureFocusCheckMS = 40

var captureFocusTimerID atomic.Uint32

// Snapshot the original foreground before freezing a global screenshot.
// It can change while the editor is being prepared.
type captureSource struct {
	window    uintptr
	switching bool
}

func captureForeground() uintptr {
	hwnd, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
	return hwnd
}

func captureKeyDown(key uint32) bool {
	state, _, _ := webviewhost.User32DLL.NewProc("GetAsyncKeyState").Call(uintptr(key))
	return state&webviewhost.KeyStateDown != 0
}

// Ctrl+Tab is a valid custom capture binding. Before the overlay is
// visible, Tab alone must not prevent the initial show.
func captureSwitchInProgress(down func(uint32) bool) bool {
	return down(webviewhost.VkEscape) || down(webviewhost.VkLWin) || down(webviewhost.VkRWin) || (down(webviewhost.VkAlt) && down(webviewhost.VkTab))
}

func (c *captureSurface) checkSource() bool {
	foreground := captureForeground()
	if c.source.window != 0 && foreground != c.source.window && (c.mode == "screen" || foreground != 0) {
		c.cancelFor("source_changed")
		return false
	}
	if c.mode == "screen" && (c.source.switching || captureSwitchInProgress(captureKeyDown)) {
		c.cancelFor("focus_lost")
		return false
	}
	return true
}

func (c *captureSurface) startEditor(s *webviewhost.Surface) {
	if s.Closing() || c.closed || s.PageInitialized() || s.Role() != c || !c.checkSource() {
		return
	}
	if c.mode == "screen" {
		c.armStartupFocus()
	}
	s.SetPageInitialized(true)
	c.show(s, true)
	if c.ready != nil {
		c.ready <- nil
	} else {
		s.SignalReady(nil)
	}
}

type captureStartupFocus struct {
	shown             time.Time
	armed, pending    bool
	timer             uintptr
	blocked           string
	initial, verified string
	recovery, exit    string
}

// Only report an attempted recovery or a failed startup check. Normal
// deactivation (including Alt+Tab) ends the edit without a diagnostic.
func (f *captureStartupFocus) diagnostic() *hostipc.CaptureFocusReport {
	if f.exit != "initial_focus" {
		switch f.recovery {
		case "", "expired", "switch_key", "pointer_button", "source_visible", "target_changed", "not_fullscreen", "unavailable":
			return nil
		}
	}
	return &hostipc.CaptureFocusReport{
		Initial: f.initial, Verified: f.verified, Recovery: f.recovery, Exit: f.exit,
	}
}

type captureSwitchState struct {
	keys, buttons uintptr
}

func readCaptureSwitchState() captureSwitchState {
	var state captureSwitchState
	keyState := webviewhost.User32DLL.NewProc("GetAsyncKeyState")
	for _, vk := range [...]uintptr{webviewhost.VkTab, webviewhost.VkEscape, webviewhost.VkLWin, webviewhost.VkRWin} {
		value, _, _ := keyState.Call(vk)
		state.keys |= value
	}
	for _, vk := range [...]uintptr{1, 2, 4, 5, 6} { // Left, right, middle, X1, X2
		value, _, _ := keyState.Call(vk)
		state.buttons |= value
	}
	return state
}

func (state captureSwitchState) reason(initial bool) string {
	mask := uintptr(webviewhost.KeyStateDownOrPressed)
	if initial {
		mask = webviewhost.KeyStateDown
	}
	if state.keys&mask != 0 {
		return "switch_key"
	}
	if state.buttons&mask != 0 {
		return "pointer_button"
	}
	return ""
}

func (c *captureSurface) armStartupFocus() {
	f := &c.startupFocus
	f.shown = time.Now()
	if c.source.window == 0 {
		f.blocked = "unavailable"
		return
	}
	bounds := visibleWindowBounds(c.source.window)
	for _, display := range c.frame.displays {
		if bounds == display.Bounds() {
			f.blocked = readCaptureSwitchState().reason(true)
			f.armed = f.blocked == ""
			return
		}
	}
	f.blocked = "not_fullscreen"
}

// The only children of the capture HWND belong to its WebView2 controller.
// GetFocus is local to the UI thread, so check foreground separately.
func (c *captureSurface) focusTarget(hwnd uintptr) string {
	switch captureForeground() {
	case 0:
		return "none"
	case hwnd:
		focus, _, _ := webviewhost.User32DLL.NewProc("GetFocus").Call()
		if child, _, _ := webviewhost.User32DLL.NewProc("IsChild").Call(hwnd, focus); child != 0 {
			return "editor"
		}
		return "overlay"
	case c.source.window:
		return "source"
	default:
		return "other"
	}
}

func (c *captureSurface) stopFocusCheck(s *webviewhost.Surface) {
	if id := c.startupFocus.timer; id != 0 {
		webviewhost.User32DLL.NewProc("KillTimer").Call(s.HWND(), id)
		c.startupFocus.timer = 0
	}
}

func (c *captureSurface) scheduleFocusCheck(s *webviewhost.Surface) {
	f := &c.startupFocus
	if s.Role() != c || s.Closing() || c.closed || c.hidden || c.busy || f.pending {
		return
	}
	c.stopFocusCheck(s)
	id := 100 + uintptr(captureFocusTimerID.Add(1)) // Surface timers use 70–72.
	if ok, _, _ := webviewhost.User32DLL.NewProc("SetTimer").Call(s.HWND(), id, captureFocusCheckMS, 0); ok == 0 {
		if f.recovery == "" {
			f.recovery = "timer_failed"
		}
		c.cancelFor("initial_focus")
		return
	}
	f.timer = id
}

func (c *captureSurface) checkFocusTimer(s *webviewhost.Surface, id uintptr) {
	f := &c.startupFocus
	if id == 0 || id != f.timer || s.Role() != c {
		return
	}
	c.stopFocusCheck(s)
	if s.Closing() || c.closed || c.hidden || c.busy || f.pending {
		return
	}
	c.verifyFocus(s, c.focusTarget(s.HWND()))
}

func (c *captureSurface) verifyFocus(s *webviewhost.Surface, target string) {
	f := &c.startupFocus
	f.verified = target
	if target == "editor" {
		return
	}
	if !f.armed {
		if f.recovery == "" {
			f.recovery = f.blocked
		}
		c.cancelFor("initial_focus")
		return
	}
	hwnd := s.HWND()
	reason := f.check()
	if reason == "" {
		current := c.focusTarget(hwnd)
		if current == "editor" {
			f.verified = current
			return
		}
		if !f.canRetry(target) || current != target {
			reason = "target_changed"
		}
	}
	if reason != "" {
		f.recovery = reason
		c.cancelFor("initial_focus")
		return
	}
	f.armed = false
	if target == "source" {
		f.recovery = "retry_foreground"
		webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(hwnd)
	} else {
		f.recovery = "retry_editor"
	}
	if !c.closed && !c.hidden && c.focusTarget(hwnd) == "overlay" {
		_ = s.Controller().Call(webviewhost.Wv2ControllerMoveFocus, 0)
	}
	c.scheduleFocusCheck(s)
}

func (f *captureStartupFocus) canRetry(target string) bool {
	// Never take foreground back after the user returned to the source.
	switch f.initial {
	case "source", "none":
		return target == "source" || target == "overlay"
	case "overlay", "editor":
		return target == "overlay"
	}
	return false
}

func (f *captureStartupFocus) check() string {
	if time.Since(f.shown) >= captureFocusGrace {
		return "expired"
	}
	return readCaptureSwitchState().reason(false)
}

func (c *captureSurface) rejectRecovery(reason string) {
	f := &c.startupFocus
	f.pending = false
	if f.recovery == "" {
		f.recovery = reason
	}
	c.cancelFor("focus_lost")
}

func (c *captureSurface) deactivate(s *webviewhost.Surface, nextThread uintptr) {
	if c.closed {
		return
	}
	f := &c.startupFocus
	if f.pending {
		c.rejectRecovery("lost_again")
		return
	}
	if !f.armed || c.busy {
		c.rejectRecovery(f.blocked)
		return
	}
	f.armed = false
	if reason := f.check(); reason != "" {
		c.rejectRecovery(reason)
		return
	}
	// Let Windows finish the activation transition before checking IsIconic
	// or requesting foreground. Never activate from inside WM_ACTIVATEAPP.
	f.pending = true
	if err := s.Dispatch(context.Background(), func() {
		c.recoverStartupFocus(s, nextThread)
	}); err != nil {
		c.rejectRecovery("dispatch_failed")
	}
}

func (c *captureSurface) recoverStartupFocus(s *webviewhost.Surface, nextThread uintptr) {
	f := &c.startupFocus
	if s.Role() != c || c.closed || c.hidden || s.Closing() || !f.pending {
		return
	}
	minimized, _, _ := captureIconic.Call(c.source.window)
	if reason := f.check(); reason != "" {
		c.rejectRecovery(reason)
		return
	}
	if minimized == 0 {
		c.rejectRecovery("source_visible")
		return
	}
	hwnd := s.HWND()
	foreground := captureForeground()
	if foreground == hwnd {
		f.pending = false
		f.recovery = "already_active"
		c.scheduleFocusCheck(s)
		return
	}
	if foreground != 0 && nextThread != 0 {
		thread, _, _ := webviewhost.User32DLL.NewProc("GetWindowThreadProcessId").Call(foreground, 0)
		if thread != nextThread {
			c.rejectRecovery("target_changed")
			return
		}
	}
	ok, _, _ := webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(hwnd)
	if c.closed { // Activation can synchronously dispatch another loss.
		return
	}
	current := captureForeground()
	switch {
	case ok == 0:
		c.rejectRecovery("denied")
	case current != hwnd:
		c.rejectRecovery("not_foreground")
	default:
		f.pending = false
		f.recovery = "restored"
		c.scheduleFocusCheck(s)
	}
}
