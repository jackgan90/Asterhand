//go:build windows

package quickinput

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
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
	before nativeRect
}

func loadLayout(home string) layoutPreferences {
	f, err := os.Open(filepath.Join(home, layoutFile))
	if err != nil {
		return layoutPreferences{}
	}
	defer f.Close()
	var p layoutPreferences
	data, err := io.ReadAll(io.LimitReader(f, 1025))
	valid := func(n, min int) bool { return n == 0 || n >= min && n <= maxLayoutDIP }
	if err != nil || len(data) > 1024 || json.Unmarshal(data, &p) != nil ||
		!valid(p.Width, minimumWidth) || !valid(p.Chat, minimumChatHeight) ||
		!valid(p.Compact, minimumSurfaceHeight) || p.Split < 0 || p.Split >= 10000 {
		return layoutPreferences{}
	}
	return p
}

func (s *nativeSurface) saveLayout() {
	data, _ := json.Marshal(s.geometry.prefs)
	if err := writePreferenceFile(filepath.Join(s.home, layoutFile), data); err != nil {
		_ = s.postJSON(map[string]string{"kind": "error", "message_key": "quickinput.layout_save_failed"})
	}
}

func (s *nativeSurface) fitInput(m surfaceMonitor, origin *windowPoint) windowBounds {
	p := s.geometry.prefs
	width := p.Width
	if width == 0 {
		width = 680
	}
	height := s.height
	if !s.inputExpanded {
		height = max(height, p.Compact)
	} else if p.Chat != 0 {
		height = p.Chat
	}
	return fitSizedWindow(m.work, m.dpi, width, height, origin)
}

// WebView2 owns the client area. Its edge strips forward only the eight
// WMSZ values. Let USER32 run the modal tracking loop and own capture.
func (s *nativeSurface) startSizing(edge int) {
	hwnd := s.hwnd.Load()
	fg, _, _ := uiDLL.NewProc("GetForegroundWindow").Call()
	down, _, _ := uiDLL.NewProc("GetAsyncKeyState").Call(1)
	if edge < 1 || edge > 8 || s.geometry.sizing || fg != hwnd || down&keyStateDown == 0 {
		return
	}
	uiDLL.NewProc("ReleaseCapture").Call()
	uiDLL.NewProc("PostMessageW").Call(hwnd, wmSysCommand, scSize+uintptr(edge), 0)
}

func (s *nativeSurface) beginSizing(edge uintptr) {
	g := &s.geometry
	g.edge = edge
	_ = s.postJSON(map[string]string{"kind": "size_start"})
	uiDLL.NewProc("GetWindowRect").Call(s.hwnd.Load(), uintptr(unsafe.Pointer(&g.before)))
}

func (s *nativeSurface) finishSizing() {
	g := &s.geometry
	if !g.sizing {
		return
	}
	g.sizing = false
	var after nativeRect
	hwnd := s.hwnd.Load()
	dpi, _, _ := uiDLL.NewProc("GetDpiForWindow").Call(hwnd)
	ok, _, _ := uiDLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&after)))
	if dpi == 0 || ok == 0 {
		return
	}
	before := g.before
	dip := func(px int32, minimum int) int {
		return min(maxLayoutDIP, max(minimum, (int(px)*baseDPI+int(dpi)/2)/int(dpi)))
	}
	width, height := after.Right-after.Left, after.Bottom-after.Top
	prior := g.prefs
	if g.edge != 3 && g.edge != 6 && width != before.Right-before.Left {
		g.prefs.Width = dip(width, minimumWidth)
	}
	if g.edge != 1 && g.edge != 2 && height != before.Bottom-before.Top {
		if s.inputExpanded {
			g.prefs.Chat = dip(height, minimumChatHeight)
		} else {
			g.prefs.Compact = dip(height, minimumSurfaceHeight)
		}
	}
	if prior != g.prefs {
		s.saveLayout()
	}
}

func (s *nativeSurface) limitTracking(param uintptr) {
	if param == 0 {
		return
	}
	var info *struct{ Reserved, MaxSize, MaxPosition, MinTrack, MaxTrack nativePoint }
	*(*uintptr)(unsafe.Pointer(&info)) = param
	id, _, _ := uiDLL.NewProc("MonitorFromWindow").Call(s.hwnd.Load(), 2)
	m, ok := monitorDetails(id)
	if !ok {
		return
	}
	h := int32(minimumSurfaceHeight)
	if s.inputExpanded {
		h = minimumChatHeight
	}
	bounds := fitSizedWindow(m.work, m.dpi, maxLayoutDIP, maxLayoutDIP, nil)
	info.MaxTrack = nativePoint{bounds.Right - bounds.Left, bounds.Bottom - bounds.Top}
	info.MinTrack = nativePoint{min(scaled(minimumWidth, m.dpi), info.MaxTrack.X), min(scaled(h, m.dpi), info.MaxTrack.Y)}
}

// Windows reserves IDs >= 0xf000 and the low four bits of WM_SYSCOMMAND.
const restoreSizeCommand = 0x1f10

// WebView2 can open the system menu directly over app-region: drag,
// bypassing both the page's contextmenu and our caption mouse messages.
func (s *nativeSurface) updateLayoutMenu() {
	if s.notification != nil || s.workerAction != nil || s.log != nil {
		return
	}
	menu, _, _ := uiDLL.NewProc("GetSystemMenu").Call(s.hwnd.Load(), 0)
	if menu == 0 {
		return
	}
	label, _ := windows.UTF16PtrFromString(i18n.T(s.locale, "quickinput.restore_size"))
	state, _, _ := uiDLL.NewProc("GetMenuState").Call(menu, restoreSizeCommand, 0)
	if uint32(state) != 0xffffffff {
		uiDLL.NewProc("ModifyMenuW").Call(menu, restoreSizeCommand, 0, restoreSizeCommand, uintptr(unsafe.Pointer(label)))
		return
	}
	uiDLL.NewProc("AppendMenuW").Call(menu, mfSeparator, 0, 0)
	uiDLL.NewProc("AppendMenuW").Call(menu, 0, restoreSizeCommand, uintptr(unsafe.Pointer(label)))
}

func (s *nativeSurface) layoutMenu() {
	hwnd := s.hwnd.Load()
	menu, _, _ := uiDLL.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer uiDLL.NewProc("DestroyMenu").Call(menu)
	label, _ := windows.UTF16PtrFromString(i18n.T(s.locale, "quickinput.restore_size"))
	uiDLL.NewProc("AppendMenuW").Call(menu, 0, 1, uintptr(unsafe.Pointer(label)))
	var pt nativePoint
	uiDLL.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
	cmd, _, _ := uiDLL.NewProc("TrackPopupMenu").Call(menu, tpmReturnCmd|tpmRightButton, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
	if cmd == 1 {
		s.resetLayout()
	}
}

func (s *nativeSurface) resetLayout() {
	s.geometry.prefs = layoutPreferences{}
	s.saveLayout()
	_ = s.postJSON(map[string]any{"kind": "layout_reset"})
	s.positionCurrent(nil)
}
