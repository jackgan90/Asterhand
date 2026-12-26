//go:build windows

package webviewhost

// SetWindowIcons binds the embedded application.ico resource group 1 (or the
// default system icon in unresourced go test binaries) at the window's DPI.
func (s *Surface) SetWindowIcons() {
	dpi, _, _ := User32DLL.NewProc("GetDpiForWindow").Call(s.hwnd.Load())
	if dpi == 0 {
		dpi = BaseDPI
	}
	for index, metric := range []uintptr{11, 49} { // SM_CXICON, SM_CXSMICON
		size, _, _ := User32DLL.NewProc("GetSystemMetricsForDpi").Call(metric, dpi)
		icon, _, _ := User32DLL.NewProc("LoadImageW").Call(s.instance, 1, 1, size, size, 0)
		if icon == 0 {
			shared, _, _ := User32DLL.NewProc("LoadIconW").Call(0, 32512)
			icon, _, _ = User32DLL.NewProc("CopyIcon").Call(shared)
		}
		if icon != 0 {
			kind := uintptr(1 - index) // ICON_BIG, ICON_SMALL
			User32DLL.NewProc("SendMessageW").Call(s.hwnd.Load(), WmSetIcon, kind, icon)
			if old := s.icons[index]; old != 0 {
				User32DLL.NewProc("DestroyIcon").Call(old)
			}
			s.icons[index] = icon
		}
	}
}

// ReleaseWindowIcons frees icon handles owned by the Surface.
func (s *Surface) ReleaseWindowIcons() {
	for index, icon := range s.icons {
		if icon != 0 {
			User32DLL.NewProc("DestroyIcon").Call(icon)
			s.icons[index] = 0
		}
	}
}
