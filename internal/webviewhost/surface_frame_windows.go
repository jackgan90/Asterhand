//go:build windows

package webviewhost

import "unsafe"

const (
	dwmWindowCornerPreference = 33 // DWMWA_WINDOW_CORNER_PREFERENCE (Windows 11)
	dwmBorderColor            = 34 // DWMWA_BORDER_COLOR (Windows 11)
	dwmCornerRound            = 2  // DWMWCP_ROUND
)

// Theme line colors as COLORREF (0x00BBGGRR), matching --line in sharedassets/tokens.css.
var frameColors = map[string]uint32{"star": 0x005e4735, "frost": 0x00e3ccb5}

// SetWindowAttribute applies a uint32 DWM attribute to hwnd when supported.
func SetWindowAttribute(hwnd uintptr, attribute uintptr, value uint32) bool {
	proc := DwmDLL.NewProc("DwmSetWindowAttribute")
	if proc.Find() != nil {
		return false
	}
	result, _, _ := proc.Call(hwnd, attribute, uintptr(unsafe.Pointer(&value)), unsafe.Sizeof(value))
	return result == 0
}

// ApplyWindowFrame asks Windows 11 DWM for rounded corners and border color.
// Systems without the attribute keep square corners drawn by the page.
func (s *Surface) ApplyWindowFrame() {
	if !s.usesNativeFrame() {
		return
	}
	s.nativeCorners = SetWindowAttribute(s.hwnd.Load(), dwmWindowCornerPreference, dwmCornerRound)
	s.ApplyFrameColor()
}

// ApplyFrameColor synchronizes the Windows 11 DWM border color with the theme.
func (s *Surface) ApplyFrameColor() {
	if !s.usesNativeFrame() || !s.nativeCorners {
		return
	}
	color, ok := frameColors[s.theme]
	if !ok {
		color = frameColors["star"]
	}
	s.nativeBorder = nil
	if SetWindowAttribute(s.hwnd.Load(), dwmBorderColor, color) {
		s.nativeBorder = &color
	}
}

// NativeBorderColor reports the last color successfully set on this HWND.
// DWMWA_BORDER_COLOR is a set-only attribute in dwmapi.h. Call on the STA.
func (s *Surface) NativeBorderColor() (uint32, bool) {
	if s.nativeBorder == nil {
		return 0, false
	}
	return *s.nativeBorder, true
}
