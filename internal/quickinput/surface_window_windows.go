//go:build windows

package quickinput

import (
	"context"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"golang.org/x/sys/windows"
)

func checkInteractiveDesktop() error {
	if windows.GetCurrentProcessToken().IsElevated() {
		return i18n.Err("err.quickinput.host_privilege_error")
	}
	return checkInteractiveSession()
}

func checkInteractiveSession() error {
	station, _, _ := uiDLL.NewProc("GetProcessWindowStation").Call()
	var flags struct{ Inherit, Reserved, Flags uint32 }
	var size uint32
	ok, _, _ := uiDLL.NewProc("GetUserObjectInformationW").Call(station, 1, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || flags.Flags&1 == 0 {
		return i18n.Err("err.quickinput.no_interactive_desktop")
	}
	return nil
}

func (s *nativeSurface) Toggle() {
	_ = s.toggle(nil)
}

func (s *nativeSurface) toggle(trace *quickInputActivationTrace) error {
	return s.showInput(trace, hostipc.Toggle)
}

func (s *nativeSurface) showInput(trace *quickInputActivationTrace, intent hostipc.Kind) error {
	return s.dispatch(context.Background(), func() {
		s.interruptCapture()
		preparing := s.pendingReveal != nil
		s.cancelInputReveal()
		s.finishActivationTrace(hostipc.ActivationInterrupted)
		s.activationTrace = trace
		s.sampleActivation(hostipc.ActivationUIStarted, 0, false)
		visible, _, _ := uiDLL.NewProc("IsWindowVisible").Call(s.hwnd.Load())
		foreground, _, _ := uiDLL.NewProc("GetForegroundWindow").Call()
		minimized, _, _ := uiDLL.NewProc("IsIconic").Call(s.hwnd.Load())
		if visible != 0 && minimized == 0 && foreground == s.hwnd.Load() {
			if intent == hostipc.Toggle {
				s.hide(true)
			} else {
				_ = s.postJSON(map[string]string{"kind": string(intent)})
			}
			s.finishActivationTrace(hostipc.ActivationInterrupted)
			return
		}
		if s.closing || !s.pageInitialized {
			s.finishActivationTrace(hostipc.ActivationNotReady)
			return
		}
		s.previous = foreground
		if intent == hostipc.OpenQuickInput && visible == 0 && (s.inputExpanded || preparing) {
			s.prepareQuickInput()
			return
		}
		s.presentInput(intent)
		if intent != hostipc.Toggle {
			_ = s.postJSON(map[string]string{"kind": string(intent)})
		}
	})
}

type inputReveal struct {
	id    string
	timer *time.Timer
}

// The editor owns the selected draft and its height. Resume the renderer
// without making the old conversation visible or starting its read receipts.
func (s *nativeSurface) prepareQuickInput() {
	id := model.ID()
	s.resume()
	// Only a stalled renderer needs a fallback. A normal reveal is driven
	// by the WebView message queue, including when no resize was needed.
	timer := time.AfterFunc(2*time.Second, func() {
		_ = s.dispatch(context.Background(), func() { s.revealPreparedInput(id) })
	})
	s.pendingReveal = &inputReveal{id: id, timer: timer}
	if err := s.postJSON(map[string]string{"kind": "quick_input", "id": id}); err != nil {
		s.revealPreparedInput(id)
	}
}

func (s *nativeSurface) cancelInputReveal() {
	if s.pendingReveal != nil {
		s.pendingReveal.timer.Stop()
		s.pendingReveal = nil
	}
}

func (s *nativeSurface) revealPreparedInput(id string) {
	if s.pendingReveal == nil || s.pendingReveal.id != id || s.closing {
		return
	}
	s.cancelInputReveal()
	s.presentInput(hostipc.OpenQuickInput)
}

func (s *nativeSurface) presentInput(intent hostipc.Kind) {
	if minimized, _, _ := uiDLL.NewProc("IsIconic").Call(s.hwnd.Load()); minimized != 0 {
		uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 4) // Restore without activating before placement.
	}
	s.positionForShow()
	s.sampleActivation(hostipc.ActivationPositioned, 0, false)
	s.activate(intent)
	s.scheduleActivationSample()
}

// Explicit activation is separate from Toggle. Shell activation/restoration
// never invokes the shortcut's hide action.
func (s *nativeSurface) activate(intent hostipc.Kind) {
	if s.closing || !s.pageInitialized {
		return
	}
	if s.activationTrace != nil {
		s.activationTrace.report.FirstShow = !s.activationAttempted
	}
	s.activationAttempted = true
	s.showContent(true)
	s.sampleActivation(hostipc.ActivationBeforeShow, 0, false)
	uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 9) // SW_RESTORE also clears a hidden minimized state.
	s.sampleActivation(hostipc.ActivationShown, 0, false)
	ok, _, _ := uiDLL.NewProc("SetForegroundWindow").Call(s.hwnd.Load())
	if intent == hostipc.Toggle {
		s.checkShortcutActivation(ok != 0)
	}
	if ok == 0 {
		if s.onFailure != nil {
			s.onFailure(&RegistrationError{Code: "focus_denied", Detail: i18n.T(i18n.Effective(), "err.quickinput.focus_denied_taskbar"), Key: "err.quickinput.focus_denied_taskbar"})
		}
		return
	}
	_ = s.controller.call(12, 0)
	_ = s.postJSON(map[string]string{"kind": "focus"})
}

// SetForegroundWindow can succeed while another ordinary window still covers
// the chat. Repair only this shortcut's immediate result, never a later sample.
func (s *nativeSurface) checkShortcutActivation(activated bool) {
	hwnd := s.hwnd.Load()
	before := readActivationSample(hwnd, hostipc.ActivationReturned, 0, activated)
	s.recordActivation(before)
	if !shortcutCovered(before) {
		return
	}
	hit := uintptr(before.Hit)
	// Leave owned popups, tool windows and non-activating overlays alone.
	root, _, _ := uiDLL.NewProc("GetAncestor").Call(hit, 3)                // GA_ROOTOWNER
	ex, _, _ := uiDLL.NewProc("GetWindowLongPtrW").Call(hit, ^uintptr(19)) // GWL_EXSTYLE
	const toolOrNoActivate = 0x00000080 | 0x08000000
	if root != hit || ex&(wsExTopmost|toolOrNoActivate) != 0 {
		return
	}
	// The user may have switched apps during hit testing. Never reactivate
	// the chat or schedule a retry if the Z-order change fails.
	foreground, _, _ := uiDLL.NewProc("GetForegroundWindow").Call()
	if foreground != hwnd || s.closing {
		return
	}
	const hwndTop = 0
	const flags = swpNoActivate | 0x0001 | 0x0002 | 0x0200 // NOSIZE | NOMOVE | NOOWNERZORDER
	ok, _, _ := uiDLL.NewProc("SetWindowPos").Call(hwnd, hwndTop, 0, 0, 0, 0, flags)
	s.recordActivation(readActivationSample(hwnd, hostipc.ActivationReorderReturned, hit, ok != 0))
}

func shortcutCovered(sample hostipc.ActivationSample) bool {
	return sample.Result && sample.Visible && !sample.Minimized && !sample.Topmost &&
		sample.Window != 0 && sample.Foreground == sample.Window &&
		sample.Hit != 0 && sample.Hit != sample.Window && !sample.HitTopmost
}

func (s *nativeSurface) showContent(visible bool) {
	if s.core == nil || !s.pageInitialized || s.contentVisible == visible {
		return
	}
	s.contentVisible = visible
	if visible {
		s.resume()
		_ = s.controller.call(4, 1)
		_ = s.postJSON(map[string]any{"kind": "visibility", "visible": true})
	} else {
		_ = s.postJSON(map[string]any{"kind": "visibility", "visible": false})
		s.suspend(nil)
	}
}

func (s *nativeSurface) hide(restore bool) {
	s.cancelInputReveal()
	s.stopAttention()
	s.showContent(false)
	foreground, _, _ := uiDLL.NewProc("GetForegroundWindow").Call()
	uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 0)
	if s.log != nil && !s.pageInitialized {
		return
	}
	// Snapshot/initialization may have resumed an already hidden WebView.
	s.suspend(nil)
	if restore && foreground == s.hwnd.Load() && s.previous != 0 {
		if valid, _, _ := uiDLL.NewProc("IsWindow").Call(s.previous); valid != 0 {
			uiDLL.NewProc("SetForegroundWindow").Call(s.previous)
		}
	}
}

func (s *nativeSurface) windowSizeChanged(hwnd, kind uintptr) {
	if s.controller == nil || s.closing {
		return
	}
	if kind == 1 { // SIZE_MINIMIZED is not an explicit Hide: keep the taskbar entry.
		s.showContent(false)
		return
	}
	var rect nativeRect
	uiDLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
	_ = s.controller.call(6, uintptr(unsafe.Pointer(&rect)))
	if visible, _, _ := uiDLL.NewProc("IsWindowVisible").Call(hwnd); visible != 0 {
		s.showContent(true)
		if !s.placing {
			s.positionCurrent(nil)
		}
	}
}

func (s *nativeSurface) windowEvent(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	if s.capture != nil {
		return s.capture.windowEvent(s, hwnd, message, wParam, lParam)
	}
	if s.notification != nil {
		return s.notificationWindowEvent(hwnd, message, wParam, lParam)
	}
	if s.workerAction != nil {
		return s.workerActionWindowEvent(hwnd, message, wParam, lParam)
	}
	if s.log != nil {
		return s.logWindowEvent(hwnd, message, wParam, lParam)
	}
	switch message {
	case 0x0083: // WM_NCCALCSIZE: keep the full client area on a resizable popup.
		return 0
	case 0x0024: // WM_GETMINMAXINFO
		s.limitTracking(lParam)
	case 0x0214: // WM_SIZING
		s.geometry.sizing = true
		return 1
	case 0x00a5: // WM_NCRBUTTONUP
		if wParam == 2 {
			s.layoutMenu()
			return 0
		}
		return defaultWindowEvent(hwnd, message, wParam, lParam)
	case 0x007b: // WM_CONTEXTMENU on the draggable caption
		if wParam == hwnd && lParam != ^uintptr(0) {
			s.layoutMenu()
		}
		return 0
	case 0x0005: // WM_SIZE
		s.windowSizeChanged(hwnd, wParam)
	case 0x0006: // WM_ACTIVATE: losing focus no longer hides the window.
		s.traceWindowActivation(wParam&0xffff != 0, lParam)
		if wParam&0xffff != 0 && wParam>>16 == 0 {
			s.stopAttention()
			s.showContent(true)
		}
		return defaultWindowEvent(hwnd, message, wParam, lParam)
	case 0x0007: // WM_SETFOCUS restores WebView keyboard navigation from the taskbar.
		if s.controller != nil && s.contentVisible && !s.closing {
			_ = s.controller.call(12, 0)
		}
	case 0x0232: // WM_EXITSIZEMOVE: only user movement records a new preferred position.
		s.finishSizing()
		s.rememberPlacement()
		s.positionCurrent(nil)
		_ = s.postJSON(map[string]string{"kind": "size_end"})
	case 0x007e: // WM_DISPLAYCHANGE
		s.positionCurrent(nil)
	case 0x02e0: // WM_DPICHANGED, use the OS-proposed anchor, never the foreground app.
		if lParam != 0 {
			// lParam points to an OS-owned RECT valid for this callback only.
			var suggested *nativeRect
			*(*uintptr)(unsafe.Pointer(&suggested)) = lParam
			s.positionCurrent(suggested)
		}
		s.setWindowIcons()
	case 0x001a: // WM_SETTINGCHANGE, including taskbar/work-area changes.
		if wParam == 0x002f {
			s.positionCurrent(nil)
		} // SPI_SETWORKAREA
		return defaultWindowEvent(hwnd, message, wParam, lParam)
	case 0x0112: // WM_SYSCOMMAND
		if wParam&0xfff0 == restoreSizeCommand {
			s.resetLayout()
			return 0
		}
		if wParam&0xfff0 == 0xf000 {
			s.beginSizing(wParam & 15)
		}
		if wParam&0xfff0 == 0xf030 {
			return 0
		} // No maximize.
		return defaultWindowEvent(hwnd, message, wParam, lParam)
	case 0x00a3: // WM_NCLBUTTONDBLCLK: title dragging must not add a maximize mode.
		return 0
	case 0x02b1:
		if wParam == 7 || wParam == 4 || wParam == 2 || wParam == 6 {
			s.cancelCaptureOnLock()
			s.hide(false)
		}
	default:
		return defaultWindowEvent(hwnd, message, wParam, lParam)
	}
	return 0
}

func defaultWindowEvent(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	result, _, _ := uiDLL.NewProc("DefWindowProcW").Call(hwnd, uintptr(message), wParam, lParam)
	return result
}
