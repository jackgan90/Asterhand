//go:build windows

package quickinput

import (
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"golang.org/x/sys/windows"
)

func TestNativeChatShortcutActivation(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit desktop gate required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	s := backgroundExperienceSurface(t)
	activateShortcutFixture(t, s)
	waitChatScript(t, s, `document.querySelector('#input') && !document.querySelector('#input').disabled`)
	evaluate(t, s, `const input=document.querySelector('#input');input.value='shortcut draft';input.dispatchEvent(new Event('input'));true`)
	requireShortcutForeground(t, s, s.hwnd.Load())
	evaluate(t, s, `document.querySelector('#chat-expand').click();true`)
	const expanded = `!document.querySelector('#chat-panel').hidden && innerHeight>400`
	waitChatScript(t, s, expanded)
	cover := shortcutCoverWindow(t, s)
	requireShortcutForeground(t, s, cover)
	if !experienceState(t, s).visible {
		t.Fatal("focus loss hid the chat window")
	}

	// Observe every change while covered and recalled, not just the final frame.
	evaluate(t, s, `window.__modeChanged=false;new MutationObserver(()=>window.__modeChanged=true).observe(document.querySelector('#chat-panel'),{attributes:true,attributeFilter:['hidden']});true`)
	s.Toggle()
	if state := experienceState(t, s); !state.visible || state.minimized {
		t.Fatalf("shortcut hid the covered window instead of recalling it: %+v", state)
	}
	requireShortcutForeground(t, s, s.hwnd.Load())
	waitChatScript(t, s, `document.hasFocus() && document.activeElement.id==='input' && document.querySelector('#input').value==='shortcut draft'`)

	// The global shortcut toggles the entire window even with a modal preview.
	evaluate(t, s, `document.querySelector('#image-viewer').showModal();true`)
	s.Toggle()
	for deadline := time.Now().Add(2 * time.Second); experienceState(t, s).visible; {
		if time.Now().After(deadline) {
			t.Fatal("shortcut did not hide the foreground launcher")
		}
		time.Sleep(10 * time.Millisecond)
	}
	requireShortcutForeground(t, s, cover)
	s.Toggle()
	requireShortcutForeground(t, s, s.hwnd.Load())
	if !experienceState(t, s).visible {
		t.Fatal("shortcut did not show the hidden chat")
	}
	waitChatScript(t, s, `document.querySelector('#image-viewer').open`)
	evaluate(t, s, `document.querySelector('#image-viewer').close();true`)

	surfaceSync(t, s, func() {
		uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 6) // SW_MINIMIZE retains the taskbar entry.
		uiDLL.NewProc("SetForegroundWindow").Call(cover)
	})
	if state := experienceState(t, s); !state.visible || !state.minimized {
		t.Fatalf("minimize did not retain the window: %+v", state)
	}
	requireShortcutForeground(t, s, cover)
	s.Toggle()
	if state := experienceState(t, s); !state.visible || state.minimized {
		t.Fatalf("shortcut did not restore the minimized chat: %+v", state)
	}
	requireShortcutForeground(t, s, s.hwnd.Load())
	waitChatScript(t, s, `document.hasFocus() && document.activeElement.id==='input' && document.querySelector('#input').value==='shortcut draft'`)

	evaluate(t, s, `document.querySelector('#input').dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));true`)
	for deadline := time.Now().Add(time.Second); experienceState(t, s).visible; {
		if time.Now().After(deadline) {
			t.Fatal("Escape did not hide the foreground chat")
		}
		time.Sleep(10 * time.Millisecond)
	}
	requireShortcutForeground(t, s, cover)
	s.Toggle()
	waitChatScript(t, s, `document.hasFocus() && document.activeElement.id==='input' && document.querySelector('#input').value==='shortcut draft'`)
	waitChatScript(t, s, expanded+" && !window.__modeChanged")
	t.Log("Covered/hidden/minimized chat recall, foreground shortcut/Escape hiding, previous-window focus and editor draft passed.")
}

func requireShortcutForeground(t *testing.T, s *nativeSurface, want uintptr) {
	t.Helper()
	var actual uintptr
	surfaceSync(t, s, func() { actual, _, _ = uiDLL.NewProc("GetForegroundWindow").Call() })
	if actual != want {
		t.Fatalf("foreground window = %x, want %x", actual, want)
	}
}

func TestNativeChatShortcutZOrder(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit desktop gate required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	s := backgroundExperienceSurface(t)
	activateShortcutFixture(t, s)
	chat := s.hwnd.Load()
	cover := shortcutCoverWindow(t, s)
	s.Toggle()
	requireShortcutForeground(t, s, chat)
	waitChatScript(t, s, `document.hasFocus() && document.activeElement.id==='input'`)
	initial := experienceState(t, s)

	// Recreate the Win32 state at SetForegroundWindow return, independently
	// of how often the OS leaves an ordinary window above the foreground.
	check := func(after uintptr, activated bool) []hostipc.ActivationSample {
		t.Helper()
		var samples []hostipc.ActivationSample
		surfaceSync(t, s, func() {
			const keepBounds = swpNoActivate | 0x0001 | 0x0002
			if ok, _, err := uiDLL.NewProc("SetWindowPos").Call(cover, after, 0, 0, 0, 0, keepBounds); ok == 0 {
				t.Errorf("place cover: %v", err)
				return
			}
			s.activationTrace = &quickInputActivationTrace{}
			s.checkShortcutActivation(activated)
			samples = s.activationTrace.report.Samples
			s.activationTrace = nil
		})
		return samples
	}
	if got := check(chat, true); len(got) != 1 || got[0].Hit != uint64(chat) || got[0].Foreground != uint64(chat) {
		t.Fatalf("unobstructed activation should leave Z-order alone: %+v", got)
	}
	if got := check(0, false); len(got) != 1 || got[0].Hit != uint64(cover) || got[0].Foreground != uint64(chat) {
		t.Fatalf("denied activation should leave the ordinary cover alone: %+v", got)
	}
	got := check(0, true)
	if len(got) != 2 || got[0].Stage != hostipc.ActivationReturned || got[0].Hit != uint64(cover) ||
		got[1].Stage != hostipc.ActivationReorderReturned || !got[1].Result || got[1].RelatedWindow != uint64(cover) ||
		got[1].Foreground != uint64(chat) || got[1].Hit != uint64(chat) || got[1].Topmost {
		t.Fatalf("ordinary cover not repaired exactly once: %+v", got)
	}
	if state := experienceState(t, s); state.bounds != initial.bounds || state.topmost || !state.visible {
		t.Fatalf("repair changed window geometry or style: %+v -> %+v", initial, state)
	}
	waitChatScript(t, s, `document.hasFocus() && document.activeElement.id==='input'`)
	if got := check(^uintptr(0), true); len(got) != 1 || !got[0].HitTopmost || got[0].Hit != uint64(cover) {
		t.Fatalf("topmost cover should stay above chat: %+v", got)
	}
	surfaceSync(t, s, func() {
		uiDLL.NewProc("SetWindowPos").Call(cover, ^uintptr(1), 0, 0, 0, 0, swpNoActivate|0x0003)
		uiDLL.NewProc("SetForegroundWindow").Call(cover)
	})
	requireShortcutForeground(t, s, cover)
	if got := check(0, true); len(got) != 1 || got[0].Foreground != uint64(cover) || got[0].HitTopmost {
		t.Fatalf("foreground switch should cancel repair: %+v", got)
	}
	verifyShortcutFocusLoss(t, s, cover)
}

func verifyShortcutFocusLoss(t *testing.T, s *nativeSurface, cover uintptr) {
	t.Helper()
	done := make(chan *hostipc.ActivationTrace, 1)
	trace := &quickInputActivationTrace{
		report: hostipc.ActivationTrace{ReceivedMicros: time.Now().UnixMicro()},
		send:   func(report *hostipc.ActivationTrace) { done <- report },
	}
	if err := s.toggle(trace); err != nil {
		t.Fatal(err)
	}
	requireShortcutForeground(t, s, s.hwnd.Load())
	surfaceSync(t, s, func() { uiDLL.NewProc("SetForegroundWindow").Call(cover) })
	select {
	case report := <-done:
		var returned bool
		for _, sample := range report.Samples {
			if sample.Stage == hostipc.ActivationReturned {
				returned = sample.Result && sample.Foreground == uint64(s.hwnd.Load())
			}
		}
		if !returned {
			t.Fatalf("missing successful shortcut activation: %+v", report)
		}
		last := report.Samples[len(report.Samples)-1]
		if last.Stage != hostipc.ActivationSettled || last.Foreground != uint64(cover) ||
			last.Hit != uint64(cover) || !last.Visible || last.Topmost {
			t.Fatalf("chat resurfaced after focus loss: %+v", report)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shortcut trace did not settle")
	}
	requireShortcutForeground(t, s, cover)
}

func activateShortcutFixture(t *testing.T, s *nativeSurface) {
	t.Helper()
	surfaceSync(t, s, func() { uiDLL.NewProc("SetForegroundWindow").Call(s.hwnd.Load()) })
	// A desktop runner may need a click on this isolated window to receive
	// foreground permission. Do not inject a key into the user's current app.
	t.Log("Waiting for the isolated chat window to become foreground; activate it if Windows blocks the test runner.")
	for deadline := time.Now().Add(30 * time.Second); ; {
		var foreground uintptr
		surfaceSync(t, s, func() { foreground, _, _ = uiDLL.NewProc("GetForegroundWindow").Call() })
		if foreground == s.hwnd.Load() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("test fixture needs foreground activation on the interactive desktop")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A second ordinary top-level window on the same UI thread provides real
// focus loss and overlap without depending on any application already open.
func shortcutCoverWindow(t *testing.T, s *nativeSurface) uintptr {
	t.Helper()
	var hwnd uintptr
	surfaceSync(t, s, func() {
		var bounds nativeRect
		uiDLL.NewProc("GetWindowRect").Call(s.hwnd.Load(), uintptr(unsafe.Pointer(&bounds)))
		// WindowFromPoint skips STATIC text. Reuse the registered class without
		// a uiHosts entry so the cover gets ordinary DefWindowProc hit testing.
		title, _ := windows.UTF16PtrFromString("Asterhand shortcut test")
		var err error
		hwnd, _, err = uiDLL.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(s.class)), uintptr(unsafe.Pointer(title)),
			0x00cf0000, uintptr(bounds.Left), uintptr(bounds.Top), uintptr(bounds.Right-bounds.Left), uintptr(bounds.Bottom-bounds.Top), 0, 0, s.instance, 0)
		if hwnd == 0 {
			t.Errorf("create covering window: %v", err)
			return
		}
		uiDLL.NewProc("ShowWindow").Call(hwnd, 9)
		uiDLL.NewProc("SetForegroundWindow").Call(hwnd)
	})
	if hwnd == 0 {
		t.Fatal("covering window unavailable")
	}
	t.Cleanup(func() {
		surfaceSync(t, s, func() { uiDLL.NewProc("DestroyWindow").Call(hwnd) })
	})
	return hwnd
}
