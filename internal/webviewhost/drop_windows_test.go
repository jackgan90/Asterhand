//go:build windows

package webviewhost

import (
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

type dropTestRole struct {
	stubTestRole
	plain    []string
	attached []string
	paths    []string
	err      error
}

func (r *dropTestRole) HandleMessage(_ *Surface, raw string) { r.plain = append(r.plain, raw) }
func (r *dropTestRole) HandleAdditionalObjects(_ *Surface, raw string, paths []string, err error) {
	r.attached = append(r.attached, raw)
	r.paths, r.err = paths, err
}
func (r *dropTestRole) MessageLimit() int { return 2 << 20 }

func fakeCOM(releases *int) *ComRef {
	object := &ComRef{Table: new([128]uintptr)}
	object.Table[2] = windows.NewCallback(func(_ uintptr) uintptr {
		*releases++
		return 0
	})
	return object
}

func queryFakeCOM(iid string, target *ComRef) uintptr {
	expected, _ := windows.GUIDFromString(iid)
	return windows.NewCallback(func(_ uintptr, id *windows.GUID, out **ComRef) uintptr {
		if expected != *id {
			return 0x80004002 // E_NOINTERFACE
		}
		*out = target
		return 0
	})
}

// COM text getters return strings owned by CoTaskMemFree, just as WebView2 does.
func fakeCOMString(value *string) uintptr {
	return windows.NewCallback(func(_ uintptr, out **uint16) uintptr {
		text, _ := windows.UTF16FromString(*value)
		ptr, _, _ := Ole32DLL.NewProc("CoTaskMemAlloc").Call(uintptr(len(text) * 2))
		if ptr == 0 {
			return 0x8007000e
		}
		*(*uintptr)(unsafe.Pointer(out)) = ptr
		copy(unsafe.Slice(*out, len(text)), text)
		return 0
	})
}

func TestController4ExternalDropSetter(t *testing.T) {
	releases, enabled := 0, uintptr(0)
	controller := fakeCOM(&releases)
	controller.Table[0] = queryFakeCOM("{97d418d5-a426-4e49-a151-e1a10f327d9e}", controller)
	controller.Table[37] = windows.NewCallback(func(_, allow uintptr) uintptr { enabled = allow; return 0 })
	if err := allowExternalDrop(controller); err != nil || releases != 1 || enabled != 1 {
		t.Fatalf("Controller4 enabled=%d releases=%d err=%v", enabled, releases, err)
	}
}

func TestAdditionalObjectsAreNativeFilesOnly(t *testing.T) {
	r := &dropTestRole{}
	s := NewSurface(Options{Role: r})
	releases := 0
	current, source, raw := s.PageURL(), s.PageURL(), `{"kind":"native_drag","phase":"drop"}`
	s.core = fakeCOM(&releases)
	s.core.Table[4] = fakeCOMString(&current)
	args, objects := fakeCOM(&releases), fakeCOM(&releases)
	args.Table[0] = queryFakeCOM("{06fc7ab7-c90c-4297-9389-33ca01cf6d5e}", args)
	args.Table[3] = fakeCOMString(&source)
	args.Table[4] = fakeCOMString(&raw)
	args.Table[6] = windows.NewCallback(func(_ uintptr, out **ComRef) uintptr { *out = objects; return 0 })
	var items []*ComRef
	objects.Table[3] = windows.NewCallback(func(_ uintptr, count *uint32) uintptr { *count = uint32(len(items)); return 0 })
	objects.Table[4] = windows.NewCallback(func(_, index uintptr, out **ComRef) uintptr { *out = items[index]; return 0 })
	want := []string{`C:\examples\a.txt`, `D:\examples\b.cmd`}
	for _, path := range want {
		file := fakeCOM(&releases)
		file.Table[0] = queryFakeCOM("{f2c19559-6bc1-4583-a757-90021be9afec}", file)
		file.Table[3] = fakeCOMString(&path)
		items = append(items, file)
	}
	source += "?other"
	s.receiveMessage(0, args)
	source = s.PageURL()
	current += "#other"
	s.receiveMessage(0, args)
	current = s.PageURL()
	if len(r.attached) != 0 || len(r.plain) != 0 || releases != 0 {
		t.Fatal("untrusted message reached a handler or queried attachments")
	}
	s.receiveMessage(0, args)
	if !slices.Equal(r.paths, want) || r.err != nil || !slices.Equal(r.attached, []string{raw}) || len(r.plain) != 0 || releases != 6 {
		t.Fatalf("paths=%q err=%v dispatch=%v ordinary=%v releases=%d", r.paths, r.err, r.attached, r.plain, releases)
	}
	handle := fakeCOM(&releases)
	handle.Table[0] = queryFakeCOM("{c65100ac-0de2-5551-a362-23d9bd1d0e1f}", handle)
	items[1] = handle
	s.receiveMessage(0, args)
	if len(r.paths) != 0 || r.err == nil || len(r.plain) != 0 || releases != 12 {
		t.Fatal("optional handle should reject the entire drop and release both interfaces")
	}
	items = nil
	raw = strings.Repeat("x", 129<<10)
	s.receiveMessage(0, args)
	if !slices.Equal(r.plain, []string{raw}) {
		t.Fatal("large ordinary message not routed to the configured role")
	}
	var dispatched bool
	s.SetRole(stubTestRole{})
	s.onMessage = func(string) { dispatched = true }
	s.receiveMessage(0, args)
	if dispatched {
		t.Fatal("default role accepted a message above 128 KiB")
	}
}

func TestAdditionalFilesRejectsOversizeBeforePathLookup(t *testing.T) {
	releases, lookups := 0, 0
	args, objects := fakeCOM(&releases), fakeCOM(&releases)
	args.Table[0] = queryFakeCOM(messageArgs2IID, args)
	args.Table[args2GetAdditionalObjects] = windows.NewCallback(func(_ uintptr, out **ComRef) uintptr { *out = objects; return 0 })
	count := uint32(257)
	objects.Table[objectCollectionCount] = windows.NewCallback(func(_ uintptr, out *uint32) uintptr { *out = count; return 0 })
	objects.Table[objectCollectionValueAt] = windows.NewCallback(func(_, _ uintptr, out **ComRef) uintptr {
		lookups++
		return 0x80004005
	})
	if _, err := additionalFiles(args, 2<<20); err == nil || lookups != 0 || releases != 2 {
		t.Fatalf("oversize collection: err=%v lookups=%d releases=%d", err, lookups, releases)
	}
	count = 256
	if _, err := additionalFiles(args, 2<<20); err == nil || lookups != 1 || releases != 4 {
		t.Fatalf("limit should reach first item: err=%v lookups=%d releases=%d", err, lookups, releases)
	}
}
