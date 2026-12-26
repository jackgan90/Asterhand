//go:build windows

package capture

import (
	"fmt"
	"image"
	"math"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

func pinMenuItem(menu, id, flags uintptr, text string) {
	label, _ := windows.UTF16PtrFromString(text)
	webviewhost.User32DLL.NewProc("AppendMenuW").Call(menu, flags, id, uintptr(unsafe.Pointer(label)))
}

func pinMenuOptions(menu uintptr, title string, current int, choices []int, base int) {
	sub, _, _ := webviewhost.User32DLL.NewProc("CreatePopupMenu").Call()
	if sub == 0 {
		return
	}
	for _, v := range choices {
		flags := uintptr(0)
		if current == v {
			flags = 8
		}
		label := fmt.Sprintf("%d%%", v)
		if v < 0 {
			label = i18n.T(i18n.Effective(), "quickinput.capture.native.fit")
		}
		pinMenuItem(sub, uintptr(base+v), flags, label)
	}
	pinMenuItem(menu, sub, webviewhost.MfPopup, fmt.Sprintf("%s  (%d%%)", title, current))
}

func (p *pinWindow) menu(at image.Point) {
	menu, _, _ := webviewhost.User32DLL.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer webviewhost.User32DLL.NewProc("DestroyMenu").Call(menu)
	locale := i18n.Effective()
	add := func(id uintptr, key string) { pinMenuItem(menu, id, 0, i18n.T(locale, key)) }
	add(1, "quickinput.capture.native.copy")
	add(2, "quickinput.capture.native.save")
	add(3, "quickinput.capture.native.add")
	pinMenuItem(menu, 0, webviewhost.MfSeparator, "")
	pinMenuOptions(menu, i18n.T(locale, "quickinput.capture.native.zoom"), int(math.Round(100*p.scale)), []int{-1, 25, 50, 100, 150, 200}, 1000)
	pinMenuOptions(menu, i18n.T(locale, "quickinput.capture.native.opacity"), p.opacity, []int{0, 25, 50, 75, 100}, 2000)
	pinMenuItem(menu, 0, webviewhost.MfSeparator, "")
	add(4, "quickinput.capture.native.close")
	add(5, "quickinput.capture.native.close_all")
	pinMenuItem(menu, 0, 3, fmt.Sprintf("%d × %d px", p.source.X, p.source.Y))
	p.menuOpen = true
	cmd, _, _ := webviewhost.User32DLL.NewProc("TrackPopupMenu").Call(menu, webviewhost.TpmReturnCmd|webviewhost.TpmRightButton, uintptr(at.X), uintptr(at.Y), 0, p.hwnd, 0)
	p.menuOpen = false
	if cmd == 0 || p.locked {
		return
	}
	var code string
	switch cmd {
	case 1:
		code = copyCapture(p.pins.ctx, p.hwnd, p.png, p.dib)
	case 2:
		code = saveCapture(p.pins.ctx, p.hwnd, locale, p.png)
	case 3:
		webviewhost.AllowForegroundTransfer()
		p.emit("choose")
	case 4:
		p.requestClose()
	case 5:
		p.emit("all")
	case 999:
		p.zoom(at, 0)
	default:
		if cmd >= 2000 {
			p.setOpacity(int(cmd) - 2000)
		} else {
			p.zoom(at, float64(int(cmd)-1000)/100)
		}
	}
	if code != "" && code != "cancel" {
		Alert(p.hwnd, locale, code, webviewhost.MbIconWarning)
	}
}
