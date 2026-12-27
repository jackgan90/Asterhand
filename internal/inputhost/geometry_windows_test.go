//go:build windows

package inputhost

import (
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

func TestInputLayoutPreferences(t *testing.T) {
	role := &quickInputRole{height: 166}
	s := webviewhost.NewSurface(webviewhost.Options{Home: t.TempDir(), Role: role})
	m := webviewhost.Monitor{Work: webviewhost.WindowBounds{Left: 0, Top: 0, Right: 3000, Bottom: 2100}, DPI: 144}
	check := func(w, h int32) {
		t.Helper()
		b := role.fitInput(m, nil)
		if b.Right-b.Left != webviewhost.Scaled(w, m.DPI) || b.Bottom-b.Top != webviewhost.Scaled(h, m.DPI) {
			t.Fatalf("got %+v, want %dx%d DIP", b, w, h)
		}
	}
	check(680, 166)
	p := layoutPreferences{Width: 902, Compact: 240, Chat: 980, Split: 3900}
	role.geometry.prefs = p
	role.saveLayout(s)
	if got := loadLayout(s.Home()); got != p {
		t.Fatalf("saved %+v, want %+v", got, p)
	}
	check(902, 240)
	compactAnchor := role.fitInput(m, nil)
	role.height = 510
	check(902, 510)
	if grownAnchor := role.fitInput(m, nil); grownAnchor.Left != compactAnchor.Left || grownAnchor.Top != compactAnchor.Top {
		t.Fatalf("compact growth shifted default anchor: %+v -> %+v", compactAnchor, grownAnchor)
	}
	role.inputExpanded = true
	role.height = 760
	check(902, 980)
	if expandedAnchor := role.fitInput(m, nil); expandedAnchor.Left != compactAnchor.Left || expandedAnchor.Top != compactAnchor.Top {
		t.Fatalf("chat expansion shifted default anchor: %+v -> %+v", compactAnchor, expandedAnchor)
	}
	m.Work = webviewhost.WindowBounds{Left: 0, Top: 0, Right: 820, Bottom: 690}
	b := role.fitInput(m, nil)
	if b.Right > 820 || b.Bottom > 690 || role.geometry.prefs != p {
		t.Fatal("monitor clamp changed preferences", b)
	}
	if err := os.WriteFile(filepath.Join(s.Home(), layoutFile), []byte(`{"Width":-5}`), 0600); err != nil {
		t.Fatal(err)
	}
	if loadLayout(s.Home()) != (layoutPreferences{}) {
		t.Fatal("invalid layout accepted")
	}
}

func escapeControl(t *testing.T, s *quickInputSurface, selector string) {
	t.Helper()
	evaluate(t, s, `document.querySelector('`+selector+`').dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));true`)
	for deadline := time.Now().Add(2 * time.Second); experienceState(t, s).visible; {
		if time.Now().After(deadline) {
			t.Fatalf("Escape on %s did not hide the window", selector)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func checkLayoutMenu(t *testing.T, s *quickInputSurface, want string, selectItem bool) {
	t.Helper()
	var matches int
	surfaceSync(t, s, func() {
		hwnd := s.HWND()
		menu, _, _ := webviewhost.User32DLL.NewProc("GetSystemMenu").Call(hwnd, 0)
		count, _, _ := webviewhost.User32DLL.NewProc("GetMenuItemCount").Call(menu)
		for pos := range int32(count) {
			i := uintptr(pos)
			id, _, _ := webviewhost.User32DLL.NewProc("GetMenuItemID").Call(menu, i)
			if id != restoreSizeCommand {
				continue
			}
			matches++
			var buf [128]uint16
			webviewhost.User32DLL.NewProc("GetMenuStringW").Call(menu, i, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0x400)
			state, _, _ := webviewhost.User32DLL.NewProc("GetMenuState").Call(menu, i, 0x400)
			if got := windows.UTF16ToString(buf[:]); got != want || state&3 != 0 {
				t.Errorf("system menu item %q state %x, want %q enabled", got, state, want)
			}
			if selectItem {
				webviewhost.User32DLL.NewProc("SendMessageW").Call(hwnd, 0x0112, id, 0)
			}
		}
	})
	if matches != 1 {
		t.Fatalf("got %d restore size items in system menu, want one", matches)
	}
}

// Reproduce Windows sizing notifications on the isolated window without
// injecting system mouse events into other applications.
func resizeTestInput(t *testing.T, s *quickInputSurface, w, h int32, edge uintptr) {
	t.Helper()
	surfaceSync(t, s, func() {
		hwnd := s.HWND()
		dpi, _, _ := webviewhost.User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
		s.role.beginSizing(s.Surface, edge)
		s.role.HandleWindowEvent(s.Surface, hwnd, 0x0214, edge, 0)
		webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, 0, 0, uintptr(webviewhost.Scaled(w, uint32(dpi))), uintptr(webviewhost.Scaled(h, uint32(dpi))), 0x0016)
		s.role.HandleWindowEvent(s.Surface, hwnd, 0x0232, 0, 0)
	})
}

func TestNativeChatWindowLayout(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit desktop gate required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	s := mentionSurface(t)
	opened := make(chan bool, 2)
	surfaceSync(t, s, func() {
		s.role.commandSend = func(m hostipc.Message) error {
			opened <- m.Command.Action == "settings" && m.Command.ID == ""
			return s.PostJSON(map[string]any{"kind": "command_result", "id": m.CommandID, "response": map[string]any{}})
		}
	})
	waitChatScript(t, s, `document.elementFromPoint(innerWidth-2,innerHeight/2).className==='grip-e' && document.querySelectorAll('#resize-grips div').length===8`)
	home := func() {
		evaluate(t, s, `document.querySelector('#open-home').click();true`)
		select {
		case ok := <-opened:
			if !ok {
				t.Fatal("wrong Web entry")
			}
		case <-time.After(time.Second):
			t.Fatal("no Web request")
		}
	}
	home()
	checkLayoutMenu(t, s, "恢复默认大小", false)
	checkDragArea := func() {
		t.Helper()
		waitChatScript(t, s, `Math.abs(innerWidth-480)<=1`)
		if got := evaluate(t, s, `getComputedStyle(document.elementFromPoint(120, 24)).getPropertyValue('app-region')`); got != `"drag"` {
			t.Fatalf("narrow caption blank area app-region = %s, want drag", got)
		}
	}
	resizeTestInput(t, s, 480, 260, 8)
	checkDragArea()
	resizeTestInput(t, s, 740, 260, 8)
	waitChatScript(t, s, `Math.abs(innerWidth-740)<=1 && Math.abs(innerHeight-260)<=1`)
	composerText(t, s, "1\n2\n3\n4\n5\n6\n7\n8\n9")
	waitChatScript(t, s, `innerHeight>300`)
	composerText(t, s, "")
	waitChatScript(t, s, `Math.abs(innerHeight-260)<=1`)
	evaluate(t, s, `document.querySelector('#chat-history').click();true`)
	waitChatScript(t, s, `innerHeight>400 && !document.querySelector('#chat-sidebar').hidden && Math.abs(innerWidth-740)<=1`)
	home()
	resizeTestInput(t, s, 480, 454, 8)
	checkDragArea()
	resizeTestInput(t, s, 720, 490, 8)
	waitChatScript(t, s, `Math.abs(innerHeight-490)<=1 && Math.abs(innerWidth-720)<=1`)
	if err := s.UpdateLocale("en-US"); err != nil {
		t.Fatal(err)
	}
	checkLayoutMenu(t, s, "Restore default size", false)
	if err := s.UpdateLocale("zh-CN"); err != nil {
		t.Fatal(err)
	}
	evaluate(t, s, `document.querySelector('#sidebar-divider').dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowRight',bubbles:true}));true`)
	waitChatScript(t, s, `document.querySelector('#chat-sidebar').offsetWidth>245`)
	escapeControl(t, s, "#chat-search")
	p := loadLayout(s.Home())
	if p.Width != 720 || p.Compact != 260 || p.Chat != 490 || p.Split <= 3300 {
		t.Fatal("unexpected layout", p)
	}
	show := func() {
		surfaceSync(t, s, func() {
			s.role.positionForShow(s.Surface)
			s.ShowContent(true)
			webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 4)
		})
	}
	show()
	waitChatScript(t, s, `!document.querySelector('#chat-panel').hidden && Math.abs(innerHeight-490)<=1`)
	evaluate(t, s, `document.querySelector('#chat-expand').click();true`)
	waitChatScript(t, s, `Math.abs(innerHeight-260)<=1 && Math.abs(innerWidth-720)<=1`)
	escapeControl(t, s, "#input")
	show()
	waitChatScript(t, s, `document.querySelector('#chat-panel').hidden && Math.abs(innerHeight-260)<=1`)
	checkLayoutMenu(t, s, "恢复默认大小", true)
	waitChatScript(t, s, `Math.abs(innerWidth-680)<=1 && innerHeight<240 && !document.querySelector('#chat-panel').style.getPropertyValue('--sidebar-size')`)
	if loadLayout(s.Home()) != (layoutPreferences{}) {
		t.Fatal("reset not persisted")
	}
}
