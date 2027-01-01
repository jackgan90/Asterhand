//go:build windows

package inputhost

import (
	"math"
	"os"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

func trayShowHeights(t *testing.T, s *quickInputSurface) <-chan float64 {
	t.Helper()
	heights := make(chan float64, 1)
	controls := windows.NewLazySystemDLL("comctl32.dll")
	next := controls.NewProc("DefSubclassProc")
	proc := windows.NewCallback(func(hwnd, msg, w, l, id, data uintptr) uintptr {
		if msg == 0x0047 && l != 0 { // WM_WINDOWPOSCHANGED
			var pos *struct {
				window, after uintptr
				x, y, cx, cy  int32
				flags         uint32
			}
			*(*uintptr)(unsafe.Pointer(&pos)) = l
			if pos.flags&0x0040 != 0 { // SWP_SHOWWINDOW
				var rect webviewhost.NativeRect
				webviewhost.User32DLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
				dpi, _, _ := webviewhost.User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
				select {
				case heights <- float64(rect.Bottom-rect.Top) * 96 / float64(dpi):
				default:
				}
			}
		}
		result, _, _ := next.Call(hwnd, msg, w, l)
		return result
	})
	surfaceSync(t, s, func() {
		if ok, _, err := controls.NewProc("SetWindowSubclass").Call(s.HWND(), proc, 1, 0); ok == 0 {
			t.Errorf("observe tray show: %v", err)
		}
	})
	t.Cleanup(func() {
		surfaceSync(t, s, func() { controls.NewProc("RemoveWindowSubclass").Call(s.HWND(), proc, 1) })
	})
	return heights
}

func TestNativeChatTrayReopenFrames(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit desktop gate required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	s := mentionSurface(t)
	surfaceSync(t, s, func() {
		s.role.commandSend = func(m hostipc.Message) error {
			if m.Command.Action != "list" {
				t.Errorf("unexpected command action %q", m.Command.Action)
			}
			return s.PostJSON(map[string]any{"kind": "command_result", "id": m.CommandID, "response": map[string]any{}})
		}
		report := s.role.onFailure
		wrapped := func(err error) {
			if e, ok := err.(*webviewhost.Error); !ok || e.Code != "focus_denied" {
				if report != nil {
					report(err)
				}
			}
		}
		s.role.onFailure = wrapped
		s.SetOnFailure(wrapped)
	})
	const expanded = `!document.querySelector('#chat-panel').hidden && innerHeight>400`
	want := trayViewportHeight(t, s)
	evaluate(t, s, `document.querySelector('#chat-expand').click();true`)
	waitChatScript(t, s, expanded)
	surfaceSync(t, s, func() { webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 6) })
	if !experienceState(t, s).minimized {
		t.Fatal("window did not minimize")
	}
	surfaceSync(t, s, func() { webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 9) })
	evaluate(t, s, `requestAnimationFrame(()=>requestAnimationFrame(()=>window.__restored=true));true`)
	waitChatScript(t, s, `window.__restored && `+expanded)

	heights := trayShowHeights(t, s)
	evaluate(t, s, `window.chrome.webview.addEventListener('message',event=>{
          if(event.data.kind!=='visibility' || !event.data.visible) return;
          const frames=window.__trayFrames=[];
          requestAnimationFrame(function sample(){
            const field=document.querySelector('#input').getBoundingClientRect();
            frames.push({height:innerHeight,expanded:!document.querySelector('#chat-panel').hidden,
              input:field.height>0 && field.top>=0 && field.bottom<=innerHeight+1});
            if(frames.length<8) requestAnimationFrame(sample);
          });
        });true`)
	for i, delay := range []time.Duration{0, 150 * time.Millisecond, 0} {
		if i > 0 {
			if i == 1 {
				composerText(t, s, "first\nsecond\nthird\nfourth")
				waitChatScript(t, s, `innerHeight>200 && innerHeight<400`)
			} else {
				composerText(t, s, "/sample")
				waitChatScript(t, s, `!document.querySelector('#command-panel').hidden &&
				  document.querySelector('#command-panel').dataset.layoutSettled==='true'`)
			}
			want = trayViewportHeight(t, s)
			evaluate(t, s, `document.querySelector('#chat-expand').click();true`)
			waitChatScript(t, s, expanded)
		}
		evaluate(t, s, `window.__trayFrames=[];true`)
		pressCommandEscapeAndWaitHidden(t, s)
		time.Sleep(delay)
		if err := s.showInput(nil, hostipc.OpenQuickInput); err != nil {
			t.Fatal(err)
		}
		var height float64
		select {
		case height = <-heights:
		case <-time.After(5 * time.Second):
			t.Fatal("no native show after tray toggle")
		}
		waitChatScript(t, s, `window.__trayFrames.length===8`)
		frames := evaluate(t, s, `window.__trayFrames`)
		if math.Abs(height-want) > 1 || math.Abs(height-trayViewportHeight(t, s)) > 1 || evaluate(t, s, `window.__trayFrames.every(f=>
          !f.expanded && f.input && Math.abs(f.height-innerHeight)<=1)`) != "true" {
			t.Fatalf("reopen %d: first HWND height %.1f DIP, want %.1f, WebView frames %s", i, height, want, frames)
		}
		t.Logf("reopen %d: first HWND height %.1f DIP, WebView frames %s", i, height, frames)
	}
}

func trayViewportHeight(t *testing.T, s *quickInputSurface) float64 {
	t.Helper()
	height, err := strconv.ParseFloat(evaluate(t, s, "innerHeight"), 64)
	if err != nil {
		t.Fatal(err)
	}
	return height
}

// Capture the client size before WM_SIZE can reposition the restored window.
// Checking the final WebView bounds alone misses a flash of the expanded chat.
type quickRevealObserver struct {
	*quickInputRole
	ready, premature    bool
	restored, activated float64
}

func (r *quickRevealObserver) HandleMessage(s *webviewhost.Surface, raw string) {
	if m, err := DecodeBridgeMessage(raw); err == nil && m.Kind == "input_ready" &&
		r.pendingReveal != nil && r.pendingReveal.id == m.ID {
		r.ready = !r.inputExpanded
	}
	r.quickInputRole.HandleMessage(s, raw)
}

func (r *quickRevealObserver) HandleWindowEvent(s *webviewhost.Surface, hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	var sample *float64
	switch {
	case msg == webviewhost.WmSize && w == 0:
		sample = &r.restored
	case msg == webviewhost.WmActivate && w&0xffff != 0:
		sample = &r.activated
	}
	if sample != nil && *sample == 0 {
		r.premature = r.premature || !r.ready
		var rect webviewhost.NativeRect
		webviewhost.User32DLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
		dpi, _, _ := webviewhost.User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
		*sample = float64(rect.Bottom-rect.Top) * webviewhost.BaseDPI / float64(dpi)
	}
	return r.quickInputRole.HandleWindowEvent(s, hwnd, msg, w, l)
}

func TestNativeChatOpenQuickInputFrames(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit desktop gate required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	for _, state := range []string{"covered", "minimized"} {
		t.Run(state, func(t *testing.T) {
			s := mentionSurface(t)
			activateShortcutFixture(t, s)
			want := trayViewportHeight(t, s)
			evaluate(t, s, `document.querySelector('#chat-expand').click();true`)
			waitChatScript(t, s, `!document.querySelector('#chat-panel').hidden && innerHeight>400`)
			cover := shortcutCoverWindow(t, s)
			if state == "minimized" {
				surfaceSync(t, s, func() { webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 6) })
			}
			requireShortcutForeground(t, s, cover)
			if before := experienceState(t, s); !before.visible || before.minimized != (state == "minimized") {
				t.Fatalf("unexpected initial window state: %+v", before)
			}
			probe := &quickRevealObserver{quickInputRole: s.role}
			surfaceSync(t, s, func() { s.SetRole(probe) })
			if err := s.showInput(nil, hostipc.OpenQuickInput); err != nil {
				t.Fatal(err)
			}
			waitChatScript(t, s, `document.hasFocus() && document.activeElement.id==='input' &&
				document.querySelector('#chat-panel').hidden && innerHeight<400`)
			surfaceSync(t, s, func() { s.SetRole(s.role) })
			requireShortcutForeground(t, s, s.HWND())
			t.Logf("compact %.1f DIP, first resize %.1f, first activation %.1f", want, probe.restored, probe.activated)
			if !probe.ready || probe.premature || math.Abs(probe.restored-want) > 1 || math.Abs(probe.activated-want) > 1 {
				t.Fatalf("expected compact input_ready before resize and activation, ready=%t premature=%t", probe.ready, probe.premature)
			}
		})
	}
}
