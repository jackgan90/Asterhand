//go:build windows

package logwindow

import (
	"fmt"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
	"golang.org/x/sys/windows"
)

func pauseNativeLogTail(t *testing.T, s *webviewhost.Surface) {
	t.Helper()
	webviewtest.WaitScript(t, s, `document.querySelectorAll('.log-pane').length===1 &&
		document.querySelector('.log-pane-output').textContent.includes('native-log 2')`)
	got := webviewtest.Evaluate(t, s, `(()=>{
		const el=window.logOutput=document.querySelector('.log-pane-output');
		el.scrollTop=80;
		window.logOffset=el.scrollTop;
		return el.scrollTop>0 && el.scrollHeight-el.clientHeight-el.scrollTop>40;
	})()`)
	if got != "true" {
		t.Fatalf("expected genuinely scrollable log content, got %s", got)
	}
	webviewtest.WaitScript(t, s, `!document.querySelector('.log-pane-latest').hidden`)
}

func checkNativeLogAppearance(t *testing.T, s *webviewhost.Surface, theme, locale string) {
	t.Helper()
	webviewtest.WaitScript(t, s, fmt.Sprintf(`document.documentElement.lang===%q &&
		document.documentElement.dataset.theme===%q && document.querySelector('#log-state').textContent===%q`,
		locale, theme, i18n.T(locale, "common.command.running")))
	snapshot := webviewtest.Evaluate(t, s, `(()=>{
		const byID=id=>document.getElementById(id);
		const header=document.querySelector('.desktop-titlebar[data-height=compact]');
		const buttons=[...header.querySelectorAll('.desktop-controls [data-action]')];
		const maximize=buttons[1].getBoundingClientRect();
		const checks={
			titlebar:header.getBoundingClientRect().height===36,
			controls:document.documentElement.dataset.controlsPosition==='right' &&
				buttons.map(b=>b.dataset.action).join(',')==='minimize,maximize_toggle,close',
			maximize:Math.abs(innerWidth-maximize.left-maximize.width/2-69)<=1,
			title:byID('log-name').textContent==='parallel_demo' && byID('log-state').dataset.state==='running',
			elapsed:!!byID('log-elapsed').textContent,
			actions:!byID('log-stop').hidden &&
				byID('log-stop').getBoundingClientRect().right<=byID('log-menu').getBoundingClientRect().left,
			content:window.logOutput===document.querySelector('.log-pane-output'),
			scroll:Math.abs(window.logOutput.scrollTop-window.logOffset)<1 && !document.querySelector('.log-pane-latest').hidden,
		};
		return Object.keys(checks).filter(key=>!checks[key]);
	})()`)
	if snapshot != "[]" {
		t.Fatalf("%s/%s: title controls or paused log changed: %s", locale, theme, snapshot)
	}
	if windows.RtlGetVersion().BuildNumber < 22000 {
		return // DWMWA_WINDOW_CORNER_PREFERENCE and DWMWA_BORDER_COLOR require Windows 11.
	}
	border := map[string]uint32{"star": 0x005e4735, "frost": 0x00e3ccb5}[theme]
	webviewtest.Sync(t, s, func() {
		// The SDK defines these attributes as set-only. Check the outcome
		// of the actual DwmSetWindowAttribute calls made on this window.
		got, applied := s.NativeBorderColor()
		if !s.NativeCorners() || !applied || got != border {
			t.Errorf("%s DWM rounded=%t applied=%t border=%#x, want %#x", theme, s.NativeCorners(), applied, got, border)
		}
	})
}

func checkNativeLogWindow(t *testing.T, s *webviewhost.Surface, maximized bool) {
	t.Helper()
	state := webviewtest.ReadWindowState(t, s)
	if !state.Visible || state.Minimized || !state.Taskbar || state.DPI == 0 {
		t.Fatalf("unexpected log window state: %+v", state)
	}
	webviewtest.Sync(t, s, func() {
		user, hwnd := webviewhost.User32DLL, s.HWND()
		style, _, _ := user.NewProc("GetWindowLongPtrW").Call(hwnd, webviewhost.GwlStyle)
		if style&webviewhost.WsOverlappedWindow != webviewhost.WsOverlappedWindow || style&webviewhost.WsPopup != 0 {
			t.Errorf("log window lacks WS_OVERLAPPEDWINDOW: style=%#x", style)
		}
		zoomed, _, _ := user.NewProc("IsZoomed").Call(hwnd)
		if (zoomed != 0) != maximized {
			t.Errorf("native IsZoomed=%d, expected maximized=%t", zoomed, maximized)
		}
		// The normal client fills the HWND. A maximized window extends past
		// the work area, but its client must stay entirely within that area.
		var client webviewhost.NativeRect
		user.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&client)))
		user.NewProc("MapWindowPoints").Call(hwnd, 0, uintptr(unsafe.Pointer(&client)), 2)
		want := state.Bounds
		if maximized {
			handle, _, _ := user.NewProc("MonitorFromWindow").Call(hwnd, 2)
			monitor, ok := webviewhost.MonitorDetails(handle)
			if !ok {
				t.Error("could not query maximized log monitor")
				return
			}
			want = monitor.Work
		}
		if client != want {
			t.Errorf("maximized=%t: log client %+v, want %+v", maximized, client, want)
		}
		checkNativeLogHitTests(t, hwnd, client, state.DPI, maximized)
	})
}

func checkNativeLogHitTests(t *testing.T, hwnd uintptr, r webviewhost.NativeRect, dpi uint32, maximized bool) {
	t.Helper()
	send := webviewhost.User32DLL.NewProc("SendMessageW")
	hit := func(x, y int32, want uintptr) {
		pos := uintptr(uint16(x)) | uintptr(uint16(y))<<16
		got, _, _ := send.Call(hwnd, webviewhost.WmNCHitTest, 0, pos)
		if got != want {
			t.Errorf("WM_NCHITTEST at (%d,%d), dpi=%d maximized=%t: got %d, want %d", x, y, dpi, maximized, got, want)
		}
	}
	// The native Snap region must end exactly at the 36 DIP header, not
	// cover the adjacent close button or the row of log display modes.
	x := r.Right - webviewhost.Scaled(69, dpi)
	hit(x, r.Top+webviewhost.Scaled(18, dpi), webviewhost.HtMaxButton)
	hit(x, r.Top+webviewhost.Scaled(36, dpi), webviewhost.HtClient)
	hit(r.Right-webviewhost.Scaled(23, dpi), r.Top+webviewhost.Scaled(18, dpi), webviewhost.HtClient)
	for _, edge := range []struct {
		x, y int32
		code uintptr
	}{
		{r.Left + 1, (r.Top + r.Bottom) / 2, 10}, {r.Right - 2, (r.Top + r.Bottom) / 2, 11},
		{(r.Left + r.Right) / 2, r.Top + 1, 12}, {r.Left + 1, r.Top + 1, 13}, {r.Right - 2, r.Top + 1, 14},
		{(r.Left + r.Right) / 2, r.Bottom - 2, 15}, {r.Left + 1, r.Bottom - 2, 16}, {r.Right - 2, r.Bottom - 2, 17},
	} {
		if maximized {
			edge.code = webviewhost.HtClient
		}
		hit(edge.x, edge.y, edge.code)
	}
}

func checkNativeLogWindowActions(t *testing.T, s *webviewhost.Surface, role *logSurface) {
	t.Helper()
	webviewtest.WaitScript(t, s, `document.documentElement.dataset.maximized==='false'`)
	for _, maximized := range []bool{true, false} {
		webviewtest.Evaluate(t, s, `document.querySelector('[data-action=maximize_toggle]').click();true`)
		webviewtest.WaitScript(t, s, fmt.Sprintf(`document.documentElement.dataset.maximized==='%t'`, maximized))
		checkNativeLogWindow(t, s, maximized)
	}
	checkLogHideAndRestore(t, s, role, "minimize")
	webviewtest.WaitScript(t, s, `window.logOutput===document.querySelector('.log-pane-output') &&
		Math.abs(window.logOutput.scrollTop-window.logOffset)<1`)
}

func checkLogHideAndRestore(t *testing.T, s *webviewhost.Surface, role *logSurface, action string) {
	t.Helper()
	hwnd := s.HWND()
	// Evaluate resumes the renderer. Send these two bridge messages on the
	// STA and inspect HWND state directly so the test cannot wake a hidden log.
	webviewtest.Sync(t, s, func() {
		role.HandleMessage(s, fmt.Sprintf(`{"version":1,"kind":"window_action","generation":%q,"action":%q}`, s.Epoch(), action))
	})
	// WindowAction posts WM_CLOSE or WM_SYSCOMMAND. Minimized windows
	// remain visible to Win32 and must not enter the hidden log cache.
	minimized := action == "minimize"
	deadline := time.Now().Add(5 * time.Second)
	for {
		state := webviewtest.ReadWindowState(t, s)
		var content bool
		webviewtest.Sync(t, s, func() { content = s.ContentVisible() })
		if state.Visible == minimized && state.Minimized == minimized && role.visible.Load() == minimized && !content {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: state=%+v webview=%t role=%t", action, state, content, role.visible.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	webviewtest.Sync(t, s, func() {
		if err := role.showLogWindow(s, AnchorForWindow(hwnd)); err != nil {
			t.Error(err)
		}
		if s.HWND() != hwnd || !s.ContentVisible() || !role.visible.Load() {
			t.Error("reopening the same log did not restore its HWND and WebView")
		}
	})
	checkNativeLogWindow(t, s, false)
}
