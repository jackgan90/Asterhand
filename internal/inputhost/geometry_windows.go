//go:build windows

package inputhost

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

const (
	layoutFile        = "quick-input-layout.json"
	minimumWidth      = 480
	minimumChatHeight = 420
	maxLayoutDIP      = 32768
)

type layoutPreferences struct {
	Width   int
	Compact int
	Chat    int
	Split   int // basis points, zero uses the responsive default
}

type inputGeometry struct {
	prefs  layoutPreferences
	sizing bool
	edge   uintptr
	before webviewhost.NativeRect
}

func loadLayout(home string) layoutPreferences {
	f, err := os.Open(filepath.Join(home, layoutFile))
	if err != nil {
		return layoutPreferences{}
	}
	defer f.Close()
	var p layoutPreferences
	data, err := io.ReadAll(io.LimitReader(f, 1025))
	valid := func(n, minVal int) bool { return n == 0 || n >= minVal && n <= maxLayoutDIP }
	if err != nil || len(data) > 1024 || json.Unmarshal(data, &p) != nil ||
		!valid(p.Width, minimumWidth) || !valid(p.Chat, minimumChatHeight) ||
		!valid(p.Compact, webviewhost.MinimumSurfaceHeight) || p.Split < 0 || p.Split >= 10000 {
		return layoutPreferences{}
	}
	return p
}

func (r *quickInputRole) saveLayout(s *webviewhost.Surface) {
	data, _ := json.Marshal(r.geometry.prefs)
	err := winfs.AtomicWriteFile(
		filepath.Join(s.Home(), layoutFile),
		append(data, '\n'),
		0600,
		winfs.WithTempPattern(".desktop-settings-*"),
		winfs.WithReplaceMode(winfs.ReplaceWriteThrough),
	)
	if err != nil {
		_ = s.PostJSON(map[string]string{"kind": "error", "message_key": "quickinput.layout_save_failed"})
	}
}

func (r *quickInputRole) fitInput(m webviewhost.Monitor, origin *webviewhost.WindowPoint) webviewhost.WindowBounds {
	p := r.geometry.prefs
	width := p.Width
	if width == 0 {
		width = 680
	}
	height := r.height
	if !r.inputExpanded {
		height = max(height, p.Compact)
	} else if p.Chat != 0 {
		height = p.Chat
	}
	return webviewhost.FitSizedWindow(m.Work, m.DPI, width, height, origin)
}

// WebView2 owns the client area. Its edge strips forward only the eight
// WMSZ values. Let USER32 run the modal tracking loop and own capture.
func (r *quickInputRole) startSizing(s *webviewhost.Surface, edge int) {
	hwnd := s.HWND()
	fg, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
	down, _, _ := webviewhost.User32DLL.NewProc("GetAsyncKeyState").Call(1)
	if edge < 1 || edge > 8 || r.geometry.sizing || fg != hwnd || down&webviewhost.KeyStateDown == 0 {
		return
	}
	webviewhost.User32DLL.NewProc("ReleaseCapture").Call()
	webviewhost.User32DLL.NewProc("PostMessageW").Call(hwnd, webviewhost.WmSysCommand, webviewhost.ScSize+uintptr(edge), 0)
}

func (r *quickInputRole) beginSizing(s *webviewhost.Surface, edge uintptr) {
	g := &r.geometry
	g.edge = edge
	_ = s.PostJSON(map[string]string{"kind": "size_start"})
	webviewhost.User32DLL.NewProc("GetWindowRect").Call(s.HWND(), uintptr(unsafe.Pointer(&g.before)))
}

func (r *quickInputRole) finishSizing(s *webviewhost.Surface) {
	g := &r.geometry
	if !g.sizing {
		return
	}
	g.sizing = false
	var after webviewhost.NativeRect
	hwnd := s.HWND()
	dpi, _, _ := webviewhost.User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
	ok, _, _ := webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&after)))
	if dpi == 0 || ok == 0 {
		return
	}
	before := g.before
	dip := func(px int32, minimum int) int {
		return min(maxLayoutDIP, max(minimum, (int(px)*webviewhost.BaseDPI+int(dpi)/2)/int(dpi)))
	}
	width, height := after.Right-after.Left, after.Bottom-after.Top
	prior := g.prefs
	if g.edge != 3 && g.edge != 6 && width != before.Right-before.Left {
		g.prefs.Width = dip(width, minimumWidth)
	}
	if g.edge != 1 && g.edge != 2 && height != before.Bottom-before.Top {
		if r.inputExpanded {
			g.prefs.Chat = dip(height, minimumChatHeight)
		} else {
			g.prefs.Compact = dip(height, webviewhost.MinimumSurfaceHeight)
		}
	}
	if prior != g.prefs {
		r.saveLayout(s)
	}
}

func (r *quickInputRole) limitTracking(s *webviewhost.Surface, param uintptr) {
	if param == 0 {
		return
	}
	var info *struct{ Reserved, MaxSize, MaxPosition, MinTrack, MaxTrack webviewhost.NativePoint }
	*(*uintptr)(unsafe.Pointer(&info)) = param
	id, _, _ := webviewhost.User32DLL.NewProc("MonitorFromWindow").Call(s.HWND(), 2)
	m, ok := webviewhost.MonitorDetails(id)
	if !ok {
		return
	}
	h := int32(webviewhost.MinimumSurfaceHeight)
	if r.inputExpanded {
		h = minimumChatHeight
	}
	bounds := webviewhost.FitSizedWindow(m.Work, m.DPI, maxLayoutDIP, maxLayoutDIP, nil)
	info.MaxTrack = webviewhost.NativePoint{X: bounds.Right - bounds.Left, Y: bounds.Bottom - bounds.Top}
	info.MinTrack = webviewhost.NativePoint{
		X: min(webviewhost.Scaled(minimumWidth, m.DPI), info.MaxTrack.X),
		Y: min(webviewhost.Scaled(h, m.DPI), info.MaxTrack.Y),
	}
}

// Windows reserves IDs >= 0xf000 and the low four bits of WM_SYSCOMMAND.
const restoreSizeCommand = 0x1f10

// WebView2 can open the system menu directly over app-region: drag,
// bypassing both the page's contextmenu and our caption mouse messages.
func (r *quickInputRole) updateLayoutMenu(s *webviewhost.Surface) {
	menu, _, _ := webviewhost.User32DLL.NewProc("GetSystemMenu").Call(s.HWND(), 0)
	if menu == 0 {
		return
	}
	label, _ := windows.UTF16PtrFromString(i18n.T(s.Locale(), "quickinput.restore_size"))
	state, _, _ := webviewhost.User32DLL.NewProc("GetMenuState").Call(menu, restoreSizeCommand, 0)
	if uint32(state) != 0xffffffff {
		webviewhost.User32DLL.NewProc("ModifyMenuW").Call(menu, restoreSizeCommand, 0, restoreSizeCommand, uintptr(unsafe.Pointer(label)))
		return
	}
	webviewhost.User32DLL.NewProc("AppendMenuW").Call(menu, webviewhost.MfSeparator, 0, 0)
	webviewhost.User32DLL.NewProc("AppendMenuW").Call(menu, 0, restoreSizeCommand, uintptr(unsafe.Pointer(label)))
}

func (r *quickInputRole) layoutMenu(s *webviewhost.Surface) {
	hwnd := s.HWND()
	menu, _, _ := webviewhost.User32DLL.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer webviewhost.User32DLL.NewProc("DestroyMenu").Call(menu)
	label, _ := windows.UTF16PtrFromString(i18n.T(s.Locale(), "quickinput.restore_size"))
	webviewhost.User32DLL.NewProc("AppendMenuW").Call(menu, 0, 1, uintptr(unsafe.Pointer(label)))
	var pt webviewhost.NativePoint
	webviewhost.User32DLL.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
	cmd, _, _ := webviewhost.User32DLL.NewProc("TrackPopupMenu").Call(menu, webviewhost.TpmReturnCmd|webviewhost.TpmRightButton, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
	if cmd == 1 {
		r.resetLayout(s)
	}
}

func (r *quickInputRole) resetLayout(s *webviewhost.Surface) {
	r.geometry.prefs = layoutPreferences{}
	r.saveLayout(s)
	_ = s.PostJSON(map[string]any{"kind": "layout_reset"})
	r.positionCurrent(s, nil)
}
