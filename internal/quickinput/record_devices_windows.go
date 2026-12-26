//go:build windows

package quickinput

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func recordCOM(class, iid string) *comRef {
	clsid, _ := windows.GUIDFromString(class)
	id, _ := windows.GUIDFromString(iid)
	var object *comRef
	hr, _, _ := oleDLL.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsid)), 0, 1, uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&object)))
	if int32(hr) < 0 {
		return nil
	}
	return object
}

// Only query the friendly names of enabled endpoints. No audio client is
// activated until the user explicitly begins a recording with an audio source.
func recordingEndpoints(enumerator *comRef, flow uintptr) []recordingEndpoint {
	var list *comRef
	if enumerator.call(mmDevEnumEnumAudioEndpoints, flow, 1, uintptr(unsafe.Pointer(&list))) != nil {
		return nil
	}
	defer list.release()
	var count uint32
	if list.call(mmDevCollectionGetCount, uintptr(unsafe.Pointer(&count))) != nil {
		return nil
	}
	var endpoints []recordingEndpoint
	for i := uint32(0); i < min(count, 64); i++ {
		var dev *comRef
		if list.call(mmDevCollectionItem, uintptr(i), uintptr(unsafe.Pointer(&dev))) != nil {
			continue
		}
		id, err := dev.boundedText(mmDevGetID, 1024)
		name := endpointDisplayName(dev)
		dev.release()
		if err == nil && id != "" && name != "" {
			endpoints = append(endpoints, recordingEndpoint{name: name, id: id})
		}
	}
	return endpoints
}

func endpointDisplayName(dev *comRef) string {
	var props *comRef
	if dev.call(mmDevOpenPropertyStore, 0, uintptr(unsafe.Pointer(&props))) != nil {
		return ""
	}
	defer props.release()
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
	if props.call(propStoreGetValue, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&value))) != nil {
		return ""
	}
	defer oleDLL.NewProc("PropVariantClear").Call(uintptr(unsafe.Pointer(&value)))
	if value.Type != 31 || value.Text == nil {
		return ""
	}
	return windows.UTF16PtrToString(value.Text)
}

func enumerateRecordingDevices() recordingDevices {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := oleDLL.NewProc("CoInitializeEx").Call(0, 0); int32(hr) < 0 {
		return recordingDevices{}
	}
	defer oleDLL.NewProc("CoUninitialize").Call()
	object := recordCOM("{bcde0395-e52f-467c-8e3d-c4579291692e}", "{a95664d2-9614-4f35-a746-de8db63617e6}")
	if object == nil {
		return recordingDevices{}
	}
	defer object.release()
	return recordingDevices{systems: recordingEndpoints(object, 0), mics: recordingEndpoints(object, 1)}
}

func (c *captureSurface) loadDevices(s *nativeSurface) {
	if c.loadingDevices || c.ctx == nil {
		return
	}
	if c.devices.systems != nil || c.devices.mics != nil {
		c.recordReply(s, "devices", "")
		return
	}
	c.loadingDevices = true
	go func() {
		result := enumerateRecordingDevices()
		_ = s.dispatch(c.ctx, func() {
			if s.capture != c || c.closed || c.ctx.Err() != nil {
				return
			}
			c.loadingDevices = false
			c.devices = result
			if c.record == nil {
				c.recordReply(s, "devices", "")
			}
		})
	}()
}
