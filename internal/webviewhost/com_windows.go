//go:build windows

package webviewhost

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
	ComSlotQueryInterface = int(wincom.SlotQueryInterface)
	ComSlotAddRef         = int(wincom.SlotAddRef)

	// ICoreWebView2Environment / Environment5 / Environment10 / Environment12
	Wv2EnvCreateWebResourceResponse   = 4
	Wv2EnvGetBrowserVersionString     = 5
	Wv2EnvAddBrowserProcessExited     = 12
	Wv2EnvCreateControllerOptions     = 20
	Wv2EnvCreateControllerWithOptions = 21
	Wv2EnvCreateSharedBuffer          = 24

	// ICoreWebView2ControllerOptions
	Wv2ControllerOptsPutProfileName            = 4
	Wv2ControllerOptsPutIsInPrivateModeEnabled = 6

	// ICoreWebView2Controller / Controller2
	Wv2ControllerPutIsVisible               = 4
	Wv2ControllerPutBounds                  = 6
	Wv2ControllerMoveFocus                  = 12
	Wv2ControllerClose                      = 24
	Wv2ControllerGetCoreWebView2            = 25
	Wv2Controller2PutDefaultBackgroundColor = 27

	// ICoreWebView2 / _3 / _4 / _17
	Wv2CoreGetSettings                   = 3
	Wv2CoreGetSource                     = 4
	Wv2CoreNavigate                      = 5
	Wv2CoreAddNavigationStarting         = 7
	Wv2CoreAddFrameNavigationStarting    = 17
	Wv2CoreAddPermissionRequested        = 23
	Wv2CoreAddProcessFailed              = 25
	Wv2CorePostWebMessageAsJSON          = 32
	Wv2CoreAddWebMessageReceived         = 34
	Wv2CoreAddNewWindowRequested         = 44
	Wv2CoreAddWebResourceRequested       = 55
	Wv2CoreAddWebResourceRequestedFilter = 57
	Wv2Core3TrySuspend                   = 68
	Wv2Core3Resume                       = 69
	Wv2Core4AddDownloadStarting          = 75
	Wv2Core17PostSharedBufferToScript    = 116

	// ICoreWebView2Settings / Settings3 / Settings4 / Settings9
	Wv2SettingsPutAreDefaultScriptDialogsEnabled    = 8
	Wv2SettingsPutIsStatusBarEnabled                = 10
	Wv2SettingsPutAreDevToolsEnabled                = 12
	Wv2SettingsPutAreDefaultContextMenusEnabled     = 14
	Wv2SettingsPutAreHostObjectsAllowed             = 16
	Wv2SettingsPutIsZoomControlEnabled              = 18
	Wv2SettingsPutIsBuiltInErrorPageEnabled         = 20
	Wv2Settings3PutAreBrowserAcceleratorKeysEnabled = 24
	Wv2Settings4PutIsPasswordAutosaveEnabled        = 26
	Wv2Settings4PutIsGeneralAutofillEnabled         = 28
	Wv2Settings9PutIsNonClientRegionSupportEnabled  = 38

	// WebView2 event args, requests, headers, and shared buffers
	Wv2NavStartingGetURI           = 3
	Wv2NavStartingPutCancel        = 8
	Wv2NewWindowPutHandled         = 6
	Wv2PermissionPutState          = 7
	Wv2PermissionStateDeny         = 2
	Wv2DownloadPutCancel           = 5
	Wv2WebMessageGetSource         = 3
	Wv2WebMessageGetWebMessageJSON = 4
	Wv2ResourceArgsGetRequest      = 3
	Wv2ResourceArgsPutResponse     = 5
	Wv2ResourceReqGetURI           = 3
	Wv2ResourceReqGetMethod        = 5
	Wv2ResourceReqGetHeaders       = 9
	Wv2HTTPHeadersGetHeader        = 3
	Wv2SharedBufferGetSize         = 3
	Wv2SharedBufferGetBuffer       = 4
	Wv2SharedBufferClose           = 7
	Wv2SharedBufferAccessReadOnly  = 0

	// MMDeviceAPI & PropertyStore (audio endpoint discovery)
	MmDevEnumEnumAudioEndpoints = 3
	MmDevCollectionGetCount     = 3
	MmDevCollectionItem         = 4
	MmDevOpenPropertyStore      = 4
	MmDevGetID                  = 5
	PropStoreGetValue           = 5

	// WIC (seekable recording preview sub-stream)
	WicFactoryCreateStream         = 14
	WicStreamInitFromIStreamRegion = 17
)

// ComRef points to a COM interface vtable. Slots follow the inherited Win32 ABI
// from Microsoft.Web.WebView2 1.0.2792.45 WebView2.h.
type ComRef struct{ Table *[128]uintptr }

// CoCreateInstance instantiates a local in-process COM object by CLSID and IID.
func CoCreateInstance(class, iid string) *ComRef {
	clsid, _ := windows.GUIDFromString(class)
	id, _ := windows.GUIDFromString(iid)
	var object *ComRef
	hr, _, _ := Ole32DLL.NewProc("CoCreateInstance").Call(
		uintptr(unsafe.Pointer(&clsid)), 0, 1,
		uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&object)),
	)
	if int32(hr) < 0 {
		return nil
	}
	return object
}

// uintptr arguments include native out-pointers. Force their Go allocation and
// lifetime across this wrapper; otherwise a stack growth before SyscallN can
// leave COM writing through an address on the old Go stack.
//
//go:uintptrescapes
func (p *ComRef) Call(slot int, args ...uintptr) error {
	if p == nil {
		return fmt.Errorf("WebView2 interface unavailable")
	}
	hr := wincom.Call(uintptr(unsafe.Pointer(p)), uintptr(slot), args...)
	if int32(hr) < 0 {
		return fmt.Errorf("WebView2 HRESULT 0x%08x", uint32(hr))
	}
	return nil
}

func (p *ComRef) Release() {
	if p != nil {
		wincom.Release(uintptr(unsafe.Pointer(p)))
	}
}

func (p *ComRef) Retain() *ComRef {
	if p != nil {
		_ = p.Call(ComSlotAddRef)
	}
	return p
}

func (p *ComRef) Query(id string) (*ComRef, error) {
	guid, err := windows.GUIDFromString(id)
	if err != nil {
		return nil, err
	}
	var result *ComRef
	err = p.Call(ComSlotQueryInterface, uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&result)))
	return result, err
}

func (p *ComRef) Object(slot int) (*ComRef, error) {
	var result *ComRef
	err := p.Call(slot, uintptr(unsafe.Pointer(&result)))
	if err == nil && result == nil {
		err = i18n.ErrArgs("err.quickinput.com_null_interface", map[string]string{"slot": strconv.Itoa(slot)})
	}
	return result, err
}

func (p *ComRef) Text(slot int) (string, error) {
	return p.BoundedText(slot, 4096)
}

func (p *ComRef) BoundedText(slot, limit int) (string, error) {
	var result *uint16
	if err := p.Call(slot, uintptr(unsafe.Pointer(&result))); err != nil {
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

func (p *ComRef) PutText(slot int, text string) error {
	value, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	return p.Call(slot, uintptr(unsafe.Pointer(value)))
}

type callbackFunc struct {
	fn func(uintptr, *ComRef) uintptr
}

func (c *callbackFunc) Invoke(a uintptr, b *ComRef) uintptr { return c.fn(a, b) }

type ComCallback interface {
	combridge.IUnknown
	Invoke(uintptr, *ComRef) uintptr
}
type controllerCallback interface{ ComCallback }
type messageCallback interface{ ComCallback }
type navigationCallback interface{ ComCallback }
type resourceCallback interface{ ComCallback }
type newWindowCallback interface{ ComCallback }
type permissionCallback interface{ ComCallback }
type processCallback interface{ ComCallback }
type downloadCallback interface{ ComCallback }
type browserExitCallback interface{ ComCallback }

func RegisterCallback[T ComCallback](id string) {
	combridge.RegisterVTable[combridge.IUnknown, T](id, func(this, a uintptr, b *ComRef) uintptr {
		return combridge.Resolve[T](this).Invoke(a, b)
	})
}

func init() {
	RegisterCallback[controllerCallback]("{6c4819f3-c9b7-4260-8127-c9f5bde7f68c}")
	RegisterCallback[messageCallback]("{57213f19-00e6-49fa-8e07-898ea01ecbd2}")
	RegisterCallback[navigationCallback]("{9adbe429-f36d-432b-9ddc-f8881fbd76e3}")
	RegisterCallback[resourceCallback]("{ab00b74c-15f1-4646-80e8-e76341d25d71}")
	RegisterCallback[newWindowCallback]("{d4c185fe-c81c-4989-97af-2d3fa7ab5651}")
	RegisterCallback[permissionCallback]("{15e1c6a3-c72a-4df3-91d7-d097fbec6bfd}")
	RegisterCallback[processCallback]("{79e0aea4-990b-42d9-aa1d-0fcc2e5bc7f1}")
	RegisterCallback[downloadCallback]("{efedc989-c396-41ca-83f7-07f845a55724}")
	RegisterCallback[browserExitCallback]("{fa504257-a216-4911-a860-fe8825712861}")
}

func NewCallback[T ComCallback](fn func(uintptr, *ComRef) uintptr) *combridge.ComObject[T] {
	return combridge.New[T](any(&callbackFunc{fn: fn}).(T))
}

type EventSubscription struct {
	object *ComRef
	remove int
	token  int64
	close  func() error
}

func Subscribe[T ComCallback](p *ComRef, add int, fn func(uintptr, *ComRef) uintptr) (EventSubscription, error) {
	h := NewCallback[T](fn)
	var token int64
	err := p.Call(add, h.Ref(), uintptr(unsafe.Pointer(&token)))
	if err != nil {
		_ = h.Close()
		return EventSubscription{}, err
	}
	return EventSubscription{p, add + 1, token, h.Close}, nil
}

func (e EventSubscription) Unsubscribe() {
	_ = e.object.Call(e.remove, uintptr(e.token))
	_ = e.close()
}
