//go:build windows

package inputhost

import (
	"context"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/inputassets"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

type inputReveal struct {
	id    string
	timer *time.Timer
}

type quickInputSurface struct {
	*webviewhost.Surface
	role *quickInputRole
}

type quickInputRole struct {
	pausedForCapture    string
	captureFocused      bool
	captureBehind       uintptr
	capturePicker       captureReveal
	draft               *Draft
	remoteDraft         *editorRelay
	waiters             map[string]chan struct{}
	height              int
	geometry            inputGeometry
	layoutID            string
	inputExpanded       bool
	pendingReveal       *inputReveal
	placements          map[string]webviewhost.WindowPlacement
	activationTrace     *quickInputActivationTrace
	activationAttempted bool
	chatSend            func(hostipc.Message) error
	commandSend         func(hostipc.Message) error
	editorSend          func(hostipc.Message) error
	activeEditor        *surfaceEditorRequest
	onFailure           func(error)
}

func startNativeSurface(home string, onMessage func(string), onFailure func(error), source ...*Draft) (*quickInputSurface, error) {
	return startConfiguredSurface(home, onMessage, onFailure, nil, source...)
}

func startConfiguredSurface(home string, onMessage func(string), onFailure func(error), relay *editorRelay, source ...*Draft) (*quickInputSurface, error) {
	role := newQuickInputRole(relay, onFailure, source...)
	s, err := webviewhost.StartSurface(webviewhost.Options{
		Home:      home,
		Role:      role,
		OnMessage: onMessage,
		OnFailure: onFailure,
	})
	if s == nil {
		return nil, err
	}
	return &quickInputSurface{Surface: s, role: role}, err
}

func newQuickInputRole(relay *editorRelay, onFailure func(error), source ...*Draft) *quickInputRole {
	draft := &Draft{}
	if len(source) != 0 && source[0] != nil {
		draft = source[0]
	}
	return &quickInputRole{
		draft:       draft,
		remoteDraft: relay,
		waiters:     map[string]chan struct{}{},
		height:      webviewhost.InitialSurfaceHeight,
		onFailure:   onFailure,
	}
}

// webviewhost.SurfaceRole & extension interfaces.
func (r *quickInputRole) TitleKey() string { return "brand.quickinput_window_title" }
func (r *quickInputRole) PageURL(*webviewhost.Surface) string {
	return inputassets.SurfaceOrigin + "/quick-input/index.html"
}
func (*quickInputRole) ContentSecurityPolicy() string { return inputassets.InputCSP }
func (*quickInputRole) ServeResource(_ *webviewhost.Surface, method, uri string) ([]byte, string, int) {
	return inputassets.InputResource(method, uri)
}
func (r *quickInputRole) ProfileDir(s *webviewhost.Surface) string {
	return filepath.Join(s.Home(), "quick-input-profile")
}
func (r *quickInputRole) WindowStyles() (uintptr, uintptr) {
	return webviewhost.WsPopup | webviewhost.WsSysMenu | webviewhost.WsMinimizeBox | webviewhost.WsThickFrame, webviewhost.WsExAppWindow
}
func (r *quickInputRole) UseNativeFrame() bool        { return true }
func (r *quickInputRole) TransparentBackground() bool { return false }
func (r *quickInputRole) OnWindowCreated(s *webviewhost.Surface) {
	r.geometry.prefs = loadLayout(s.Home())
	r.updateLayoutMenu(s)
	r.positionForShow(s)
}
func (r *quickInputRole) OnWindowReady(*webviewhost.Surface) {}
func (r *quickInputRole) HandleMessage(s *webviewhost.Surface, raw string) {
	r.bridgeMessage(s, raw)
}
func (r *quickInputRole) OnClose(s *webviewhost.Surface) { s.Hide(true) }
func (r *quickInputRole) OnBeforeClose(s *webviewhost.Surface) {
	r.finishActivationTrace(s, hostipc.ActivationInterrupted)
}
func (r *quickInputRole) OnBeforeHide(*webviewhost.Surface) { r.cancelInputReveal() }
func (r *quickInputRole) CanSuspend(*webviewhost.Surface) bool {
	return r.activeEditor == nil && r.pendingReveal == nil && r.pausedForCapture == ""
}
func (r *quickInputRole) SkipSuspendOnHide(*webviewhost.Surface) bool { return false }
func (r *quickInputRole) OnThemeUpdated(*webviewhost.Surface, string) {}
func (r *quickInputRole) OnLocaleUpdated(s *webviewhost.Surface, _ string) {
	if s.HWND() != 0 {
		r.updateLayoutMenu(s)
	}
}

func (s *quickInputSurface) Toggle() {
	_ = s.toggle(nil)
}

func (s *quickInputSurface) toggle(trace *quickInputActivationTrace) error {
	return s.showInput(trace, hostipc.Toggle)
}

func (s *quickInputSurface) showInput(trace *quickInputActivationTrace, intent hostipc.Kind) error {
	return s.Dispatch(context.Background(), func() {
		r := s.role
		r.interruptCapture(s.Surface)
		preparing := r.pendingReveal != nil
		r.cancelInputReveal()
		r.finishActivationTrace(s.Surface, hostipc.ActivationInterrupted)
		r.activationTrace = trace
		r.sampleActivation(s.Surface, hostipc.ActivationUIStarted, 0, false)
		visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND())
		foreground, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
		minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(s.HWND())
		if visible != 0 && minimized == 0 && foreground == s.HWND() {
			if intent == hostipc.Toggle {
				s.Hide(true)
			} else {
				_ = s.PostJSON(map[string]string{"kind": string(intent)})
			}
			r.finishActivationTrace(s.Surface, hostipc.ActivationInterrupted)
			return
		}
		if s.Closing() || !s.PageInitialized() {
			r.finishActivationTrace(s.Surface, hostipc.ActivationNotReady)
			return
		}
		s.SetPreviousForeground(foreground)
		if intent == hostipc.OpenQuickInput && (r.inputExpanded || preparing) {
			r.prepareQuickInput(s.Surface)
			return
		}
		r.presentInput(s.Surface, intent)
		if intent != hostipc.Toggle {
			_ = s.PostJSON(map[string]string{"kind": string(intent)})
		}
	})
}

// Measure the selected draft before restoring or activating the window.
func (r *quickInputRole) prepareQuickInput(s *webviewhost.Surface) {
	id := model.ID()
	if !s.ContentVisible() {
		s.Resume()
	}
	// Only a stalled renderer needs a fallback. A normal reveal is driven
	// by the WebView message queue, including when no resize was needed.
	timer := time.AfterFunc(2*time.Second, func() {
		_ = s.Dispatch(context.Background(), func() { r.revealPreparedInput(s, id) })
	})
	r.pendingReveal = &inputReveal{id: id, timer: timer}
	if err := s.PostJSON(map[string]string{"kind": "quick_input", "id": id}); err != nil {
		r.revealPreparedInput(s, id)
	}
}

func (r *quickInputRole) cancelInputReveal() {
	if r.pendingReveal != nil {
		r.pendingReveal.timer.Stop()
		r.pendingReveal = nil
	}
}

func (r *quickInputRole) revealPreparedInput(s *webviewhost.Surface, id string) {
	if r.pendingReveal == nil || r.pendingReveal.id != id || s.Closing() {
		return
	}
	r.cancelInputReveal()
	r.presentInput(s, hostipc.OpenQuickInput)
}

func (r *quickInputRole) presentInput(s *webviewhost.Surface, intent hostipc.Kind) {
	r.positionForShow(s)
	r.sampleActivation(s, hostipc.ActivationPositioned, 0, false)
	r.activate(s, intent)
	r.scheduleActivationSample(s)
}

// Explicit activation is separate from Toggle. Shell activation/restoration
// never invokes the shortcut's hide action.
func (r *quickInputRole) activate(s *webviewhost.Surface, intent hostipc.Kind) {
	if s.Closing() || !s.PageInitialized() {
		return
	}
	if r.activationTrace != nil {
		r.activationTrace.report.FirstShow = !r.activationAttempted
	}
	r.activationAttempted = true
	s.ShowContent(true)
	r.sampleActivation(s, hostipc.ActivationBeforeShow, 0, false)
	webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 9) // SW_RESTORE also clears a hidden minimized state.
	r.sampleActivation(s, hostipc.ActivationShown, 0, false)
	ok, _, _ := webviewhost.User32DLL.NewProc("SetForegroundWindow").Call(s.HWND())
	if intent == hostipc.Toggle {
		r.checkShortcutActivation(s, ok != 0)
	}
	if ok == 0 {
		s.NotifyFailure(&webviewhost.Error{
			Code:   "focus_denied",
			Detail: i18n.T(i18n.Effective(), "err.quickinput.focus_denied_taskbar"),
			Key:    "err.quickinput.focus_denied_taskbar",
		})
		return
	}
	_ = s.Controller().Call(webviewhost.Wv2ControllerMoveFocus, 0)
	_ = s.PostJSON(map[string]string{"kind": "focus"})
}

// SetForegroundWindow can succeed while another ordinary window still covers
// the chat. Repair only this shortcut's immediate result, never a later sample.
func (r *quickInputRole) checkShortcutActivation(s *webviewhost.Surface, activated bool) {
	hwnd := s.HWND()
	before := readActivationSample(hwnd, hostipc.ActivationReturned, 0, activated)
	r.recordActivation(before)
	if !shortcutCovered(before) {
		return
	}
	hit := uintptr(before.Hit)
	// Leave owned popups, tool windows and non-activating overlays alone.
	root, _, _ := webviewhost.User32DLL.NewProc("GetAncestor").Call(hit, 3) // GA_ROOTOWNER
	ex, _, _ := webviewhost.User32DLL.NewProc("GetWindowLongPtrW").Call(hit, webviewhost.GwlExStyle)
	if root != hit || ex&(webviewhost.WsExTopmost|webviewhost.WsExToolWindow|webviewhost.WsExNoActivate) != 0 {
		return
	}
	// The user may have switched apps during hit testing. Never reactivate
	// the chat or schedule a retry if the Z-order change fails.
	foreground, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
	if foreground != hwnd || s.Closing() {
		return
	}
	const flags = webviewhost.SwpNoActivate | webviewhost.SwpNoSize | webviewhost.SwpNoMove | webviewhost.SwpNoOwnerZOrder
	ok, _, _ := webviewhost.User32DLL.NewProc("SetWindowPos").Call(hwnd, webviewhost.HwndTop, 0, 0, 0, 0, flags)
	r.recordActivation(readActivationSample(hwnd, hostipc.ActivationReorderReturned, hit, ok != 0))
}

func shortcutCovered(sample hostipc.ActivationSample) bool {
	return sample.Result && sample.Visible && !sample.Minimized && !sample.Topmost &&
		sample.Window != 0 && sample.Foreground == sample.Window &&
		sample.Hit != 0 && sample.Hit != sample.Window && !sample.HitTopmost
}

func (s *quickInputSurface) Snapshot(ctx context.Context) error {
	id, done := model.ID(), make(chan struct{})
	if err := s.Dispatch(ctx, func() {
		if len(s.role.waiters) >= 8 {
			return
		}
		s.role.waiters[id] = done
		s.Resume()
		_ = s.PostJSON(map[string]string{"kind": "snapshot", "id": id})
	}); err != nil {
		return err
	}
	select {
	case <-done:
		return nil
	case <-s.Done():
		return i18n.Err("err.quickinput.surface_closed")
	case <-ctx.Done():
		_ = s.Dispatch(context.Background(), func() { s.role.cancelSnapshot(s.Surface, id) })
		return ctx.Err()
	case <-time.After(2 * time.Second):
		_ = s.Dispatch(context.Background(), func() { s.role.cancelSnapshot(s.Surface, id) })
		return i18n.Err("err.quickinput.snapshot_ime")
	}
}

func (r *quickInputRole) completeSnapshot(s *webviewhost.Surface, id string) {
	if done, ok := r.waiters[id]; ok {
		delete(r.waiters, id)
		if visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND()); visible == 0 {
			s.Suspend(func() { close(done) })
		} else {
			close(done)
		}
	}
}

func (r *quickInputRole) cancelSnapshot(s *webviewhost.Surface, id string) {
	delete(r.waiters, id)
	if r.remoteDraft != nil {
		r.remoteDraft.cancelSnapshot(id)
	}
	if visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND()); visible == 0 {
		s.Suspend(nil)
	}
}

func (r *quickInputRole) placementOrigin(monitor webviewhost.Monitor) *webviewhost.WindowPoint {
	if saved, exists := r.placements[monitor.Name]; exists {
		point := saved.Point(monitor.Work, monitor.DPI)
		return &point
	}
	return nil
}

func (r *quickInputRole) positionForShow(s *webviewhost.Surface) {
	monitor, ok := webviewhost.MonitorDetails(webviewhost.ForegroundMonitor())
	if !ok {
		return
	}
	bounds := r.fitInput(monitor, r.placementOrigin(monitor))
	if minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(s.HWND()); minimized != 0 {
		// Restore directly to the measured bounds. ShowWindow followed by
		// SetWindowPos would first expose the previous conversation size.
		s.SetPlacing(true)
		defer s.SetPlacing(false)
		restoreInputWindow(s.HWND(), monitor, bounds)
		r.postLayoutApplied(s)
		return
	}
	r.applyBounds(s, bounds)
}

func restoreInputWindow(hwnd uintptr, monitor webviewhost.Monitor, bounds webviewhost.WindowBounds) {
	// WINDOWPLACEMENT uses workspace coordinates for a non-tool window.
	dx, dy := monitor.Work.Left-monitor.Bounds.Left, monitor.Work.Top-monitor.Bounds.Top
	var placement struct {
		Length, Flags, ShowCmd uint32
		Min, Max               webviewhost.NativePoint
		Normal                 webviewhost.NativeRect
	}
	placement.Length = uint32(unsafe.Sizeof(placement))
	placement.ShowCmd = 4 // SW_SHOWNOACTIVATE
	placement.Normal = webviewhost.NativeRect{
		Left: bounds.Left - dx, Top: bounds.Top - dy, Right: bounds.Right - dx, Bottom: bounds.Bottom - dy,
	}
	webviewhost.User32DLL.NewProc("SetWindowPlacement").Call(hwnd, uintptr(unsafe.Pointer(&placement)))
}

func (r *quickInputRole) positionCurrent(s *webviewhost.Surface, suggested *webviewhost.NativeRect) {
	if s.Placing() || s.Closing() || r.geometry.sizing {
		return
	}
	if minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(s.HWND()); minimized != 0 {
		return
	}
	var current webviewhost.NativeRect
	if ok, _, _ := webviewhost.User32DLL.NewProc("GetWindowRect").Call(s.HWND(), uintptr(unsafe.Pointer(&current))); ok == 0 {
		return
	}
	if suggested != nil {
		current = *suggested
	}
	monitorID, _, _ := webviewhost.User32DLL.NewProc("MonitorFromRect").Call(uintptr(unsafe.Pointer(&current)), 2)
	monitor, ok := webviewhost.MonitorDetails(monitorID)
	if !ok {
		return
	}
	origin := r.placementOrigin(monitor)
	if suggested != nil {
		point := webviewhost.WindowPoint{X: current.Left, Y: current.Top}
		origin = &point
	}
	r.applyBounds(s, r.fitInput(monitor, origin))
}

func (r *quickInputRole) applyBounds(s *webviewhost.Surface, bounds webviewhost.WindowBounds) {
	s.SetPlacing(true)
	defer s.SetPlacing(false)
	// HWND_NOTOPMOST + SWP_NOACTIVATE: resizing must not change application focus.
	webviewhost.User32DLL.NewProc("SetWindowPos").Call(s.HWND(), webviewhost.HwndNoTopmost, uintptr(bounds.Left), uintptr(bounds.Top),
		uintptr(bounds.Right-bounds.Left), uintptr(bounds.Bottom-bounds.Top), webviewhost.SwpNoActivate|webviewhost.SwpFrameChanged)
	r.postLayoutApplied(s)
}

func (r *quickInputRole) postLayoutApplied(s *webviewhost.Surface) {
	if s.Core() == nil || r.layoutID == "" || s.Closing() {
		return
	}
	var client webviewhost.NativeRect
	if ok, _, _ := webviewhost.User32DLL.NewProc("GetClientRect").Call(s.HWND(), uintptr(unsafe.Pointer(&client))); ok == 0 {
		return
	}
	dpi, _, _ := webviewhost.User32DLL.NewProc("GetDpiForWindow").Call(s.HWND())
	if dpi == 0 {
		return
	}
	_ = s.PostJSON(map[string]any{"kind": "layout_applied", "generation": s.Epoch(), "id": r.layoutID,
		"compact": r.geometry.prefs.Compact, "height": float64(client.Bottom-client.Top) * webviewhost.BaseDPI / float64(dpi)})
}

func (r *quickInputRole) rememberPlacement(s *webviewhost.Surface) {
	if s.Placing() {
		return
	}
	if minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(s.HWND()); minimized != 0 {
		return
	}
	var bounds webviewhost.NativeRect
	if ok, _, _ := webviewhost.User32DLL.NewProc("GetWindowRect").Call(s.HWND(), uintptr(unsafe.Pointer(&bounds))); ok == 0 {
		return
	}
	monitorID, _, _ := webviewhost.User32DLL.NewProc("MonitorFromWindow").Call(s.HWND(), 2)
	monitor, ok := webviewhost.MonitorDetails(monitorID)
	if !ok {
		return
	}
	if r.placements == nil {
		r.placements = make(map[string]webviewhost.WindowPlacement)
	}
	// A session cannot accumulate unbounded records from virtual displays.
	if _, exists := r.placements[monitor.Name]; !exists && len(r.placements) >= 16 {
		for key := range r.placements {
			delete(r.placements, key)
			break
		}
	}
	r.placements[monitor.Name] = webviewhost.RememberWindow(monitor.Work, monitor.DPI, bounds)
}

func (r *quickInputRole) windowSizeChanged(s *webviewhost.Surface, hwnd, kind uintptr) {
	if s.Controller() == nil || s.Closing() {
		return
	}
	if kind == webviewhost.SizeMinimized { // SIZE_MINIMIZED is not an explicit Hide: keep the taskbar entry.
		s.ShowContent(false)
		return
	}
	var rect webviewhost.NativeRect
	webviewhost.User32DLL.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
	_ = s.Controller().Call(webviewhost.Wv2ControllerPutBounds, uintptr(unsafe.Pointer(&rect)))
	if visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd); visible != 0 {
		s.ShowContent(true)
		if !s.Placing() {
			r.positionCurrent(s, nil)
		}
	}
}

func (r *quickInputRole) HandleWindowEvent(s *webviewhost.Surface, hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case webviewhost.WmNCActivate:
		// Preserve activation, but skip the default sizing-border repaint
		// while the WebView is preparing its first frame.
		if minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(hwnd); minimized == 0 {
			lParam = ^uintptr(0) // WM_NCACTIVATE: -1 suppresses nonclient repaint.
		}
		return webviewhost.DefaultWindowEvent(hwnd, message, wParam, lParam)
	case webviewhost.WmNCCalcSize: // Keep the full client area on a resizable popup.
		return 0
	case webviewhost.WmGetMinMaxInfo:
		r.limitTracking(s, lParam)
	case webviewhost.WmSizing:
		r.geometry.sizing = true
		return 1
	case webviewhost.WmNCRButtonUp:
		if wParam == 2 {
			r.layoutMenu(s)
			return 0
		}
		return webviewhost.DefaultWindowEvent(hwnd, message, wParam, lParam)
	case webviewhost.WmContextMenu: // Draggable caption context menu.
		if wParam == hwnd && lParam != ^uintptr(0) {
			r.layoutMenu(s)
		}
		return 0
	case webviewhost.WmSize:
		r.windowSizeChanged(s, hwnd, wParam)
	case webviewhost.WmActivate: // Losing focus no longer hides the window.
		r.traceWindowActivation(s, wParam&0xffff != 0, lParam)
		if wParam&0xffff != 0 && wParam>>16 == 0 {
			s.StopAttention()
			s.ShowContent(true)
		}
		return webviewhost.DefaultWindowEvent(hwnd, message, wParam, lParam)
	case webviewhost.WmSetFocus: // Restore WebView keyboard navigation from the taskbar.
		if s.Controller() != nil && s.ContentVisible() && !s.Closing() {
			_ = s.Controller().Call(webviewhost.Wv2ControllerMoveFocus, 0)
		}
	case webviewhost.WmExitSizeMove: // Only user movement records a new preferred position.
		r.finishSizing(s)
		r.rememberPlacement(s)
		r.positionCurrent(s, nil)
		_ = s.PostJSON(map[string]string{"kind": "size_end"})
	case webviewhost.WmDisplayChange:
		r.positionCurrent(s, nil)
	case webviewhost.WmDPIChanged: // Use the OS-proposed anchor, never the foreground app.
		if lParam != 0 {
			// lParam points to an OS-owned RECT valid for this callback only.
			var suggested *webviewhost.NativeRect
			*(*uintptr)(unsafe.Pointer(&suggested)) = lParam
			r.positionCurrent(s, suggested)
		}
		s.SetWindowIcons()
	case webviewhost.WmSettingChange: // Includes taskbar/work-area changes.
		if wParam == webviewhost.SpiSetWorkArea {
			r.positionCurrent(s, nil)
		}
		return webviewhost.DefaultWindowEvent(hwnd, message, wParam, lParam)
	case webviewhost.WmSysCommand:
		if wParam&webviewhost.ScMask == restoreSizeCommand {
			r.resetLayout(s)
			return 0
		}
		if wParam&webviewhost.ScMask == webviewhost.ScSize {
			r.beginSizing(s, wParam&15)
		}
		if wParam&webviewhost.ScMask == webviewhost.ScMaximize {
			return 0
		} // No maximize.
		return webviewhost.DefaultWindowEvent(hwnd, message, wParam, lParam)
	case webviewhost.WmNCLButtonDblClk: // Title dragging must not add a maximize mode.
		return 0
	case webviewhost.WmWTSSessionChange:
		if wParam == 7 || wParam == 4 || wParam == 2 || wParam == 6 {
			r.cancelCaptureOnLock(s)
			s.Hide(false)
		}
	default:
		return webviewhost.DefaultWindowEvent(hwnd, message, wParam, lParam)
	}
	return 0
}
