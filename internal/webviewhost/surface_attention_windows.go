//go:build windows

package webviewhost

import "unsafe"

const FlashTaskbarUntilForeground = 0x00000002 | 0x0000000c // FLASHW_TRAY | FLASHW_TIMERNOFG

// Field order and natural pointer padding match Win32 FLASHWINFO on amd64/arm64.
type flashWindowInfo struct {
	Size    uint32
	Window  uintptr
	Flags   uint32
	Count   uint32
	Timeout uint32
}

// ReplyCompleted flashes the taskbar button when the window is visible in the
// background. All attention state and window queries belong to the UI thread.
func (s *Surface) ReplyCompleted() {
	if s.closing || s.attention || s.hwnd.Load() == 0 {
		return
	}
	hwnd := s.hwnd.Load()
	visible, _, _ := User32DLL.NewProc("IsWindowVisible").Call(hwnd)
	foreground, _, _ := User32DLL.NewProc("GetForegroundWindow").Call()
	if visible == 0 || foreground == hwnd {
		return
	}
	s.attention = true
	s.FlashTaskbar(FlashTaskbarUntilForeground)
}

// StopAttention halts any active taskbar flashing.
func (s *Surface) StopAttention() {
	if !s.attention {
		return
	}
	s.attention = false
	s.FlashTaskbar(0) // FLASHW_STOP
}

// FlashTaskbar issues FlashWindowEx with the requested flags.
func (s *Surface) FlashTaskbar(flags uint32) {
	hwnd := s.hwnd.Load()
	if hwnd == 0 {
		return
	}
	info := flashWindowInfo{Window: hwnd, Flags: flags}
	if flags != 0 {
		info.Count = ^uint32(0)
	}
	info.Size = uint32(unsafe.Sizeof(info))
	// Return value is the previous active-caption state, not a success flag.
	User32DLL.NewProc("FlashWindowEx").Call(uintptr(unsafe.Pointer(&info)))
}
