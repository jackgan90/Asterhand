//go:build windows

package quickinput

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/packaging"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

var uiDLL = windows.NewLazySystemDLL("user32.dll")
var oleDLL = windows.NewLazySystemDLL("ole32.dll")
var uiHosts sync.Map
var uiSequence atomic.Uint32
var uiWindowProc = windows.NewCallback(surfaceWindowProc)

type nativePoint struct{ X, Y int32 }
type nativeRect = windowBounds
type nativeMessage struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          nativePoint
	Private        uint32
}
type nativeWindowClass struct {
	Size, Style                        uint32
	Procedure                          uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	SmallIcon                          uintptr
}

type nativeSurface struct {
	capture          *captureSurface
	pausedForCapture string
	captureFocused   bool
	captureBehind    uintptr
	capturePicker    captureReveal
	log              *logSurface
	notification     *notificationSurface
	workerAction     *workerActionSurface

	hwnd                          atomic.Uintptr
	ready                         chan error
	done                          chan struct{}
	commands                      chan func()
	initialized                   bool
	closing                       bool
	attention                     bool
	nativeCorners                 bool
	environment, controller, core *comRef
	subscriptions                 []eventSubscription
	class                         *uint16
	instance                      uintptr
	home                          string
	version                       string
	browserExited                 bool
	exitSubscription              *eventSubscription
	closeStarted                  time.Time
	closeError                    error
	draft                         *Draft
	remoteDraft                   *editorRelay
	theme                         string
	locale                        string
	epoch                         string
	documentReady                 bool
	pageInitialized               bool
	creationPending               bool
	powerGeneration               uint64
	wantsSuspended                bool
	waiters                       map[string]chan struct{}
	previous                      uintptr
	height                        int
	geometry                      inputGeometry
	layoutID                      string
	inputExpanded                 bool
	pendingReveal                 *inputReveal
	placements                    map[string]windowPlacement
	placing                       bool
	contentVisible                bool
	activationTrace               *quickInputActivationTrace
	activationAttempted           bool
	icons                         [2]uintptr
	chatSend                      func(hostipc.Message) error
	commandSend                   func(hostipc.Message) error
	editorSend                    func(hostipc.Message) error
	activeEditor                  *surfaceEditorRequest
	onMessage                     func(string)
	onFailure                     func(error)
}

func startNativeSurface(home string, onMessage func(string), onFailure func(error), source ...*Draft) (*nativeSurface, error) {
	return startConfiguredSurface(home, onMessage, onFailure, nil, source...)
}

func startConfiguredSurface(home string, onMessage func(string), onFailure func(error), relay *editorRelay, source ...*Draft) (*nativeSurface, error) {
	return startWindowSurface(home, onMessage, onFailure, relay, nil, source...)
}

func newWindowSurface(home string, onMessage func(string), onFailure func(error), relay *editorRelay, log *logSurface, source ...*Draft) *nativeSurface {
	s := &nativeSurface{log: log, home: home, ready: make(chan error, 1), done: make(chan struct{}), commands: make(chan func(), 32), onMessage: onMessage, onFailure: onFailure}
	s.remoteDraft = relay
	s.height = initialSurfaceHeight
	s.draft, s.theme, s.locale, s.epoch, s.waiters = &Draft{}, "star", i18n.Effective(), model.ID(), map[string]chan struct{}{}
	if len(source) != 0 {
		s.draft = source[0]
	}
	return s
}

func startWindowSurface(home string, onMessage func(string), onFailure func(error), relay *editorRelay, log *logSurface, source ...*Draft) (*nativeSurface, error) {
	s := newWindowSurface(home, onMessage, onFailure, relay, log, source...)
	go s.run()
	select {
	case err := <-s.ready:
		if err != nil {
			if closeErr := s.Close(); closeErr != nil {
				return s, i18n.Wrap("err.quickinput.init_close_unconfirmed", map[string]string{"err": err.Error(), "close_err": closeErr.Error()}, closeErr)
			}
			return nil, err
		}
		return s, err
	case <-time.After(15 * time.Second):
		if err := s.Close(); err != nil {
			return s, i18n.Wrap("err.quickinput.init_timeout_close", nil, err)
		}
		return nil, i18n.Err("err.quickinput.init_timeout")
	}
}

func (s *nativeSurface) run() {
	runtime.LockOSThread()
	// This goroutine owns a dedicated native UI apartment. Returning while
	// locked makes Go terminate the OS thread, releasing WebView2's native TLS
	// caches instead of returning a used COM/UI thread to the scheduler pool.
	defer close(s.done)
	// Production also sets PMv2 at process startup; set the dedicated UI thread
	// explicitly so embedded/test hosts use the same device-coordinate contract.
	uiDLL.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	hr, _, _ := oleDLL.NewProc("CoInitializeEx").Call(0, 2)
	if int32(hr) < 0 {
		s.ready <- i18n.Err("err.quickinput.sta_failed")
		return
	}
	defer oleDLL.NewProc("CoUninitialize").Call()
	if err := s.createWindow(); err != nil {
		s.ready <- err
		return
	}
	defer func() {
		s.dispose()
		s.cleanupLogProfile()
	}()
	if err := s.initializeWebView(); err != nil {
		s.ready <- err
		if s.log == nil {
			return
		}
		s.showLogFailure()
	}
	var msg nativeMessage
	for {
		result, _, _ := uiDLL.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) <= 0 {
			return
		}
		uiDLL.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
		uiDLL.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (s *nativeSurface) initializeWebView() error {
	available, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	minimum := packaging.Dependencies().WebView2.MinimumRuntimeVersion
	if err != nil || !runtimeVersionAtLeast(available, minimum) {
		args := map[string]string{"minimum": minimum, "available": strconv.Quote(available)}
		return &RegistrationError{
			Code:   "runtime_unavailable",
			Key:    "err.quickinput.webview2_version_need",
			Args:   args,
			Detail: i18n.T(i18n.Effective(), "err.quickinput.webview2_version_need", args),
		}
	}
	profile := filepath.Join(s.home, "quick-input-profile")
	if s.capture != nil {
		profile = filepath.Join(s.home, "capture-profile")
	} else if s.notification != nil || s.workerAction != nil {
		profile = filepath.Join(s.home, "notification-profile")
	}
	if s.log != nil {
		profile = s.logProfileDirectory()
	}
	if err := os.MkdirAll(profile, 0700); err != nil {
		return err
	}
	s.creationPending = true
	if err := webviewloader.CreateCoreWebView2EnvironmentWithOptions(s, webviewloader.WithUserDataFolder(profile)); err != nil {
		s.creationPending = false
		return err
	}
	return nil
}

func (s *nativeSurface) createWindow() error {
	instance, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	s.instance = instance
	s.class, _ = windows.UTF16PtrFromString(fmt.Sprintf("Asterhand.QuickInput.%d.%d", os.Getpid(), uiSequence.Add(1)))
	cls := nativeWindowClass{Procedure: uiWindowProc, Instance: instance, ClassName: s.class}
	cls.Size = uint32(unsafe.Sizeof(cls))
	if ok, _, err := uiDLL.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls))); ok == 0 {
		return err
	}
	title, _ := windows.UTF16PtrFromString(i18n.T(s.locale, s.titleKey()))
	windowStyle := uintptr(wsPopup | wsSysMenu | wsMinimizeBox | wsThickFrame)
	extendedStyle := uintptr(wsExAppWindow) // No owner or TOOLWINDOW suppression.
	if s.capture != nil {
		extendedStyle = wsExToolWindow | wsExTopmost
		windowStyle = wsPopup
	} else if s.notification != nil {
		extendedStyle = wsExNoActivate | wsExToolWindow | wsExLayered | wsExTopmost
		windowStyle = wsPopup
	} else if s.workerAction != nil {
		// Interactive popup: topmost & toolwindow & layered, without permanent
		// WS_EX_NOACTIVATE so clicking the text box allows keyboard/IME input.
		// Reveal still uses SWP_NOACTIVATE so appearing never steals focus.
		extendedStyle = wsExToolWindow | wsExLayered | wsExTopmost
		windowStyle = wsPopup
	}
	if s.log != nil {
		windowStyle = wsOverlappedWindow
	}
	hwnd, _, err := uiDLL.NewProc("CreateWindowExW").Call(extendedStyle, uintptr(unsafe.Pointer(s.class)), uintptr(unsafe.Pointer(title)), windowStyle, 0, 0, 680, initialSurfaceHeight, 0, 0, instance, 0)
	if hwnd == 0 {
		return err
	}
	s.hwnd.Store(hwnd)
	if s.capture == nil {
		s.applyWindowFrame()
	}
	if s.capture != nil {
		uiHosts.Store(hwnd, s)
		s.capture.place(s)
	} else if s.notification != nil || s.workerAction != nil {
		uiDLL.NewProc("SetLayeredWindowAttributes").Call(hwnd, 0, 0, lwaAlpha)
	} else if s.log == nil {
		s.geometry.prefs = loadLayout(s.home)
		s.updateLayoutMenu()
		uiHosts.Store(hwnd, s)
		s.positionForShow()
	} else {
		s.positionLogWindow(s.log.anchor)
	}
	uiHosts.Store(hwnd, s)
	// dispatch can accept work before CreateWindow publishes its HWND. Those
	// calls could not post a window message; replay one wakeup per queued item.
	for range len(s.commands) {
		uiDLL.NewProc("PostMessageW").Call(hwnd, wmSurfaceCommand, 0, 0)
	}
	s.setWindowIcons()
	windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSRegisterSessionNotification").Call(hwnd, 0)
	if s.log != nil {
		err := s.showLogWindow(s.log.anchor)
		uiDLL.NewProc("UpdateWindow").Call(hwnd)
		if s.log.shown != nil {
			s.log.shown <- err
		}
	}
	return nil
}

func (s *nativeSurface) EnvironmentCompleted(code webviewloader.HRESULT, environment *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	s.creationPending = false
	if s.closing || s.log != nil && s.log.failed.Load() {
		return 0
	}
	if code < 0 || environment == nil {
		s.ready <- i18n.ErrArgs("err.quickinput.env_create_failed", map[string]string{"code": fmt.Sprintf("%x", uint32(code))})
		return 0
	}
	s.environment = (*comRef)(unsafe.Pointer(environment)).retain()
	s.logProgress("environment_ready", "")
	s.version, _ = s.environment.text(wv2EnvGetBrowserVersionString)
	minimum := packaging.Dependencies().WebView2.MinimumRuntimeVersion
	if !runtimeVersionAtLeast(s.version, minimum) {
		s.ready <- i18n.ErrArgs("err.quickinput.webview2_too_old", map[string]string{"version": s.version, "minimum": minimum})
		return 0
	}
	extension, err := s.environment.query("{ee0eb9df-6f12-46ce-b53f-3f47b9c928e0}")
	if err != nil {
		s.ready <- i18n.Wrap("err.quickinput.profile_unsupported", nil, err)
		return 0
	}
	defer extension.release()
	exitEvent, err := subscribe[browserExitCallback](extension, wv2EnvAddBrowserProcessExited, func(_ uintptr, _ *comRef) uintptr { s.browserExited = true; return 0 })
	if err != nil {
		s.ready <- err
		return 0
	}
	extension.retain()
	closeExitHandler := exitEvent.close
	exitEvent.close = func() error { defer extension.release(); return closeExitHandler() }
	s.exitSubscription = &exitEvent
	options, err := extension.object(wv2EnvCreateControllerOptions)
	if err != nil {
		s.ready <- err
		return 0
	}
	defer options.release()
	if err = options.call(wv2ControllerOptsPutIsInPrivateModeEnabled, 1); err != nil {
		s.ready <- err
		return 0
	}
	if err = options.putText(wv2ControllerOptsPutProfileName, "AsterhandQuickInput"); err != nil {
		s.ready <- err
		return 0
	}
	handler := newCallback[controllerCallback](s.controllerCompleted)
	defer handler.Close()
	s.creationPending = true
	if err = extension.call(wv2EnvCreateControllerWithOptions, s.hwnd.Load(), uintptr(unsafe.Pointer(options)), handler.Ref()); err != nil {
		s.creationPending = false
		s.ready <- err
	}
	return 0
}

func runtimeVersionAtLeast(actual, minimum string) bool {
	a, b := strings.Split(actual, "."), strings.Split(minimum, ".")
	if len(a) != 4 || len(b) != 4 {
		return false
	}
	for i := range a {
		av, ae := strconv.Atoi(a[i])
		bv, be := strconv.Atoi(b[i])
		if ae != nil || be != nil || av < 0 || bv < 0 {
			return false
		}
		if av != bv {
			return av > bv
		}
	}
	return true
}

func (s *nativeSurface) controllerCompleted(code uintptr, value *comRef) uintptr {
	s.creationPending = false
	if s.closing || s.log != nil && s.log.failed.Load() {
		if value != nil {
			_ = value.call(wv2ControllerClose)
		}
		return 0
	}
	if int32(code) < 0 || value == nil {
		s.ready <- i18n.ErrArgs("err.quickinput.controller_create_failed", map[string]string{"code": fmt.Sprintf("%x", uint32(code))})
		return 0
	}
	s.logProgress("controller_ready", "")
	s.controller = value.retain()
	core, err := s.controller.object(wv2ControllerGetCoreWebView2)
	if err == nil {
		s.core = core
		err = s.configureContent()
	}
	if err != nil {
		s.ready <- err
		return 0
	}
	if s.log == nil {
		_ = s.controller.call(wv2ControllerPutIsVisible, 0)
	}
	var rect nativeRect
	uiDLL.NewProc("GetClientRect").Call(s.hwnd.Load(), uintptr(unsafe.Pointer(&rect)))
	_ = s.controller.call(wv2ControllerPutBounds, uintptr(unsafe.Pointer(&rect)))
	s.initialized = true
	return 0
}

func (s *nativeSurface) dispatch(ctx context.Context, fn func()) error {
	select {
	case s.commands <- fn:
		uiDLL.NewProc("PostMessageW").Call(s.hwnd.Load(), wmSurfaceCommand, 0, 0)
		return nil
	case <-s.done:
		return i18n.Err("err.quickinput.window_closed")
	case <-ctx.Done():
		return ctx.Err()
	default:
		return i18n.Err("err.quickinput.surface_busy_retry")
	}
}

func (s *nativeSurface) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	select {
	case <-s.done:
		return s.closeError
	default:
	}
	_ = s.dispatch(ctx, s.beginClose)
	select {
	case <-s.done:
		return s.closeError
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *nativeSurface) beginClose() {
	if s.closing {
		return
	}
	s.closing = true
	s.finishActivationTrace(hostipc.ActivationInterrupted)
	s.hide(true)
	s.closeStarted = time.Now()
	for i := len(s.subscriptions) - 1; i >= 0; i-- {
		s.subscriptions[i].unsubscribe()
	}
	s.subscriptions = nil
	if s.controller != nil {
		s.closeError = s.controller.call(wv2ControllerClose)
	}
	s.core.release()
	s.controller.release()
	s.core, s.controller = nil, nil
	// Keep pumping STA messages until WebView2 reports that its browser released UDF.
	uiDLL.NewProc("SetTimer").Call(s.hwnd.Load(), timerSurfaceClose, 25, 0)
}

func (s *nativeSurface) finishClose() {
	if s.creationPending && time.Since(s.closeStarted) < 10*time.Second {
		return
	}
	if s.creationPending {
		s.closeError = i18n.Err("err.quickinput.create_unfinished")
	}
	if s.exitSubscription != nil && !s.browserExited && time.Since(s.closeStarted) < 10*time.Second {
		return
	}
	if s.exitSubscription != nil && !s.browserExited {
		s.closeError = i18n.Err("err.quickinput.browser_cleaning")
	}
	uiDLL.NewProc("KillTimer").Call(s.hwnd.Load(), timerSurfaceClose)
	uiDLL.NewProc("DestroyWindow").Call(s.hwnd.Load())
}

func (s *nativeSurface) dispose() {
	s.closing = true
	s.stopAttention()
	for i := len(s.subscriptions) - 1; i >= 0; i-- {
		s.subscriptions[i].unsubscribe()
	}
	if s.controller != nil {
		_ = s.controller.call(wv2ControllerClose)
	}
	s.core.release()
	s.controller.release()
	if s.exitSubscription != nil {
		s.exitSubscription.unsubscribe()
	}
	s.environment.release()
	windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSUnRegisterSessionNotification").Call(s.hwnd.Load())
	if hwnd := s.hwnd.Swap(0); hwnd != 0 {
		uiHosts.Delete(hwnd)
		uiDLL.NewProc("DestroyWindow").Call(hwnd)
	}
	uiDLL.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(s.class)), s.instance)
	s.releaseWindowIcons()
}

func surfaceWindowProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	entry, ok := uiHosts.Load(hwnd)
	if !ok {
		r, _, _ := uiDLL.NewProc("DefWindowProcW").Call(hwnd, uintptr(message), wParam, lParam)
		return r
	}
	s := entry.(*nativeSurface)
	switch message {
	case wmSurfaceCommand:
		select {
		case fn := <-s.commands:
			fn()
		default:
		}
	case wmClose:
		if s.capture != nil {
			if s.capture.record != nil {
				s.capture.recordReply(s, "closeRequested", "")
			} else {
				s.capture.cancel()
			}
		} else if s.notification != nil {
			s.notification.emit("dismiss")
		} else if s.log != nil {
			s.hide(false)
			s.log.visible.Store(false)
			if s.log.hidden != nil {
				s.log.hidden()
			}
		} else {
			s.hide(true)
		}
	case wmDestroy:
		uiDLL.NewProc("PostQuitMessage").Call(0)
	case wmTimer:
		if wParam == timerSurfaceClose {
			s.finishClose()
		} else if s.capture != nil {
			s.capture.checkFocusTimer(s, wParam)
		} else if s.notification != nil && wParam == timerNotificationAnimate {
			s.animateNotification()
		} else if s.notification != nil && wParam == timerNotificationReveal {
			s.revealNotification()
		}
	default:
		return s.windowEvent(hwnd, message, wParam, lParam)
	}
	return 0
}
