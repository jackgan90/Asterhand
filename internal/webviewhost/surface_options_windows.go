//go:build windows

package webviewhost

import (
	"fmt"
	"os"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
)

func (s *Surface) windowClass() string {
	if cfg, ok := s.role.(WindowClassConfigurator); ok {
		return cfg.WindowClass()
	}
	return fmt.Sprintf("Asterhand.QuickInput.%d.%d", os.Getpid(), uiSequence.Add(1))
}

func (s *Surface) initialBounds() WindowBounds {
	if cfg, ok := s.role.(InitialBoundsConfigurator); ok {
		return cfg.InitialBounds()
	}
	return WindowBounds{Right: 680, Bottom: InitialSurfaceHeight}
}

func (s *Surface) configureProfile(options *ComRef) error {
	name, private := "AsterhandQuickInput", uintptr(1)
	if cfg, ok := s.role.(ProfileConfigurator); ok {
		name = cfg.ProfileName()
		if !cfg.InPrivate() {
			private = 0
		}
	}
	if err := options.Call(Wv2ControllerOptsPutIsInPrivateModeEnabled, private); err != nil {
		return err
	}
	return options.PutText(Wv2ControllerOptsPutProfileName, name)
}

func (s *Surface) messageLimit() int {
	if cfg, ok := s.role.(MessageLimitConfigurator); ok {
		if limit := cfg.MessageLimit(); limit > 0 {
			return limit
		}
	}
	return 128 * 1024
}

// PKEY_AppUserModel_ID from propkey.h, stored through IPropertyStore.
var appIDKey = struct {
	Format windows.GUID
	ID     uint32
}{windows.GUID{Data1: 0x9f4c2855, Data2: 0x9f79, Data3: 0x4b39, Data4: [8]byte{0xa8, 0xd0, 0xe1, 0xd4, 0x2d, 0xe1, 0xd5, 0xf3}}, 5}

type propertyString struct {
	Type  uint16
	_     [3]uint16
	Value *uint16
	_     uintptr
}

func windowPropertyStore(hwnd uintptr) (*ComRef, error) {
	iid, _ := windows.GUIDFromString("{886d8eeb-8cf2-4446-8d02-cdba1dbdcf99}")
	var store *ComRef
	hr, _, _ := windows.NewLazySystemDLL("shell32.dll").NewProc("SHGetPropertyStoreForWindow").Call(
		hwnd, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&store)))
	if int32(hr) < 0 {
		return nil, i18n.Err("err.desktop.window_identity")
	}
	return store, nil
}

// SetValue takes effect immediately on HWND stores. Pass VT_EMPTY before
// destroying the HWND to release the shell's copy of the string.
func setAppUserModelID(hwnd uintptr, identity string) error {
	store, err := windowPropertyStore(hwnd)
	if err != nil {
		return err
	}
	defer store.Release()
	var value propertyString
	if identity != "" {
		value.Type = 31 // VT_LPWSTR
		value.Value, err = windows.UTF16PtrFromString(identity)
		if err != nil {
			return i18n.Err("err.desktop.window_identity")
		}
	}
	const propStoreSetValue = 6
	if err = store.Call(propStoreSetValue, uintptr(unsafe.Pointer(&appIDKey)), uintptr(unsafe.Pointer(&value))); err != nil {
		return i18n.Wrap("err.desktop.window_identity", nil, err)
	}
	return nil
}
