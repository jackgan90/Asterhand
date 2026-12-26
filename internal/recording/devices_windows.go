//go:build windows

package recording

import (
	"runtime"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

// Only query the friendly names of enabled endpoints. No audio client is
// activated until the user explicitly begins a recording with an audio source.
func audioEndpoints(enumerator *webviewhost.ComRef, flow uintptr) []Endpoint {
	var list *webviewhost.ComRef
	if enumerator.Call(webviewhost.MmDevEnumEnumAudioEndpoints, flow, 1, uintptr(unsafe.Pointer(&list))) != nil {
		return nil
	}
	defer list.Release()
	var count uint32
	if list.Call(webviewhost.MmDevCollectionGetCount, uintptr(unsafe.Pointer(&count))) != nil {
		return nil
	}
	var endpoints []Endpoint
	for i := uint32(0); i < min(count, 64); i++ {
		var dev *webviewhost.ComRef
		if list.Call(webviewhost.MmDevCollectionItem, uintptr(i), uintptr(unsafe.Pointer(&dev))) != nil {
			continue
		}
		id, err := dev.BoundedText(webviewhost.MmDevGetID, 1024)
		name := endpointDisplayName(dev)
		dev.Release()
		if err == nil && id != "" && name != "" {
			endpoints = append(endpoints, Endpoint{Name: name, ID: id})
		}
	}
	return endpoints
}

func endpointDisplayName(dev *webviewhost.ComRef) string {
	var props *webviewhost.ComRef
	if dev.Call(webviewhost.MmDevOpenPropertyStore, 0, uintptr(unsafe.Pointer(&props))) != nil {
		return ""
	}
	defer props.Release()
	// PKEY_Device_FriendlyName, represented as a PROPVARIANT of type VT_LPWSTR.
	fmtID, _ := windows.GUIDFromString("{a45c254e-df1c-4efd-8020-67d146a850e0}")
	key := struct {
		Format windows.GUID
		PID    uint32
	}{fmtID, 14}
	var value struct {
		Type    uint16
		Padding [3]uint16
		Text    *uint16
		Extra   uintptr
	}
	if props.Call(webviewhost.PropStoreGetValue, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&value))) != nil {
		return ""
	}
	defer webviewhost.Ole32DLL.NewProc("PropVariantClear").Call(uintptr(unsafe.Pointer(&value)))
	if value.Type != 31 || value.Text == nil {
		return ""
	}
	return windows.UTF16PtrToString(value.Text)
}

// EnumerateDevices returns active render (system) and capture (mic) audio endpoints.
func EnumerateDevices() Devices {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := webviewhost.Ole32DLL.NewProc("CoInitializeEx").Call(0, 0); int32(hr) < 0 {
		return Devices{}
	}
	defer webviewhost.Ole32DLL.NewProc("CoUninitialize").Call()
	object := webviewhost.CoCreateInstance("{bcde0395-e52f-467c-8e3d-c4579291692e}", "{a95664d2-9614-4f35-a746-de8db63617e6}")
	if object == nil {
		return Devices{}
	}
	defer object.Release()
	return Devices{Systems: audioEndpoints(object, 0), Mics: audioEndpoints(object, 1)}
}
