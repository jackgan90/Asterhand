//go:build windows

package capture

import (
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

// The frame owns two interchangeable popups for its interior. At 0% a
// layered window loses hit testing, so a window without a drawing surface
// takes its place. No image pixels are needed to receive mouse input.
func (p *pinWindow) createWindows(instance uintptr, name *uint16) bool {
	const style = webviewhost.WsExNoActivate | webviewhost.WsExToolWindow | webviewhost.WsExTopmost
	create := webviewhost.User32DLL.NewProc("CreateWindowExW")
	popup := func(extra, owner uintptr) uintptr {
		hwnd, _, _ := create.Call(style|extra, uintptr(unsafe.Pointer(name)), 0, webviewhost.WsPopup, 0, 0, 1, 1, owner, 0, instance, 0)
		return hwnd
	}
	p.hwnd = popup(0, 0)
	if p.hwnd == 0 {
		return false
	}
	p.picture = popup(webviewhost.WsExLayered, p.hwnd)
	p.hitArea = popup(webviewhost.WsExNoRedirectionBitmap, p.hwnd)
	if p.picture == 0 || p.hitArea == 0 {
		webviewhost.User32DLL.NewProc("DestroyWindow").Call(p.hwnd)
		return false
	}
	pinWindows.Store(p.hwnd, p)
	pinWindows.Store(p.picture, p)
	pinWindows.Store(p.hitArea, p)
	return true
}

func (p *pinWindow) show() bool {
	if p.locked {
		return false
	}
	webviewhost.User32DLL.NewProc("ShowWindow").Call(p.hwnd, 4)
	return p.setOpacity(p.opacity)
}

func (p *pinWindow) setOpacity(percent int) bool {
	if p.locked {
		return false
	}
	percent = min(100, max(0, percent))
	if ok, _, _ := webviewhost.User32DLL.NewProc("SetLayeredWindowAttributes").Call(p.picture, 0, uintptr(percent*255/100), webviewhost.LwaAlpha); ok == 0 {
		return false
	}
	p.opacity = percent
	visible, hidden := p.picture, p.hitArea
	if percent == 0 {
		visible, hidden = p.hitArea, p.picture
	}
	webviewhost.User32DLL.NewProc("ShowWindow").Call(hidden, 0)
	webviewhost.User32DLL.NewProc("ShowWindow").Call(visible, 4) // SW_SHOWNOACTIVATE
	return true
}

func (p *pinWindow) positionWindows() bool {
	frame := p.windowBounds()
	resized := frame.Size() != p.framedSize
	if resized && !p.shapeFrame(frame.Dx(), frame.Dy()) {
		return false
	}
	// Keep even the hidden popup aligned so opacity changes never move the pin.
	hwnds := [...]uintptr{p.hwnd, p.picture, p.hitArea}
	batch, _, _ := webviewhost.User32DLL.NewProc("BeginDeferWindowPos").Call(uintptr(len(hwnds)))
	move := webviewhost.User32DLL.NewProc("DeferWindowPos")
	for _, hwnd := range hwnds {
		if batch == 0 {
			return false
		}
		rect := frame
		if hwnd != p.hwnd {
			rect = frame.Inset(pinBorderWidth)
		}
		batch, _, _ = move.Call(batch, hwnd, webviewhost.HwndTopmost, uintptr(rect.Min.X), uintptr(rect.Min.Y), uintptr(rect.Dx()), uintptr(rect.Dy()), webviewhost.SwpNoActivate)
	}
	if batch == 0 {
		return false
	}
	if ok, _, _ := webviewhost.User32DLL.NewProc("EndDeferWindowPos").Call(batch); ok == 0 {
		return false
	}
	if resized {
		p.framedSize = frame.Size()
		webviewhost.User32DLL.NewProc("InvalidateRect").Call(p.hwnd, 0, 0)
		webviewhost.User32DLL.NewProc("InvalidateRect").Call(p.picture, 0, 0)
	}
	return true
}

func (p *pinWindow) shapeFrame(width, height int) bool {
	rectangle := webviewhost.Gdi32DLL.NewProc("CreateRectRgn")
	outer, _, _ := rectangle.Call(0, 0, uintptr(width), uintptr(height))
	if outer == 0 {
		return false
	}
	inner, _, _ := rectangle.Call(pinBorderWidth, pinBorderWidth, uintptr(width-pinBorderWidth), uintptr(height-pinBorderWidth))
	release := webviewhost.Gdi32DLL.NewProc("DeleteObject")
	if inner == 0 {
		release.Call(outer)
		return false
	}
	defer release.Call(inner)
	const difference = 4 // RGN_DIFF
	kind, _, _ := webviewhost.Gdi32DLL.NewProc("CombineRgn").Call(outer, outer, inner, difference)
	if kind != 0 {
		// A successful SetWindowRgn transfers ownership of outer to Windows.
		if ok, _, _ := webviewhost.User32DLL.NewProc("SetWindowRgn").Call(p.hwnd, outer, 0); ok != 0 {
			return true
		}
	}
	release.Call(outer)
	return false
}
