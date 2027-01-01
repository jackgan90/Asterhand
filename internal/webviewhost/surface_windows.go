//go:build windows

package webviewhost

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/packaging"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

var uiHosts sync.Map
var uiSequence atomic.Uint32
var uiWindowProc = windows.NewCallback(surfaceWindowProc)

// NextWindowSequence returns a process-unique window sequence number for
// auxiliary native window classes such as pins.
func NextWindowSequence() uint32 { return uiSequence.Add(1) }

// Options configures a Surface created with NewSurface or StartSurface.
type Options struct {
	Home      string
	Theme     string
	Locale    string
	Epoch     string
	Role      SurfaceRole
	OnMessage func(string)
	OnFailure func(error)
}

// Surface owns a dedicated Win32 STA thread, HWND, and WebView2 controller
// while delegating role-specific behavior through SurfaceRole interfaces.
type Surface struct {
	role                          SurfaceRole
	hwnd                          atomic.Uintptr
	ready                         chan error
	done                          chan struct{}
	commands                      chan func()
	initialized                   bool
	closing                       bool
	attention                     bool
	nativeCorners                 bool
	nativeBorder                  *uint32
	maxButtonPressed              bool
	hitWindow                     uintptr
	hasAppID                      bool
	environment, controller, core *ComRef
	subscriptions                 []EventSubscription
	class                         *uint16
	instance                      uintptr
	home                          string
	version                       string
	browserExited                 bool
	exitSubscription              *EventSubscription
	closeStarted                  time.Time
	closeError                    error
	theme                         string
	locale                        string
	epoch                         string
	documentReady                 bool
	pageInitialized               bool
	creationPending               bool
	powerGeneration               uint64
	wantsSuspended                bool
	previous                      uintptr
	placing                       bool
	contentVisible                bool
	icons                         [2]uintptr
	onMessage                     func(string)
	onFailure                     func(error)
}

// NewSurface allocates an unstarted Surface. Call Run on a dedicated goroutine
// or use StartSurface to wait for initialization.
func NewSurface(opts Options) *Surface {
	theme := opts.Theme
	if theme == "" {
		theme = "star"
	}
	locale := opts.Locale
	if locale == "" {
		locale = i18n.Effective()
	}
	epoch := opts.Epoch
	if epoch == "" {
		epoch = model.ID()
	}
	return &Surface{
		role:      opts.Role,
		home:      opts.Home,
		theme:     theme,
		locale:    locale,
		epoch:     epoch,
		ready:     make(chan error, 1),
		done:      make(chan struct{}),
		commands:  make(chan func(), 32),
		onMessage: opts.OnMessage,
		onFailure: opts.OnFailure,
	}
}

// StartSurface launches the Surface STA goroutine and waits up to 15 seconds
// for the role to report readiness.
func StartSurface(opts Options) (*Surface, error) {
	s := NewSurface(opts)
	go s.Run()
	select {
	case err := <-s.ready:
		if err != nil {
			if closeErr := s.Close(); closeErr != nil {
				return s, i18n.Wrap("err.quickinput.init_close_unconfirmed", map[string]string{"err": err.Error(), "close_err": closeErr.Error()}, closeErr)
			}
			return nil, err
		}
		return s, nil
	case <-time.After(15 * time.Second):
		if err := s.Close(); err != nil {
			return s, i18n.Wrap("err.quickinput.init_timeout_close", nil, err)
		}
		return nil, i18n.Err("err.quickinput.init_timeout")
	}
}

// Run binds this goroutine permanently to a dedicated Win32 STA UI thread,
// creates the native HWND and WebView2 controller, and pumps Win32 messages.
func (s *Surface) Run() {
	runtime.LockOSThread()
	// This goroutine owns a dedicated native UI apartment. Returning while
	// locked makes Go terminate the OS thread, releasing WebView2's native TLS
	// caches instead of returning a used COM/UI thread to the scheduler pool.
	defer close(s.done)
	// Production also sets PMv2 at process startup; set the dedicated UI thread
	// explicitly so embedded/test hosts use the same device-coordinate contract.
	User32DLL.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	hr, _, _ := Ole32DLL.NewProc("CoInitializeEx").Call(0, 2)
	if int32(hr) < 0 {
		s.ready <- i18n.Err("err.quickinput.sta_failed")
		return
	}
	defer Ole32DLL.NewProc("CoUninitialize").Call()
	if err := s.createWindow(); err != nil {
		s.ready <- err
		return
	}
	defer func() {
		s.dispose()
		if cleaner, ok := s.role.(ProfileCleaner); ok {
			cleaner.CleanupProfile(s)
		}
	}()
	if err := s.initializeWebView(); err != nil {
		s.ready <- err
		if handler, ok := s.role.(InitFailureHandler); !ok || !handler.OnInitFailure(s, err) {
			return
		}
	}
	var msg NativeMessage
	for {
		result, _, _ := User32DLL.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) <= 0 {
			return
		}
		User32DLL.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
		User32DLL.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (s *Surface) initializeWebView() error {
	available, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	minimum := packaging.Dependencies().WebView2.MinimumRuntimeVersion
	if err != nil || !runtimeVersionAtLeast(available, minimum) {
		args := map[string]string{"minimum": minimum, "available": strconv.Quote(available)}
		return &Error{
			Code:   "runtime_unavailable",
			Key:    "err.quickinput.webview2_version_need",
			Args:   args,
			Detail: i18n.T(i18n.Effective(), "err.quickinput.webview2_version_need", args),
		}
	}
	profile := s.role.ProfileDir(s)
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

func (s *Surface) createWindow() error {
	instance, _, _ := Kernel32DLL.NewProc("GetModuleHandleW").Call(0)
	s.instance = instance
	className, err := windows.UTF16PtrFromString(s.windowClass())
	if err != nil {
		return i18n.Err("err.desktop.window_identity")
	}
	s.class = className
	cls := NativeWindowClass{Procedure: uiWindowProc, Instance: instance, ClassName: s.class}
	cls.Size = uint32(unsafe.Sizeof(cls))
	if ok, _, err := User32DLL.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls))); ok == 0 {
		return err
	}
	title, _ := windows.UTF16PtrFromString(i18n.T(s.locale, s.role.TitleKey()))
	windowStyle, extendedStyle := s.role.WindowStyles()
	bounds := s.initialBounds()
	hwnd, _, err := User32DLL.NewProc("CreateWindowExW").Call(
		extendedStyle, uintptr(unsafe.Pointer(s.class)), uintptr(unsafe.Pointer(title)),
		windowStyle, uintptr(bounds.Left), uintptr(bounds.Top),
		uintptr(bounds.Right-bounds.Left), uintptr(bounds.Bottom-bounds.Top), 0, 0, instance, 0,
	)
	if hwnd == 0 {
		User32DLL.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(s.class)), instance)
		return err
	}
	if provider, ok := s.role.(AppUserModelIDProvider); ok {
		if err := setAppUserModelID(hwnd, provider.AppUserModelID()); err != nil {
			User32DLL.NewProc("DestroyWindow").Call(hwnd)
			User32DLL.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(s.class)), instance)
			return err
		}
		s.hasAppID = true
	}
	s.hwnd.Store(hwnd)
	uiHosts.Store(hwnd, s)
	if _, ok := s.role.(FramelessWindowConfigurator); ok {
		// CreateWindow already calculated the standard frame before the HWND
		// was registered. Recalculate the custom client area before first show.
		User32DLL.NewProc("SetWindowPos").Call(hwnd, 0, 0, 0, 0, 0,
			SwpNoSize|SwpNoMove|SwpNoZOrder|SwpNoActivate|SwpFrameChanged)
	}
	if s.usesNativeFrame() {
		s.ApplyWindowFrame()
	}
	if lifecycle, ok := s.role.(WindowLifecycle); ok {
		lifecycle.OnWindowCreated(s)
	}
	// Dispatch can accept work before CreateWindow publishes its HWND. Those
	// calls could not post a window message; replay one wakeup per queued item.
	for range len(s.commands) {
		User32DLL.NewProc("PostMessageW").Call(hwnd, WmSurfaceCommand, 0, 0)
	}
	s.SetWindowIcons()
	WtsDLL.NewProc("WTSRegisterSessionNotification").Call(hwnd, 0)
	if lifecycle, ok := s.role.(WindowLifecycle); ok {
		lifecycle.OnWindowReady(s)
	}
	return nil
}

func (s *Surface) EnvironmentCompleted(code webviewloader.HRESULT, environment *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	s.creationPending = false
	if s.closing || s.roleAborted() {
		return 0
	}
	if code < 0 || environment == nil {
		s.ready <- i18n.ErrArgs("err.quickinput.env_create_failed", map[string]string{"code": fmt.Sprintf("%x", uint32(code))})
		return 0
	}
	s.environment = (*ComRef)(unsafe.Pointer(environment)).Retain()
	s.notifyInitStage("environment_ready")
	s.version, _ = s.environment.Text(Wv2EnvGetBrowserVersionString)
	minimum := packaging.Dependencies().WebView2.MinimumRuntimeVersion
	if !runtimeVersionAtLeast(s.version, minimum) {
		s.ready <- i18n.ErrArgs("err.quickinput.webview2_too_old", map[string]string{"version": s.version, "minimum": minimum})
		return 0
	}
	extension, err := s.environment.Query("{ee0eb9df-6f12-46ce-b53f-3f47b9c928e0}")
	if err != nil {
		s.ready <- i18n.Wrap("err.quickinput.profile_unsupported", nil, err)
		return 0
	}
	defer extension.Release()
	exitEvent, err := Subscribe[browserExitCallback](extension, Wv2EnvAddBrowserProcessExited, func(_ uintptr, _ *ComRef) uintptr { s.browserExited = true; return 0 })
	if err != nil {
		s.ready <- err
		return 0
	}
	extension.Retain()
	closeExitHandler := exitEvent.close
	exitEvent.close = func() error { defer extension.Release(); return closeExitHandler() }
	s.exitSubscription = &exitEvent
	options, err := extension.Object(Wv2EnvCreateControllerOptions)
	if err != nil {
		s.ready <- err
		return 0
	}
	defer options.Release()
	if err = s.configureProfile(options); err != nil {
		s.ready <- err
		return 0
	}
	handler := NewCallback[controllerCallback](s.controllerCompleted)
	defer handler.Close()
	s.creationPending = true
	if err = extension.Call(Wv2EnvCreateControllerWithOptions, s.hwnd.Load(), uintptr(unsafe.Pointer(options)), handler.Ref()); err != nil {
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

func (s *Surface) controllerCompleted(code uintptr, value *ComRef) uintptr {
	s.creationPending = false
	if s.closing || s.roleAborted() {
		if value != nil {
			_ = value.Call(Wv2ControllerClose)
		}
		return 0
	}
	if int32(code) < 0 || value == nil {
		s.ready <- i18n.ErrArgs("err.quickinput.controller_create_failed", map[string]string{"code": fmt.Sprintf("%x", uint32(code))})
		return 0
	}
	s.notifyInitStage("controller_ready")
	s.controller = value.Retain()
	core, err := s.controller.Object(Wv2ControllerGetCoreWebView2)
	if err == nil {
		s.core = core
		err = s.configureContent()
	}
	if err != nil {
		s.ready <- err
		return 0
	}
	if vis, ok := s.role.(ControllerVisibilityPolicy); !ok || !vis.KeepControllerVisibleOnInit() {
		_ = s.controller.Call(Wv2ControllerPutIsVisible, 0)
	}
	var rect NativeRect
	User32DLL.NewProc("GetClientRect").Call(s.hwnd.Load(), uintptr(unsafe.Pointer(&rect)))
	_ = s.controller.Call(Wv2ControllerPutBounds, uintptr(unsafe.Pointer(&rect)))
	if err := s.createHitWindow(); err != nil {
		s.ready <- err
		return 0
	}
	s.initialized = true
	return 0
}

// Dispatch posts fn onto the Surface's Win32 STA thread.
func (s *Surface) Dispatch(ctx context.Context, fn func()) error {
	select {
	case s.commands <- fn:
		User32DLL.NewProc("PostMessageW").Call(s.hwnd.Load(), WmSurfaceCommand, 0, 0)
		return nil
	case <-s.done:
		return i18n.Err("err.quickinput.window_closed")
	case <-ctx.Done():
		return ctx.Err()
	default:
		return i18n.Err("err.quickinput.surface_busy_retry")
	}
}

// Close requests graceful STA shutdown and waits for WebView2 browser exit.
func (s *Surface) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	select {
	case <-s.done:
		return s.closeError
	default:
	}
	_ = s.Dispatch(ctx, s.BeginClose)
	select {
	case <-s.done:
		return s.closeError
	case <-ctx.Done():
		return ctx.Err()
	}
}

// BeginClose starts closing the WebView2 controller on the STA thread without
// waiting synchronously for browser exit.
func (s *Surface) BeginClose() {
	if s.closing {
		return
	}
	s.closing = true
	if hook, ok := s.role.(BeforeCloseHandler); ok {
		hook.OnBeforeClose(s)
	}
	s.Hide(true)
	s.closeStarted = time.Now()
	for i := len(s.subscriptions) - 1; i >= 0; i-- {
		s.subscriptions[i].Unsubscribe()
	}
	s.subscriptions = nil
	if s.controller != nil {
		s.closeError = s.controller.Call(Wv2ControllerClose)
	}
	s.core.Release()
	s.controller.Release()
	s.core, s.controller = nil, nil
	// Keep pumping STA messages until WebView2 reports that its browser released UDF.
	User32DLL.NewProc("SetTimer").Call(s.hwnd.Load(), TimerSurfaceClose, 25, 0)
}

func (s *Surface) finishClose() {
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
	User32DLL.NewProc("KillTimer").Call(s.hwnd.Load(), TimerSurfaceClose)
	s.destroyWindow(s.hwnd.Load())
}

func (s *Surface) dispose() {
	s.closing = true
	s.StopAttention()
	for i := len(s.subscriptions) - 1; i >= 0; i-- {
		s.subscriptions[i].Unsubscribe()
	}
	if s.controller != nil {
		_ = s.controller.Call(Wv2ControllerClose)
	}
	s.core.Release()
	s.controller.Release()
	if s.exitSubscription != nil {
		s.exitSubscription.Unsubscribe()
	}
	s.environment.Release()
	WtsDLL.NewProc("WTSUnRegisterSessionNotification").Call(s.hwnd.Load())
	if hwnd := s.hwnd.Swap(0); hwnd != 0 {
		uiHosts.Delete(hwnd)
		s.destroyWindow(hwnd)
	}
	User32DLL.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(s.class)), s.instance)
	s.ReleaseWindowIcons()
}

func (s *Surface) destroyWindow(hwnd uintptr) {
	if s.hasAppID {
		_ = setAppUserModelID(hwnd, "")
		s.hasAppID = false
	}
	User32DLL.NewProc("DestroyWindow").Call(hwnd)
}

func surfaceWindowProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	entry, ok := uiHosts.Load(hwnd)
	if !ok {
		return DefaultWindowEvent(hwnd, message, wParam, lParam)
	}
	s := entry.(*Surface)
	switch message {
	case WmSurfaceCommand:
		select {
		case fn := <-s.commands:
			fn()
		default:
		}
	case WmClose:
		if handler, ok := s.role.(CloseHandler); ok {
			handler.OnClose(s)
		} else {
			s.Hide(true)
		}
	case WmDestroy:
		User32DLL.NewProc("PostQuitMessage").Call(0)
	case WmTimer:
		if wParam == TimerSurfaceClose {
			s.finishClose()
		} else if handler, ok := s.role.(TimerHandler); ok {
			handler.OnTimer(s, wParam)
		}
	default:
		return s.ExecuteWindowEvent(hwnd, message, wParam, lParam)
	}
	return 0
}

// ExecuteWindowEvent dispatches a Win32 message through the current role's
// WindowEventHandler (or DefWindowProcW when none is implemented).
func (s *Surface) ExecuteWindowEvent(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	if cfg, ok := s.role.(FramelessWindowConfigurator); ok {
		if result, handled := s.framelessEvent(cfg.FramelessWindow(), hwnd, message, wParam, lParam); handled {
			return result
		}
	}
	if handler, ok := s.role.(WindowEventHandler); ok {
		return handler.HandleWindowEvent(s, hwnd, message, wParam, lParam)
	}
	return DefaultWindowEvent(hwnd, message, wParam, lParam)
}

// Update validates and applies a built-in theme on the STA thread.
func (s *Surface) Update(theme string) error {
	if theme != "star" && theme != "frost" {
		return i18n.Err("err.quickinput.invalid_theme")
	}
	return s.Dispatch(context.Background(), func() {
		s.theme = theme
		s.ApplyFrameColor()
		if handler, ok := s.role.(AppearanceHandler); ok {
			handler.OnThemeUpdated(s, theme)
		}
		if !s.wantsSuspended && s.documentReady && s.core != nil {
			_ = s.PostJSON(map[string]string{"kind": "theme", "theme": theme})
		}
	})
}

// UpdateLocale validates and applies a locale on the STA thread.
func (s *Surface) UpdateLocale(locale string) error {
	if !i18n.ValidLocale(locale) {
		return i18n.Err("err.quickinput.prefs_invalid_locale")
	}
	return s.Dispatch(context.Background(), func() {
		s.locale = locale
		if handler, ok := s.role.(AppearanceHandler); ok {
			handler.OnLocaleUpdated(s, locale)
		}
		if hwnd := s.hwnd.Load(); hwnd != 0 && s.role != nil {
			if title, err := windows.UTF16PtrFromString(i18n.T(locale, s.role.TitleKey())); err == nil {
				User32DLL.NewProc("SetWindowTextW").Call(hwnd, uintptr(unsafe.Pointer(title)))
			}
		}
		if !s.wantsSuspended && s.documentReady && s.core != nil {
			_ = s.PostJSON(map[string]string{"kind": "locale", "locale": locale})
		}
	})
}

func (s *Surface) usesNativeFrame() bool {
	if cfg, ok := s.role.(FrameConfigurator); ok {
		return cfg.UseNativeFrame()
	}
	return false
}

func (s *Surface) usesTransparentBackground() bool {
	if cfg, ok := s.role.(FrameConfigurator); ok {
		return cfg.TransparentBackground()
	}
	return false
}

func (s *Surface) roleAborted() bool {
	if checker, ok := s.role.(AbortChecker); ok {
		return checker.Aborted()
	}
	return false
}

func (s *Surface) notifyInitStage(stage string) {
	if obs, ok := s.role.(InitStageObserver); ok {
		obs.OnInitStage(s, stage)
	}
}

// State accessors for STA-thread roles and host supervisors.
func (s *Surface) Role() SurfaceRole            { return s.role }
func (s *Surface) SetRole(role SurfaceRole)     { s.role = role }
func (s *Surface) HWND() uintptr                { return s.hwnd.Load() }
func (s *Surface) SetHWND(hwnd uintptr)         { s.hwnd.Store(hwnd) }
func (s *Surface) Class() *uint16               { return s.class }
func (s *Surface) Instance() uintptr            { return s.instance }
func (s *Surface) Attention() bool              { return s.attention }
func (s *Surface) Icons() [2]uintptr            { return s.icons }
func (s *Surface) Home() string                 { return s.home }
func (s *Surface) Version() string              { return s.version }
func (s *Surface) Epoch() string                { return s.epoch }
func (s *Surface) Theme() string                { return s.theme }
func (s *Surface) Locale() string               { return s.locale }
func (s *Surface) SetThemeLocale(th, lo string) { s.theme, s.locale = th, lo }
func (s *Surface) NativeCorners() bool          { return s.nativeCorners }
func (s *Surface) Core() *ComRef                { return s.core }
func (s *Surface) Controller() *ComRef          { return s.controller }
func (s *Surface) Environment() *ComRef         { return s.environment }
func (s *Surface) Ready() <-chan error          { return s.ready }
func (s *Surface) Done() <-chan struct{}        { return s.done }
func (s *Surface) CloseError() error            { return s.closeError }
func (s *Surface) SetCloseError(err error)      { s.closeError = err }
func (s *Surface) Initialized() bool            { return s.initialized }
func (s *Surface) DocumentReady() bool          { return s.documentReady }
func (s *Surface) SetDocumentReady(v bool)      { s.documentReady = v }
func (s *Surface) PageInitialized() bool        { return s.pageInitialized }
func (s *Surface) SetPageInitialized(v bool)    { s.pageInitialized = v }
func (s *Surface) Closing() bool                { return s.closing }
func (s *Surface) CreationPending() bool        { return s.creationPending }
func (s *Surface) BrowserExited() bool          { return s.browserExited }
func (s *Surface) ContentVisible() bool         { return s.contentVisible }
func (s *Surface) SetContentVisible(v bool)     { s.contentVisible = v }
func (s *Surface) Placing() bool                { return s.placing }
func (s *Surface) SetPlacing(v bool)            { s.placing = v }
func (s *Surface) PreviousForeground() uintptr  { return s.previous }
func (s *Surface) SetPreviousForeground(h uintptr) {
	s.previous = h
}
func (s *Surface) SetOnFailure(fn func(error)) { s.onFailure = fn }
func (s *Surface) NotifyFailure(err error) {
	if s.onFailure != nil {
		s.onFailure(err)
	}
}
func (s *Surface) SignalReady(err error) { s.ready <- err }
func (s *Surface) ResetDocument(newEpoch string) {
	s.epoch = newEpoch
	s.documentReady = false
	s.pageInitialized = false
}
func (s *Surface) PendingCommands() int { return len(s.commands) }
func (s *Surface) CommandCapacity() int { return cap(s.commands) }
func (s *Surface) TryDequeueCommand() (func(), bool) {
	select {
	case fn := <-s.commands:
		return fn, true
	default:
		return nil, false
	}
}
func (s *Surface) CloseDone() { close(s.done) }

// ForEachSurface iterates over currently registered live native surfaces.
func ForEachSurface(fn func(*Surface) bool) {
	uiHosts.Range(func(_, value any) bool {
		return fn(value.(*Surface))
	})
}

// SetLifecycleState updates internal creation/exit flags for white-box cleanup tests.
func (s *Surface) SetLifecycleState(creationPending bool, env *ComRef, browserExited bool) {
	s.creationPending = creationPending
	s.environment = env
	s.browserExited = browserExited
}
