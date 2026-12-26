//go:build windows

package quickinput

import (
	"fmt"
	"strconv"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/platform/wincom"
	"github.com/wailsapp/go-webview2/pkg/combridge"
	"golang.org/x/sys/windows"
)

// Vtable slots include inherited interfaces from Microsoft.Web.WebView2
// 1.0.2792.45 WebView2.h, mmdeviceapi.h, propsys.h, and wincodec.h.
const (
	// IUnknown
	comSlotQueryInterface = int(wincom.SlotQueryInterface)
	comSlotAddRef         = int(wincom.SlotAddRef)

	// ICoreWebView2Environment / Environment5 / Environment10 / Environment12
	wv2EnvCreateWebResourceResponse   = 4
	wv2EnvGetBrowserVersionString     = 5
	wv2EnvAddBrowserProcessExited     = 12
	wv2EnvCreateControllerOptions     = 20
	wv2EnvCreateControllerWithOptions = 21
	wv2EnvCreateSharedBuffer          = 24

	// ICoreWebView2ControllerOptions
	wv2ControllerOptsPutProfileName            = 4
	wv2ControllerOptsPutIsInPrivateModeEnabled = 6

	// ICoreWebView2Controller / Controller2
	wv2ControllerPutIsVisible               = 4
	wv2ControllerPutBounds                  = 6
	wv2ControllerMoveFocus                  = 12
	wv2ControllerClose                      = 24
	wv2ControllerGetCoreWebView2            = 25
	wv2Controller2PutDefaultBackgroundColor = 27

	// ICoreWebView2 / _3 / _4 / _17
	wv2CoreGetSettings                   = 3
	wv2CoreGetSource                     = 4
	wv2CoreNavigate                      = 5
	wv2CoreAddNavigationStarting         = 7
	wv2CoreAddFrameNavigationStarting    = 17
	wv2CoreAddPermissionRequested        = 23
	wv2CoreAddProcessFailed              = 25
	wv2CorePostWebMessageAsJSON          = 32
	wv2CoreAddWebMessageReceived         = 34
	wv2CoreAddNewWindowRequested         = 44
	wv2CoreAddWebResourceRequested       = 55
	wv2CoreAddWebResourceRequestedFilter = 57
	wv2Core3TrySuspend                   = 68
	wv2Core3Resume                       = 69
	wv2Core4AddDownloadStarting          = 75
	wv2Core17PostSharedBufferToScript    = 116

	// ICoreWebView2Settings / Settings3 / Settings4 / Settings9
	wv2SettingsPutAreDefaultScriptDialogsEnabled    = 8
	wv2SettingsPutIsStatusBarEnabled                = 10
	wv2SettingsPutAreDevToolsEnabled                = 12
	wv2SettingsPutAreDefaultContextMenusEnabled     = 14
	wv2SettingsPutAreHostObjectsAllowed             = 16
	wv2SettingsPutIsZoomControlEnabled              = 18
	wv2SettingsPutIsBuiltInErrorPageEnabled         = 20
	wv2Settings3PutAreBrowserAcceleratorKeysEnabled = 24
	wv2Settings4PutIsPasswordAutosaveEnabled        = 26
	wv2Settings4PutIsGeneralAutofillEnabled         = 28
	wv2Settings9PutIsNonClientRegionSupportEnabled  = 38

	// WebView2 event args, requests, headers, and shared buffers
	wv2NavStartingGetURI           = 3
	wv2NavStartingPutCancel        = 8
	wv2NewWindowPutHandled         = 6
	wv2PermissionPutState          = 7
	wv2PermissionStateDeny         = 2
	wv2DownloadPutCancel           = 5
	wv2WebMessageGetSource         = 3
	wv2WebMessageGetWebMessageJSON = 4
	wv2ResourceArgsGetRequest      = 3
	wv2ResourceArgsPutResponse     = 5
	wv2ResourceReqGetURI           = 3
	wv2ResourceReqGetMethod        = 5
	wv2ResourceReqGetHeaders       = 9
	wv2HTTPHeadersGetHeader        = 3
	wv2SharedBufferGetSize         = 3
	wv2SharedBufferGetBuffer       = 4
	wv2SharedBufferClose           = 7
	wv2SharedBufferAccessReadOnly  = 0

	// MMDeviceAPI & PropertyStore (audio endpoint discovery)
	mmDevEnumEnumAudioEndpoints = 3
	mmDevCollectionGetCount     = 3
	mmDevCollectionItem         = 4
	mmDevOpenPropertyStore      = 4
	mmDevGetID                  = 5
	propStoreGetValue           = 5

	// WIC (seekable recording preview sub-stream)
	wicFactoryCreateStream         = 14
	wicStreamInitFromIStreamRegion = 17
)

// Slots are the inherited Win32 ABI from Microsoft.Web.WebView2 1.0.2792.45
// WebView2.h, not the incomplete generated extension vtables in the binding.
type comRef struct{ table *[128]uintptr }

// uintptr arguments include native out-pointers. Force their Go allocation and
// lifetime across this wrapper; otherwise a stack growth before SyscallN can
// leave COM writing through an address on the old Go stack.
//
//go:uintptrescapes
func (p *comRef) call(slot int, args ...uintptr) error {
	if p == nil {
		return fmt.Errorf("WebView2 interface unavailable")
	}
	hr := wincom.Call(uintptr(unsafe.Pointer(p)), uintptr(slot), args...)
	if int32(hr) < 0 {
		return fmt.Errorf("WebView2 HRESULT 0x%08x", uint32(hr))
	}
	return nil
}

func (p *comRef) release() {
	if p != nil {
		wincom.Release(uintptr(unsafe.Pointer(p)))
	}
}
func (p *comRef) retain() *comRef {
	if p != nil {
		_ = p.call(comSlotAddRef)
	}
	return p
}
func (p *comRef) query(id string) (*comRef, error) {
	guid, err := windows.GUIDFromString(id)
	if err != nil {
		return nil, err
	}
	var result *comRef
	err = p.call(comSlotQueryInterface, uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&result)))
	return result, err
}

func (p *comRef) object(slot int) (*comRef, error) {
	var result *comRef
	err := p.call(slot, uintptr(unsafe.Pointer(&result)))
	if err == nil && result == nil {
		err = i18n.ErrArgs("err.quickinput.com_null_interface", map[string]string{"slot": strconv.Itoa(slot)})
	}
	return result, err
}

func (p *comRef) text(slot int) (string, error) {
	return p.boundedText(slot, 4096)
}

func (p *comRef) boundedText(slot, limit int) (string, error) {
	var result *uint16
	if err := p.call(slot, uintptr(unsafe.Pointer(&result))); err != nil {
		return "", err
	}
	if result == nil {
		return "", nil
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(result))
	units := make([]uint16, 0, min(limit, 4096))
	for i := 0; i <= limit; i++ {
		unit := *(*uint16)(unsafe.Add(unsafe.Pointer(result), uintptr(i)*2))
		if unit == 0 {
			text := windows.UTF16ToString(units)
			if len(text) > limit {
				return "", i18n.Err("err.quickinput.com_text_too_long")
			}
			return text, nil
		}
		units = append(units, unit)
	}
	return "", i18n.Err("err.quickinput.com_text_too_long")
}

func (p *comRef) putText(slot int, text string) error {
	value, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	return p.call(slot, uintptr(unsafe.Pointer(value)))
}

type callbackFunc struct {
	fn func(uintptr, *comRef) uintptr
}

func (c *callbackFunc) Invoke(a uintptr, b *comRef) uintptr { return c.fn(a, b) }

type comCallback interface {
	combridge.IUnknown
	Invoke(uintptr, *comRef) uintptr
}
type controllerCallback interface{ comCallback }
type messageCallback interface{ comCallback }
type navigationCallback interface{ comCallback }
type resourceCallback interface{ comCallback }
type newWindowCallback interface{ comCallback }
type permissionCallback interface{ comCallback }
type processCallback interface{ comCallback }
type downloadCallback interface{ comCallback }
type browserExitCallback interface{ comCallback }

func registerCallback[T comCallback](id string) {
	combridge.RegisterVTable[combridge.IUnknown, T](id, func(this, a uintptr, b *comRef) uintptr {
		return combridge.Resolve[T](this).Invoke(a, b)
	})
}

func init() {
	registerCallback[controllerCallback]("{6c4819f3-c9b7-4260-8127-c9f5bde7f68c}")
	registerCallback[messageCallback]("{57213f19-00e6-49fa-8e07-898ea01ecbd2}")
	registerCallback[navigationCallback]("{9adbe429-f36d-432b-9ddc-f8881fbd76e3}")
	registerCallback[resourceCallback]("{ab00b74c-15f1-4646-80e8-e76341d25d71}")
	registerCallback[newWindowCallback]("{d4c185fe-c81c-4989-97af-2d3fa7ab5651}")
	registerCallback[permissionCallback]("{15e1c6a3-c72a-4df3-91d7-d097fbec6bfd}")
	registerCallback[processCallback]("{79e0aea4-990b-42d9-aa1d-0fcc2e5bc7f1}")
	registerCallback[downloadCallback]("{efedc989-c396-41ca-83f7-07f845a55724}")
	registerCallback[browserExitCallback]("{fa504257-a216-4911-a860-fe8825712861}")
}

func newCallback[T comCallback](fn func(uintptr, *comRef) uintptr) *combridge.ComObject[T] {
	return combridge.New[T](any(&callbackFunc{fn: fn}).(T))
}

type eventSubscription struct {
	object *comRef
	remove int
	token  int64
	close  func() error
}

func subscribe[T comCallback](p *comRef, add int, fn func(uintptr, *comRef) uintptr) (eventSubscription, error) {
	h := newCallback[T](fn)
	var token int64
	err := p.call(add, h.Ref(), uintptr(unsafe.Pointer(&token)))
	if err != nil {
		_ = h.Close()
		return eventSubscription{}, err
	}
	return eventSubscription{p, add + 1, token, h.Close}, nil
}

func (e eventSubscription) unsubscribe() {
	_ = e.object.call(e.remove, uintptr(e.token))
	_ = e.close()
}
