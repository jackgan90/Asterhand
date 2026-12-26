//go:build windows

package wincom

import (
	"syscall"
	"testing"
	"unsafe"
)

func TestCallAndReleaseDispatch(t *testing.T) {
	var (
		releaseThis uintptr
		methodThis  uintptr
		gotA, gotB  uintptr
		releaseHits int
	)

	noop := syscall.NewCallback(func(this uintptr) uintptr { return 0 })
	onRelease := syscall.NewCallback(func(this uintptr) uintptr {
		releaseThis = this
		releaseHits++
		return 0
	})
	onMethod := syscall.NewCallback(func(this, a, b, outPtr uintptr) uintptr {
		methodThis = this
		gotA = a
		gotB = b
		if outPtr != 0 {
			var dst *uint32
			*(*uintptr)(unsafe.Pointer(&dst)) = outPtr
			*dst = 0x12345678
		}
		return 0x80070005 // E_ACCESSDENIED (verifies raw return preservation)
	})

	vtbl := [4]uintptr{noop, noop, onRelease, onMethod}
	fakeObj := struct {
		vtbl *[4]uintptr
	}{vtbl: &vtbl}
	objPtr := uintptr(unsafe.Pointer(&fakeObj))

	var out uint32
	ret := Call(objPtr, 3, 42, 99, uintptr(unsafe.Pointer(&out)))
	if ret != 0x80070005 {
		t.Fatalf("Call raw return = %#x, want 0x80070005", ret)
	}
	if methodThis != objPtr || gotA != 42 || gotB != 99 {
		t.Fatalf("unexpected args: this=%#x (want %#x) a=%d b=%d", methodThis, objPtr, gotA, gotB)
	}
	if out != 0x12345678 {
		t.Fatalf("out-pointer value = %#x, want 0x12345678", out)
	}

	Release(objPtr)
	if releaseHits != 1 || releaseThis != objPtr {
		t.Fatalf("Release hits=%d this=%#x (want 1, %#x)", releaseHits, releaseThis, objPtr)
	}

	// Zero receiver is a safe no-op.
	if got := Call(0, 3, 1, 2); got != 0 {
		t.Fatalf("Call(0, ...) = %#x, want 0", got)
	}
	Release(0)
	if releaseHits != 1 {
		t.Fatalf("Release(0) incremented releaseHits to %d", releaseHits)
	}
}
