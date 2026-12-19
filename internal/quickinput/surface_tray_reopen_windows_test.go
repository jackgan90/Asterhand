//go:build windows

package quickinput

import (
	"math"
	"os"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"golang.org/x/sys/windows"
)

// A posted UI-thread query can miss the first ShowWindow if WebView2 has
// already sent a resize. Observe the actual show synchronously on this HWND.
func trayShowHeights(t *testing.T, s *nativeSurface) <-chan float64 {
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
				var rect nativeRect
				uiDLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
				dpi, _, _ := uiDLL.NewProc("GetDpiForWindow").Call(hwnd)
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
		if ok, _, err := controls.NewProc("SetWindowSubclass").Call(s.hwnd.Load(), proc, 1, 0); ok == 0 {
			t.Errorf("observe tray show: %v", err)
		}
	})
	t.Cleanup(func() {
		surfaceSync(t, s, func() { controls.NewProc("RemoveWindowSubclass").Call(s.hwnd.Load(), proc, 1) })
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
	// The test runner may lack foreground permission. This gate observes
	// visibility and layout only; the shortcut gate covers focus separately.
	surfaceSync(t, s, func() {
		s.commandSend = func(m hostipc.Message) error {
			if m.Command.Action != "list" {
				t.Errorf("unexpected command action %q", m.Command.Action)
			}
			return s.postJSON(map[string]any{"kind": "command_result", "id": m.CommandID, "response": map[string]any{}})
		}
		report := s.onFailure
		s.onFailure = func(err error) {
			if e, ok := err.(*RegistrationError); !ok || e.Code != "focus_denied" {
				report(err)
			}
		}
	})
	const expanded = `!document.querySelector('#chat-panel').hidden && innerHeight>400`
	want := trayViewportHeight(t, s)
	evaluate(t, s, `document.querySelector('#chat-expand').click();true`)
	waitChatScript(t, s, expanded)
	// A normal taskbar restore has no quick-input intent.
	surfaceSync(t, s, func() { uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 6) })
	if !experienceState(t, s).minimized {
		t.Fatal("window did not minimize")
	}
	surfaceSync(t, s, func() { uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 9) })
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

func trayViewportHeight(t *testing.T, s *nativeSurface) float64 {
	t.Helper()
	height, err := strconv.ParseFloat(evaluate(t, s, "innerHeight"), 64)
	if err != nil {
		t.Fatal(err)
	}
	return height
}
