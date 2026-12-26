//go:build windows

package logwindow

import (
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

func (l *logSurface) invalidateLogShell(s *webviewhost.Surface) {
	webviewhost.User32DLL.NewProc("InvalidateRect").Call(s.HWND(), 0, 1)
}

func (l *logSurface) paintLogShell(s *webviewhost.Surface, hwnd uintptr) {
	var paint webviewhost.PaintStruct
	dc, _, _ := webviewhost.User32DLL.NewProc("BeginPaint").Call(hwnd, uintptr(unsafe.Pointer(&paint)))
	defer webviewhost.User32DLL.NewProc("EndPaint").Call(hwnd, uintptr(unsafe.Pointer(&paint)))
	var rect webviewhost.NativeRect
	webviewhost.User32DLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
	background, foreground := uintptr(0x20130c), uintptr(0xf0e8dc)
	if s.Theme() == "frost" {
		background, foreground = 0xfaf4ee, 0x442d19
	}
	brush, _, _ := webviewhost.Gdi32DLL.NewProc("CreateSolidBrush").Call(background)
	defer webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(brush)
	webviewhost.User32DLL.NewProc("FillRect").Call(dc, uintptr(unsafe.Pointer(&rect)), brush)
	dpi, _, _ := webviewhost.User32DLL.NewProc("GetDpiForWindow").Call(hwnd)
	if dpi == 0 {
		dpi = webviewhost.BaseDPI
	}
	face, _ := windows.UTF16PtrFromString("Segoe UI")
	font, _, _ := webviewhost.Gdi32DLL.NewProc("CreateFontW").Call(uintptr(-int64(webviewhost.Scaled(16, uint32(dpi)))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	old, _, _ := webviewhost.Gdi32DLL.NewProc("SelectObject").Call(dc, font)
	defer func() {
		webviewhost.Gdi32DLL.NewProc("SelectObject").Call(dc, old)
		webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(font)
	}()
	webviewhost.Gdi32DLL.NewProc("SetBkMode").Call(dc, 1)
	webviewhost.Gdi32DLL.NewProc("SetTextColor").Call(dc, foreground)
	key := "quickinput.log.loading"
	if l.failed.Load() {
		key = "quickinput.log.failed_retry"
	}
	text, _ := windows.UTF16PtrFromString(i18n.T(s.Locale(), key))
	padding := webviewhost.Scaled(24, uint32(dpi))
	textRect := rect
	textRect.Left += padding
	textRect.Right = max(textRect.Left+1, textRect.Right-padding)
	webviewhost.User32DLL.NewProc("DrawTextW").Call(dc, uintptr(unsafe.Pointer(text)), ^uintptr(0), uintptr(unsafe.Pointer(&textRect)), webviewhost.DtCalcRect|webviewhost.DtWordBreak|webviewhost.DtCenter)
	height := textRect.Bottom - textRect.Top
	textRect.Top = max(0, (rect.Bottom-height)/2)
	textRect.Bottom = rect.Bottom
	webviewhost.User32DLL.NewProc("DrawTextW").Call(dc, uintptr(unsafe.Pointer(text)), ^uintptr(0), uintptr(unsafe.Pointer(&textRect)), webviewhost.DtWordBreak|webviewhost.DtCenter)
}

func (l *logSurface) showLogFailure(s *webviewhost.Surface) {
	if s.Closing() {
		return
	}
	l.failed.Store(true)
	s.SetContentVisible(false)
	if s.Controller() != nil {
		_ = s.Controller().Call(webviewhost.Wv2ControllerPutIsVisible, 0)
	}
	l.invalidateLogShell(s)
}
