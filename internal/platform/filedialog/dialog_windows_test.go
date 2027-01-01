//go:build windows

package filedialog

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/platform/wincom"
	"golang.org/x/sys/windows"
)

func enterSTA(t *testing.T) {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	if hr, _, _ := ole32.NewProc("CoInitializeEx").Call(0, 2); int32(hr) < 0 {
		t.Fatalf("STA: %#x", hr)
	}
	t.Cleanup(func() { ole32.NewProc("CoUninitialize").Call() })
}

// Use real IFileOpenDialog and IFileSaveDialog without displaying any UI.
func TestConfigureDialogModes(t *testing.T) {
	enterSTA(t)
	for _, tc := range []struct {
		mode             Mode
		expected, absent uint32
	}{
		{Open, fosFileMustExist, fosPickFolders | fosAllowMultiSelect},
		{OpenMultiple, fosAllowMultiSelect | fosFileMustExist, fosPickFolders},
		{Folder, fosPickFolders, fosAllowMultiSelect},
		{Save, fosOverwritePrompt, fosPickFolders | fosAllowMultiSelect},
	} {
		d, err := createDialog(tc.mode)
		if err != nil {
			t.Fatal(err)
		}
		defer wincom.Release(d)
		o := Options{Mode: tc.mode, Title: "Asterhand", Filters: []Filter{{"Script", "*.cmd;*.ps1"}, {"All", "*.*"}}}
		if tc.mode == Save {
			o.FileName, o.DefaultExtension = "sample.ps1", "ps1"
		}
		if err := configure(d, o); err != nil {
			t.Fatalf("configure mode %d: %v", tc.mode, err)
		}
		var flags uint32
		if hr := wincom.Call(d, dialogGetOptions, uintptr(unsafe.Pointer(&flags))); int32(hr) < 0 {
			t.Fatalf("get options: %#x", hr)
		}
		want := tc.expected | fosDontAddToRecent | fosNoChangeDir | fosForceFileSystem | fosPathMustExist
		if flags&want != want || flags&tc.absent != 0 {
			t.Errorf("mode %d: flags %#x, expected %#x without %#x", tc.mode, flags, want, tc.absent)
		}
	}
}

func TestModalCancellationBoundToOwner(t *testing.T) {
	const owner = 0x1234
	var seenOwner, closedWith uintptr
	var table [28]uintptr
	table[3] = windows.NewCallback(func(_ uintptr, hwnd uintptr) uintptr {
		seenOwner = hwnd
		Cancel(owner)
		return hrCancelled
	})
	table[23] = windows.NewCallback(func(_ uintptr, reason uintptr) uintptr {
		closedWith = reason
		return 0
	})
	obj := &table
	paths, err := showModal(owner, uintptr(unsafe.Pointer(&obj)), Open)
	runtime.KeepAlive(obj)
	_, stillActive := activeDialogs.Load(owner)
	if err != nil || paths != nil || seenOwner != owner || closedWith != hrCancelled || stillActive {
		t.Fatalf("cancel owner=%#x hr=%#x active=%v paths=%v err=%v", seenOwner, closedWith, stillActive, paths, err)
	}
}

// The fake dialog returns actual IShellItems. This exercises result ownership,
// SIGDN_FILESYSPATH, UTF-16 conversion, and the multi-select array slots.
func TestFileDialogPaths(t *testing.T) {
	enterSTA(t)
	paths := []string{t.TempDir(), t.TempDir()}
	iid, _ := windows.GUIDFromString("{43826d1e-e718-42ee-bc55-a1e261c37bfe}")
	create := windows.NewLazySystemDLL("shell32.dll").NewProc("SHCreateItemFromParsingName")
	itemAt := func(index uintptr, out uintptr) uintptr {
		path, _ := windows.UTF16PtrFromString(paths[index])
		hr, _, _ := create.Call(uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&iid)), out)
		return hr
	}
	var released bool
	var array [9]uintptr
	array[2] = windows.NewCallback(func(_ uintptr) uintptr { released = true; return 0 })
	array[7] = windows.NewCallback(func(_ uintptr, count *uint32) uintptr { *count = uint32(len(paths)); return 0 })
	array[8] = windows.NewCallback(func(_, index, out uintptr) uintptr { return itemAt(index, out) })
	items := &array
	var dialog [28]uintptr
	dialog[3] = windows.NewCallback(func(_, _ uintptr) uintptr { return 0 })
	dialog[20] = windows.NewCallback(func(_, out uintptr) uintptr { return itemAt(0, out) })
	dialog[27] = windows.NewCallback(func(_ uintptr, out *uintptr) uintptr {
		*out = uintptr(unsafe.Pointer(&items))
		return 0
	})
	d := &dialog
	for _, mode := range []Mode{Open, Folder, Save, OpenMultiple} {
		selected, err := showModal(1, uintptr(unsafe.Pointer(&d)), mode)
		if err != nil {
			t.Fatal(err)
		}
		want := paths[:1]
		if mode == OpenMultiple {
			want = paths
		}
		if len(selected) != len(want) {
			t.Fatalf("mode %d: got %q, want %q", mode, selected, want)
		}
		for i, path := range want {
			expected, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.Stat(selected[i])
			if err != nil || !filepath.IsAbs(selected[i]) || !os.SameFile(got, expected) {
				t.Fatalf("mode %d item %d: got %q, want %q, err=%v", mode, i, selected[i], path, err)
			}
		}
	}
	if !released {
		t.Fatal("IShellItemArray not released")
	}
}
