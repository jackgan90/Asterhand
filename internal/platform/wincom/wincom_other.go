//go:build !windows

// Package wincom provides minimal low-level COM vtable dispatch primitives.
// On non-Windows platforms its functions are compile-time no-op stubs.
package wincom

const (
	SlotQueryInterface uintptr = 0
	SlotAddRef         uintptr = 1
	SlotRelease        uintptr = 2
)

//go:uintptrescapes
func Call(obj uintptr, slot uintptr, args ...uintptr) uintptr { return 0 }

func Release(obj uintptr) {}
