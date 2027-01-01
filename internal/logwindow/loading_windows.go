//go:build windows

package logwindow

import (
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

// CSS #RRGGBB from tokens.css. The solid header is --surface-strong over --bg.
type loadingColors struct {
	background, foreground, line, header uintptr
}

func loadingPalette(theme string) loadingColors {
	if theme == "frost" {
		return loadingColors{0xf1f7ff, 0x172f49, 0xb5cce3, 0xfafcff}
	}
	return loadingColors{0x0d1421, 0xedf5ff, 0x35475e, 0x101928}
}

// GDI expects COLORREF (0x00BBGGRR).
func colorRef(rgb uintptr) uintptr {
	return (rgb&0xff)<<16 | rgb&0xff00 | rgb>>16
}

func (l *logSurface) invalidateLogShell(s *webviewhost.Surface) {
	webviewhost.User32DLL.NewProc("InvalidateRect").Call(s.HWND(), 0, 0)
}

func (l *logSurface) paintLogShell(s *webviewhost.Surface, hwnd uintptr) {
	var paint webviewhost.PaintStruct
	dc, _, _ := webviewhost.User32DLL.NewProc("BeginPaint").Call(hwnd, uintptr(unsafe.Pointer(&paint)))
	defer webviewhost.User32DLL.NewProc("EndPaint").Call(hwnd, uintptr(unsafe.Pointer(&paint)))
	g := loadingGeometry(hwnd)
	colors := loadingPalette(s.Theme())
	body := g.client
	body.Top = g.header.Bottom
	fillRect(dc, body, colors.background)
	fillRect(dc, g.header, colors.header)
	divider := g.header
	divider.Top = divider.Bottom - webviewhost.Scaled(1, g.dpi)
	fillRect(dc, divider, colors.line)

	paddedTitle := g.header
	paddedTitle.Left += webviewhost.Scaled(16, g.dpi)
	paddedTitle.Right = g.button.Left
	webviewhost.Gdi32DLL.NewProc("SetBkMode").Call(dc, 1) // TRANSPARENT
	webviewhost.Gdi32DLL.NewProc("SetTextColor").Call(dc, colorRef(colors.foreground))
	drawLogText(dc, paddedTitle, i18n.T(s.Locale(), l.TitleKey()), webviewhost.Scaled(14, g.dpi), true)
	l.loading.drawClose(dc, g, colors.foreground)

	padding := webviewhost.Scaled(24, g.dpi)
	body.Left += padding
	body.Right = max(body.Left+1, body.Right-padding)
	key := "quickinput.log.loading"
	if l.failed.Load() {
		key = "quickinput.log.failed_retry"
	}
	drawLogText(dc, body, i18n.T(s.Locale(), key), webviewhost.Scaled(16, g.dpi), false)
	if _, themed := s.NativeBorderColor(); !themed && !l.maximized {
		// Windows 10 has no DWM theme border. Keep the square frame visible.
		brush, _, _ := webviewhost.Gdi32DLL.NewProc("CreateSolidBrush").Call(colorRef(colors.line))
		webviewhost.User32DLL.NewProc("FrameRect").Call(dc, uintptr(unsafe.Pointer(&g.client)), brush)
		webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(brush)
	}
}

func fillRect(dc uintptr, rect webviewhost.NativeRect, rgb uintptr) {
	brush, _, _ := webviewhost.Gdi32DLL.NewProc("CreateSolidBrush").Call(colorRef(rgb))
	webviewhost.User32DLL.NewProc("FillRect").Call(dc, uintptr(unsafe.Pointer(&rect)), brush)
	webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(brush)
}

func drawLogText(dc uintptr, rect webviewhost.NativeRect, value string, size int32, title bool) {
	const (
		dtVCenter     = 0x0004
		dtSingleLine  = 0x0020
		dtNoPrefix    = 0x0800
		dtEndEllipsis = 0x8000
	)
	face, _ := windows.UTF16PtrFromString("Segoe UI")
	font, _, _ := webviewhost.Gdi32DLL.NewProc("CreateFontW").Call(
		uintptr(-size), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	old, _, _ := webviewhost.Gdi32DLL.NewProc("SelectObject").Call(dc, font)
	defer func() {
		webviewhost.Gdi32DLL.NewProc("SelectObject").Call(dc, old)
		webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(font)
	}()
	text, _ := windows.UTF16PtrFromString(value)
	draw := webviewhost.User32DLL.NewProc("DrawTextW")
	flags := uintptr(dtSingleLine | dtVCenter | dtNoPrefix | dtEndEllipsis)
	if !title {
		flags = webviewhost.DtWordBreak | webviewhost.DtCenter | dtNoPrefix
		measure := rect
		draw.Call(dc, uintptr(unsafe.Pointer(text)), ^uintptr(0), uintptr(unsafe.Pointer(&measure)), flags|webviewhost.DtCalcRect)
		height := measure.Bottom - measure.Top
		rect.Top += max(0, (rect.Bottom-rect.Top-height)/2)
	}
	draw.Call(dc, uintptr(unsafe.Pointer(text)), ^uintptr(0), uintptr(unsafe.Pointer(&rect)), flags)
}

func (bar loadingBar) drawClose(dc uintptr, g loadingLayout, color uintptr) {
	if bar.hover {
		fillRect(dc, g.button, 0xc42b1c) // desktop-chrome.css close:hover
		color = 0xffffff
	}
	x := (g.button.Left + g.button.Right) / 2
	y := (g.button.Top + g.button.Bottom) / 2
	if bar.hover && bar.pressed {
		y += webviewhost.Scaled(1, g.dpi)
	}
	half := webviewhost.Scaled(5, g.dpi)
	pen, _, _ := webviewhost.Gdi32DLL.NewProc("CreatePen").Call(0, uintptr(webviewhost.Scaled(1, g.dpi)), colorRef(color))
	old, _, _ := webviewhost.Gdi32DLL.NewProc("SelectObject").Call(dc, pen)
	for _, dy := range []int32{-half, half} {
		webviewhost.Gdi32DLL.NewProc("MoveToEx").Call(dc, uintptr(x-half), uintptr(y-dy), 0)
		webviewhost.Gdi32DLL.NewProc("LineTo").Call(dc, uintptr(x+half), uintptr(y+dy))
	}
	webviewhost.Gdi32DLL.NewProc("SelectObject").Call(dc, old)
	webviewhost.Gdi32DLL.NewProc("DeleteObject").Call(pen)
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
