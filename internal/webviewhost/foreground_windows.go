//go:build windows

package webviewhost

const allowAnyForeground = ^uintptr(0) // ASFW_ANY

// AllowForegroundTransfer grants ASFW_ANY from the current foreground process
// so a sibling desktop host can take foreground on handoff.
func AllowForegroundTransfer() {
	User32DLL.NewProc("AllowSetForegroundWindow").Call(allowAnyForeground)
}

// ActivateForeground asks Windows to activate an already shown window. When
// Windows refuses (for example a request relayed from the browser), the window
// stays shown and its taskbar entry flashes until the user switches to it. It
// deliberately does not attach to another thread's input queue.
func (s *Surface) ActivateForeground() bool {
	hwnd := s.hwnd.Load()
	User32DLL.NewProc("SetForegroundWindow").Call(hwnd)
	if foreground, _, _ := User32DLL.NewProc("GetForegroundWindow").Call(); foreground == hwnd {
		return true
	}
	s.FlashTaskbar(FlashTaskbarUntilForeground)
	return false
}
