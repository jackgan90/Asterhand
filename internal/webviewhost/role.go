package webviewhost

// SurfaceRole defines the minimum contract a desktop WebView2 window role must
// provide to the STA surface host.
type SurfaceRole interface {
	TitleKey() string
	PageURL(s *Surface) string
	ProfileDir(s *Surface) string
	WindowStyles() (style, exStyle uintptr)
	HandleMessage(s *Surface, raw string)
}

// ProfileConfigurator overrides the default private, per-input-host profile.
type ProfileConfigurator interface {
	ProfileName() string
	InPrivate() bool
}

// WindowClassConfigurator supplies the complete registered Win32 class name.
type WindowClassConfigurator interface {
	WindowClass() string
}

// InitialBoundsConfigurator supplies the initial outer bounds in screen pixels.
type InitialBoundsConfigurator interface {
	InitialBounds() WindowBounds
}

// AppUserModelIDProvider requests an explicit per-window taskbar group.
type AppUserModelIDProvider interface {
	AppUserModelID() string
}

// AdditionalObjectsHandler opts into external drops. Only native File objects
// are resolved. The role must still validate the message and vet every path.
type AdditionalObjectsHandler interface {
	HandleAdditionalObjects(s *Surface, raw string, paths []string, err error)
}

// MessageLimitConfigurator sets the incoming WebMessage JSON limit in UTF-8 bytes.
type MessageLimitConfigurator interface {
	MessageLimit() int
}

// FramelessConfig describes a maximizable custom title bar in DIPs.
type FramelessConfig struct {
	TitlebarHeight, MinWidth, MinHeight int32
}

type FramelessWindowConfigurator interface {
	FramelessWindow() FramelessConfig
}

// FrameConfigurator opts a role into DWM rounded corners/themed border color
// or a transparent WebView2 default background before initial navigation.
type FrameConfigurator interface {
	UseNativeFrame() bool
	TransparentBackground() bool
}

// WindowLifecycle receives native HWND creation hooks on the STA thread.
type WindowLifecycle interface {
	OnWindowCreated(s *Surface)
	OnWindowReady(s *Surface)
}

// InitFailureHandler runs when WebView2 environment creation fails. Returning
// true keeps the Win32 message loop alive (used by the log window failure shell).
type InitFailureHandler interface {
	OnInitFailure(s *Surface, err error) bool
}

// AbortChecker tells async WebView2 creation callbacks to bail out early.
type AbortChecker interface {
	Aborted() bool
}

// InitStageObserver records WebView2 initialization milestones.
type InitStageObserver interface {
	OnInitStage(s *Surface, stage string)
}

// ControllerVisibilityPolicy prevents the host from hiding the WebView2
// controller immediately after creation when the native shell is already visible.
type ControllerVisibilityPolicy interface {
	KeepControllerVisibleOnInit() bool
}

// ProfileCleaner cleans up temporary per-window profiles after STA disposal.
type ProfileCleaner interface {
	CleanupProfile(s *Surface)
}

// ResourceInterceptor handles dynamic native resource requests (such as
// seekable recording preview streams) before static asset serving runs.
type ResourceInterceptor interface {
	InterceptResource(s *Surface, req, args *ComRef, method, uri string) bool
}

// ResourceServer serves only the role's allowlisted origin and resources.
type ResourceServer interface {
	ServeResource(s *Surface, method, uri string) (body []byte, mime string, status int)
}

// CSPOverrider customizes the Content-Security-Policy response header.
type CSPOverrider interface {
	ContentSecurityPolicy() string
}

// CloseHandler handles WM_CLOSE on the STA thread.
type CloseHandler interface {
	OnClose(s *Surface)
}

// BeforeCloseHandler runs at the start of BeginClose before hiding the window.
type BeforeCloseHandler interface {
	OnBeforeClose(s *Surface)
}

// HideHandler runs at the start of Hide before stopping attention and hiding.
type HideHandler interface {
	OnBeforeHide(s *Surface)
}

// SuspendPolicy controls whether the surface may enter WebView2 TrySuspend.
type SuspendPolicy interface {
	CanSuspend(s *Surface) bool
	SkipSuspendOnHide(s *Surface) bool
}

// TimerHandler handles role-owned WM_TIMER IDs (surface close uses TimerSurfaceClose).
type TimerHandler interface {
	OnTimer(s *Surface, id uintptr)
}

// WindowEventHandler processes non-core Win32 window messages on the STA thread.
type WindowEventHandler interface {
	HandleWindowEvent(s *Surface, hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr
}

// AppearanceHandler reacts to theme and locale updates on the STA thread.
type AppearanceHandler interface {
	OnThemeUpdated(s *Surface, theme string)
	OnLocaleUpdated(s *Surface, locale string)
}
