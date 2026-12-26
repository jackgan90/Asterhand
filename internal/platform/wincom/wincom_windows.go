//go:build windows

// Package wincom provides minimal low-level COM vtable dispatch primitives.
// Interface-specific vtable slot constants and return-value semantics belong
// to each caller package.
package wincom

import (
	"syscall"
	"unsafe"
)

const (
	SlotQueryInterface uintptr = 0
	SlotAddRef         uintptr = 1
	SlotRelease        uintptr = 2
)

type comObject struct {
	vtable *[4096]uintptr
}

// Call invokes the COM vtable method at slot on obj, prepending obj as the
// receiver (this) pointer. It returns the raw syscall return value so callers
// can preserve their own HRESULT, void, or pointer return semantics.
//
// Call returns 0 without invoking anything if obj == 0.
//
// Native out-pointers must stay alive and at a stable address across this
// wrapper even if the Go stack grows before SyscallN.
//
//go:uintptrescapes
func Call(obj uintptr, slot uintptr, args ...uintptr) uintptr {
	if obj == 0 {
		return 0
	}
	var target *comObject
	*(*uintptr)(unsafe.Pointer(&target)) = obj
	fn := target.vtable[slot]

	var stack [16]uintptr
	var params []uintptr
	if 1+len(args) <= len(stack) {
		params = stack[:1+len(args)]
	} else {
		params = make([]uintptr, 1+len(args))
	}
	params[0] = obj
	copy(params[1:], args)
	ret, _, _ := syscall.SyscallN(fn, params...)
	return ret
}

// Release invokes IUnknown::Release (slot 2) on obj if non-zero.
func Release(obj uintptr) {
	if obj != 0 {
		Call(obj, SlotRelease)
	}
}
