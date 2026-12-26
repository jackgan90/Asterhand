//go:build windows

package quickinput

import (
	"encoding/json"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
)

func (s *nativeSurface) configureContent() error {
	if s.notification != nil || s.workerAction != nil {
		// Match the page's transparent corners before navigation. Controller2
		// inherits slots 0-25; slot 27 takes COREWEBVIEW2_COLOR by value (all zero
		// means fully transparent), as declared by SDK 1.0.2792.45.
		controller, err := s.controller.query("{c979903e-d4ca-4228-92eb-47ee3fa96eab}")
		if err != nil {
			return err
		}
		err = controller.call(wv2Controller2PutDefaultBackgroundColor, 0)
		controller.release()
		if err != nil {
			return err
		}
	}
	settings, err := s.core.object(wv2CoreGetSettings)
	if err != nil {
		return err
	}
	defer settings.release()
	for _, slot := range []int{
		wv2SettingsPutAreDefaultScriptDialogsEnabled,
		wv2SettingsPutIsStatusBarEnabled,
		wv2SettingsPutAreDevToolsEnabled,
		wv2SettingsPutAreDefaultContextMenusEnabled,
		wv2SettingsPutAreHostObjectsAllowed,
		wv2SettingsPutIsZoomControlEnabled,
		wv2SettingsPutIsBuiltInErrorPageEnabled,
	} {
		if err = settings.call(slot, 0); err != nil {
			return err
		}
	}
	s4, err := settings.query("{cb56846c-4168-4d53-b04f-03b6d6796ff2}")
	if err != nil {
		return err
	}
	defer s4.release()
	for _, slot := range []int{
		wv2Settings3PutAreBrowserAcceleratorKeysEnabled,
		wv2Settings4PutIsPasswordAutosaveEnabled,
		wv2Settings4PutIsGeneralAutofillEnabled,
	} {
		if err = s4.call(slot, 0); err != nil {
			return err
		}
	}
	// ICoreWebView2Settings9 inherits Settings1—8. The SDK 1.0.2792.45
	// WebView2.h puts its BOOL setter at slot 38, not the binding's slot 4.
	regions, err := settings.query("{0528a73b-e92d-49f4-927a-e547dddaa37d}")
	if err != nil {
		return i18n.Wrap("err.quickinput.drag_unsupported", map[string]string{"err": err.Error()}, err)
	}
	defer regions.release()
	if err = regions.call(wv2Settings9PutIsNonClientRegionSupportEnabled, 1); err != nil {
		return err
	}
	if err = s.events(); err != nil {
		return err
	}
	pattern, _ := windows.UTF16PtrFromString("*")
	if err = s.core.call(wv2CoreAddWebResourceRequestedFilter, uintptr(unsafe.Pointer(pattern)), 0); err != nil {
		return err
	}
	return s.core.putText(wv2CoreNavigate, s.pageURL())
}

func (s *nativeSurface) events() error {
	add := func(event eventSubscription, err error) error {
		if err == nil {
			s.subscriptions = append(s.subscriptions, event)
		}
		return err
	}
	if err := add(subscribe[messageCallback](s.core, wv2CoreAddWebMessageReceived, s.receiveMessage)); err != nil {
		return err
	}
	if err := add(subscribe[resourceCallback](s.core, wv2CoreAddWebResourceRequested, s.resourceRequested)); err != nil {
		return err
	}
	if err := add(subscribe[navigationCallback](s.core, wv2CoreAddNavigationStarting, func(_ uintptr, args *comRef) uintptr {
		uri, err := args.text(wv2NavStartingGetURI)
		if err != nil || uri != s.pageURL() || s.documentReady {
			_ = args.call(wv2NavStartingPutCancel, 1)
		}
		return 0
	})); err != nil {
		return err
	}
	if err := add(subscribe[navigationCallback](s.core, wv2CoreAddFrameNavigationStarting, func(_ uintptr, args *comRef) uintptr {
		_ = args.call(wv2NavStartingPutCancel, 1)
		return 0
	})); err != nil {
		return err
	}
	if err := add(subscribe[newWindowCallback](s.core, wv2CoreAddNewWindowRequested, func(_ uintptr, args *comRef) uintptr {
		_ = args.call(wv2NewWindowPutHandled, 1)
		return 0
	})); err != nil {
		return err
	}
	if err := add(subscribe[permissionCallback](s.core, wv2CoreAddPermissionRequested, func(_ uintptr, args *comRef) uintptr {
		_ = args.call(wv2PermissionPutState, wv2PermissionStateDeny)
		return 0
	})); err != nil {
		return err
	}
	if err := add(subscribe[processCallback](s.core, wv2CoreAddProcessFailed, func(_ uintptr, _ *comRef) uintptr {
		if !s.closing && s.onFailure != nil {
			go s.onFailure(i18n.Err("err.quickinput.renderer_crashed_retry"))
		}
		return 0
	})); err != nil {
		return err
	}
	extension, err := s.core.query("{20d02d59-6df2-42dc-bd06-f98a694b1302}")
	if err != nil {
		return err
	}
	defer extension.release()
	event, err := subscribe[downloadCallback](extension, wv2Core4AddDownloadStarting, func(_ uintptr, args *comRef) uintptr {
		_ = args.call(wv2DownloadPutCancel, 1)
		return 0
	})
	if err != nil {
		return err
	}
	// The subscription owns an interface reference until it is removed.
	event.object.retain()
	closeHandler := event.close
	event.close = func() error { defer event.object.release(); return closeHandler() }
	s.subscriptions = append(s.subscriptions, event)
	return nil
}

func (s *nativeSurface) receiveMessage(_ uintptr, args *comRef) uintptr {
	source, err := args.text(wv2WebMessageGetSource)
	if err != nil || source != s.pageURL() || s.closing {
		return 0
	}
	current, err := s.core.text(wv2CoreGetSource)
	if err != nil || current != s.pageURL() {
		return 0
	}
	message, err := args.boundedText(wv2WebMessageGetWebMessageJSON, 128*1024)
	if err == nil && len(message) <= 128*1024 {
		if s.capture != nil {
			s.capture.message(s, message)
		} else if s.notification != nil {
			s.notificationBridgeMessage(message)
		} else if s.workerAction != nil {
			s.workerActionBridgeMessage(message)
		} else if s.log != nil {
			s.logBridgeMessage(message)
		} else {
			s.bridgeMessage(message)
		}
		if s.onMessage != nil {
			s.onMessage(message)
		}
	}
	return 0
}

func (s *nativeSurface) resourceRequested(_ uintptr, args *comRef) uintptr {
	request, err := args.object(wv2ResourceArgsGetRequest)
	if err != nil {
		return 0
	}
	defer request.release()
	uri, _ := request.text(wv2ResourceReqGetURI)
	method, _ := request.text(wv2ResourceReqGetMethod)
	var body []byte
	var mime string
	var status int
	if s.capture != nil {
		if s.capture.record != nil && s.capture.record.previewRequest(s, request, args, method, uri) {
			return 0
		}
		body, mime, status = s.capture.resource(method, uri, s.epoch)
	} else {
		body, mime, status = inputResource(method, uri)
	}
	streamPointer, _, _ := windows.NewLazySystemDLL("shlwapi.dll").NewProc("SHCreateMemStream").Call(uintptr(unsafe.Pointer(&body[0])), uintptr(len(body)))
	if streamPointer == 0 {
		return 0
	}
	// SHCreateMemStream returns an IStream allocated by Windows, never Go heap
	// memory. Copy its pointer bits into a typed native reference immediately.
	var stream *comRef
	*(*uintptr)(unsafe.Pointer(&stream)) = streamPointer
	defer stream.release()
	reason, _ := windows.UTF16PtrFromString("Response")
	policy := inputCSP
	if s.capture != nil {
		policy += "; media-src 'self'"
	}
	headers, _ := windows.UTF16PtrFromString("Content-Type: " + mime + "\r\nCache-Control: no-store\r\nX-Content-Type-Options: nosniff\r\nContent-Security-Policy: " + policy)
	var response *comRef
	err = s.environment.call(wv2EnvCreateWebResourceResponse, streamPointer, uintptr(status), uintptr(unsafe.Pointer(reason)), uintptr(unsafe.Pointer(headers)), uintptr(unsafe.Pointer(&response)))
	if err == nil {
		_ = args.call(wv2ResourceArgsPutResponse, uintptr(unsafe.Pointer(response)))
		response.release()
	}
	return 0
}

func (s *nativeSurface) postJSON(value any) error {
	current, err := s.core.text(wv2CoreGetSource)
	if err != nil || current != s.pageURL() {
		return i18n.Err("err.quickinput.invalid_origin")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.core.putText(wv2CorePostWebMessageAsJSON, string(data))
}
