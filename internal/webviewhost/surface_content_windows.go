//go:build windows

package webviewhost

import (
	"encoding/json"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
)

func (s *Surface) PageURL() string {
	if s.role == nil {
		return ""
	}
	return s.role.PageURL(s)
}

func (s *Surface) configureContent() error {
	if s.usesTransparentBackground() {
		// Match the page's transparent corners before navigation. Controller2
		// inherits slots 0-25; slot 27 takes COREWEBVIEW2_COLOR by value (all zero
		// means fully transparent), as declared by SDK 1.0.2792.45.
		controller, err := s.controller.Query("{c979903e-d4ca-4228-92eb-47ee3fa96eab}")
		if err != nil {
			return err
		}
		err = controller.Call(Wv2Controller2PutDefaultBackgroundColor, 0)
		controller.Release()
		if err != nil {
			return err
		}
	}
	if _, ok := s.role.(AdditionalObjectsHandler); ok {
		if err := allowExternalDrop(s.controller); err != nil {
			return i18n.Wrap("err.desktop.drop_invalid", nil, err)
		}
	}
	settings, err := s.core.Object(Wv2CoreGetSettings)
	if err != nil {
		return err
	}
	defer settings.Release()
	for _, slot := range []int{
		Wv2SettingsPutAreDefaultScriptDialogsEnabled,
		Wv2SettingsPutIsStatusBarEnabled,
		Wv2SettingsPutAreDevToolsEnabled,
		Wv2SettingsPutAreDefaultContextMenusEnabled,
		Wv2SettingsPutAreHostObjectsAllowed,
		Wv2SettingsPutIsZoomControlEnabled,
		Wv2SettingsPutIsBuiltInErrorPageEnabled,
	} {
		if err = settings.Call(slot, 0); err != nil {
			return err
		}
	}
	s4, err := settings.Query("{cb56846c-4168-4d53-b04f-03b6d6796ff2}")
	if err != nil {
		return err
	}
	defer s4.Release()
	for _, slot := range []int{
		Wv2Settings3PutAreBrowserAcceleratorKeysEnabled,
		Wv2Settings4PutIsPasswordAutosaveEnabled,
		Wv2Settings4PutIsGeneralAutofillEnabled,
	} {
		if err = s4.Call(slot, 0); err != nil {
			return err
		}
	}
	// ICoreWebView2Settings9 inherits Settings1—8. The SDK 1.0.2792.45
	// WebView2.h puts its BOOL setter at slot 38, not the binding's slot 4.
	regions, err := settings.Query("{0528a73b-e92d-49f4-927a-e547dddaa37d}")
	if err != nil {
		return i18n.Wrap("err.quickinput.drag_unsupported", map[string]string{"err": err.Error()}, err)
	}
	defer regions.Release()
	if err = regions.Call(Wv2Settings9PutIsNonClientRegionSupportEnabled, 1); err != nil {
		return err
	}
	if err = s.events(); err != nil {
		return err
	}
	pattern, _ := windows.UTF16PtrFromString("*")
	if err = s.core.Call(Wv2CoreAddWebResourceRequestedFilter, uintptr(unsafe.Pointer(pattern)), 0); err != nil {
		return err
	}
	return s.core.PutText(Wv2CoreNavigate, s.PageURL())
}

func (s *Surface) events() error {
	add := func(event EventSubscription, err error) error {
		if err == nil {
			s.subscriptions = append(s.subscriptions, event)
		}
		return err
	}
	if err := add(Subscribe[messageCallback](s.core, Wv2CoreAddWebMessageReceived, s.receiveMessage)); err != nil {
		return err
	}
	if err := add(Subscribe[resourceCallback](s.core, Wv2CoreAddWebResourceRequested, s.resourceRequested)); err != nil {
		return err
	}
	if err := add(Subscribe[navigationCallback](s.core, Wv2CoreAddNavigationStarting, func(_ uintptr, args *ComRef) uintptr {
		uri, err := args.Text(Wv2NavStartingGetURI)
		if err != nil || uri != s.PageURL() || s.documentReady {
			_ = args.Call(Wv2NavStartingPutCancel, 1)
		}
		return 0
	})); err != nil {
		return err
	}
	if err := add(Subscribe[navigationCallback](s.core, Wv2CoreAddFrameNavigationStarting, func(_ uintptr, args *ComRef) uintptr {
		_ = args.Call(Wv2NavStartingPutCancel, 1)
		return 0
	})); err != nil {
		return err
	}
	if err := add(Subscribe[newWindowCallback](s.core, Wv2CoreAddNewWindowRequested, func(_ uintptr, args *ComRef) uintptr {
		_ = args.Call(Wv2NewWindowPutHandled, 1)
		return 0
	})); err != nil {
		return err
	}
	if err := add(Subscribe[permissionCallback](s.core, Wv2CoreAddPermissionRequested, func(_ uintptr, args *ComRef) uintptr {
		_ = args.Call(Wv2PermissionPutState, Wv2PermissionStateDeny)
		return 0
	})); err != nil {
		return err
	}
	if err := add(Subscribe[processCallback](s.core, Wv2CoreAddProcessFailed, func(_ uintptr, _ *ComRef) uintptr {
		if !s.closing && s.onFailure != nil {
			go s.onFailure(i18n.Err("err.quickinput.renderer_crashed_retry"))
		}
		return 0
	})); err != nil {
		return err
	}
	extension, err := s.core.Query("{20d02d59-6df2-42dc-bd06-f98a694b1302}")
	if err != nil {
		return err
	}
	defer extension.Release()
	event, err := Subscribe[downloadCallback](extension, Wv2Core4AddDownloadStarting, func(_ uintptr, args *ComRef) uintptr {
		_ = args.Call(Wv2DownloadPutCancel, 1)
		return 0
	})
	if err != nil {
		return err
	}
	// The subscription owns an interface reference until it is removed.
	event.object.Retain()
	closeHandler := event.close
	event.close = func() error { defer event.object.Release(); return closeHandler() }
	s.subscriptions = append(s.subscriptions, event)
	return nil
}

func (s *Surface) receiveMessage(_ uintptr, args *ComRef) uintptr {
	source, err := args.Text(Wv2WebMessageGetSource)
	if err != nil || source != s.PageURL() || s.closing {
		return 0
	}
	current, err := s.core.Text(Wv2CoreGetSource)
	if err != nil || current != s.PageURL() {
		return 0
	}
	limit := s.messageLimit()
	message, err := args.BoundedText(Wv2WebMessageGetWebMessageJSON, limit)
	if err != nil {
		return 0
	}
	if handler, ok := s.role.(AdditionalObjectsHandler); ok {
		paths, err := additionalFiles(args, limit-len(message))
		if err != nil || len(paths) > 0 {
			handler.HandleAdditionalObjects(s, message, paths, err)
			return 0
		}
	}
	if s.role != nil {
		s.role.HandleMessage(s, message)
	}
	if s.onMessage != nil {
		s.onMessage(message)
	}
	return 0
}

func (s *Surface) resourceRequested(_ uintptr, args *ComRef) uintptr {
	request, err := args.Object(Wv2ResourceArgsGetRequest)
	if err != nil {
		return 0
	}
	defer request.Release()
	uri, _ := request.Text(Wv2ResourceReqGetURI)
	method, _ := request.Text(Wv2ResourceReqGetMethod)
	if interceptor, ok := s.role.(ResourceInterceptor); ok {
		if interceptor.InterceptResource(s, request, args, method, uri) {
			return 0
		}
	}
	var body []byte
	var mime string
	var status int
	if server, ok := s.role.(ResourceServer); ok {
		body, mime, status = server.ServeResource(s, method, uri)
	} else {
		body, mime, status = []byte("403"), "text/plain", 403
	}
	streamPointer, _, _ := ShlwapiDLL.NewProc("SHCreateMemStream").Call(uintptr(unsafe.Pointer(&body[0])), uintptr(len(body)))
	if streamPointer == 0 {
		return 0
	}
	// SHCreateMemStream returns an IStream allocated by Windows, never Go heap
	// memory. Copy its pointer bits into a typed native reference immediately.
	var stream *ComRef
	*(*uintptr)(unsafe.Pointer(&stream)) = streamPointer
	defer stream.Release()
	reason, _ := windows.UTF16PtrFromString("Response")
	policy := "default-src 'none'"
	if overrider, ok := s.role.(CSPOverrider); ok {
		policy = overrider.ContentSecurityPolicy()
	}
	headers, _ := windows.UTF16PtrFromString("Content-Type: " + mime + "\r\nCache-Control: no-store\r\nX-Content-Type-Options: nosniff\r\nContent-Security-Policy: " + policy)
	var response *ComRef
	err = s.environment.Call(Wv2EnvCreateWebResourceResponse, streamPointer, uintptr(status), uintptr(unsafe.Pointer(reason)), uintptr(unsafe.Pointer(headers)), uintptr(unsafe.Pointer(&response)))
	if err == nil {
		_ = args.Call(Wv2ResourceArgsPutResponse, uintptr(unsafe.Pointer(response)))
		response.Release()
	}
	return 0
}

// PostJSON sends a JSON web message only when the WebView2 core is still on
// the surface's trusted origin URL.
func (s *Surface) PostJSON(value any) error {
	current, err := s.core.Text(Wv2CoreGetSource)
	if err != nil || current != s.PageURL() {
		return i18n.Err("err.quickinput.invalid_origin")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.core.PutText(Wv2CorePostWebMessageAsJSON, string(data))
}
