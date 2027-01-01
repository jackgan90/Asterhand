//go:build windows

package filedialog

import (
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/platform/wincom"
	"golang.org/x/sys/windows"
)

// ShObjIdl_core.h slots include IUnknown, IModalWindow and IFileDialog.
const (
	dialogShow           = 3
	dialogSetFileTypes   = 4
	dialogSetOptions     = 9
	dialogGetOptions     = 10
	dialogSetFileName    = 15
	dialogSetTitle       = 17
	dialogGetResult      = 20
	dialogSetDefaultExt  = 22
	dialogClose          = 23
	openDialogGetResults = 27
	shellItemGetName     = 5
	shellArrayGetCount   = 7
	shellArrayGetItemAt  = 8
	sigdnFileSysPath     = 0x80058000
	hrCancelled          = 0x800704c7 // HRESULT_FROM_WIN32(ERROR_CANCELLED)

	fosOverwritePrompt  = 0x2
	fosNoChangeDir      = 0x8
	fosPickFolders      = 0x20
	fosForceFileSystem  = 0x40
	fosAllowMultiSelect = 0x200
	fosPathMustExist    = 0x800
	fosFileMustExist    = 0x1000
	fosDontAddToRecent  = 0x02000000
)

var (
	ole32         = windows.NewLazySystemDLL("ole32.dll")
	activeDialogs sync.Map // owner HWND -> IFileDialog, used only on the owner's STA
)

func dialogError(hr uintptr) error {
	return i18n.ErrArgs("err.quickinput.picker_win_error", map[string]string{"code": fmt.Sprintf("0x%08X", uint32(hr))})
}

// Show must be called on the owner window's STA, outside any WebView2 callback.
// Cancelling the dialog returns a nil slice and a nil error.
func Show(owner uintptr, opts Options) ([]string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := ole32.NewProc("CoInitializeEx").Call(0, 2) // COINIT_APARTMENTTHREADED
	if int32(hr) < 0 {
		return nil, dialogError(hr)
	}
	defer ole32.NewProc("CoUninitialize").Call()
	dialog, err := createDialog(opts.Mode)
	if err != nil {
		return nil, err
	}
	defer wincom.Release(dialog)
	if err := configure(dialog, opts); err != nil {
		return nil, err
	}
	return showModal(owner, dialog, opts.Mode)
}

func createDialog(mode Mode) (uintptr, error) {
	clsid, _ := windows.GUIDFromString("{dc1c5a9c-e88a-4dde-a5a1-60f82a20aef7}")
	iid, _ := windows.GUIDFromString("{d57c7288-d4ad-4768-be02-9d969532d960}")
	if mode == Save {
		clsid, _ = windows.GUIDFromString("{c0b4e2f3-ba21-4773-8dba-335ec946eb8b}")
		iid, _ = windows.GUIDFromString("{84bccd23-5fde-4cdb-aea4-af64b83d78ab}")
	}
	var dialog uintptr
	hr, _, _ := ole32.NewProc("CoCreateInstance").Call(
		uintptr(unsafe.Pointer(&clsid)), 0, 1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&dialog)))
	if int32(hr) < 0 {
		return 0, dialogError(hr)
	}
	return dialog, nil
}

func configure(dialog uintptr, opts Options) error {
	var flags uint32
	if hr := wincom.Call(dialog, dialogGetOptions, uintptr(unsafe.Pointer(&flags))); int32(hr) < 0 {
		return dialogError(hr)
	}
	flags |= fosNoChangeDir | fosDontAddToRecent | fosForceFileSystem | fosPathMustExist
	switch opts.Mode {
	case Open:
		flags |= fosFileMustExist
	case OpenMultiple:
		flags |= fosFileMustExist | fosAllowMultiSelect
	case Folder:
		flags |= fosPickFolders
	case Save:
		flags |= fosOverwritePrompt
	default:
		return dialogError(0x80070057) // E_INVALIDARG
	}
	if hr := wincom.Call(dialog, dialogSetOptions, uintptr(flags)); int32(hr) < 0 {
		return dialogError(hr)
	}
	if opts.Mode != Folder && len(opts.Filters) > 0 {
		if err := setFilters(dialog, opts.Filters); err != nil {
			return err
		}
	}
	for _, field := range []struct {
		slot uintptr
		text string
	}{
		{dialogSetTitle, opts.Title},
		{dialogSetFileName, opts.FileName},
		{dialogSetDefaultExt, opts.DefaultExtension},
	} {
		if field.text == "" {
			continue
		}
		value, err := windows.UTF16PtrFromString(field.text)
		if err != nil {
			return i18n.Err("err.desktop.open_invalid_chars")
		}
		if hr := wincom.Call(dialog, field.slot, uintptr(unsafe.Pointer(value))); int32(hr) < 0 {
			return dialogError(hr)
		}
	}
	return nil
}

func setFilters(dialog uintptr, filters []Filter) error {
	type filterSpec struct{ name, pattern *uint16 } // COMDLG_FILTERSPEC
	specs := make([]filterSpec, len(filters))
	for i, filter := range filters {
		name, nameErr := windows.UTF16PtrFromString(filter.Name)
		pattern, patternErr := windows.UTF16PtrFromString(filter.Pattern)
		if nameErr != nil || patternErr != nil {
			return i18n.Err("err.desktop.open_invalid_chars")
		}
		specs[i] = filterSpec{name, pattern}
	}
	hr := wincom.Call(dialog, dialogSetFileTypes, uintptr(len(specs)), uintptr(unsafe.Pointer(&specs[0])))
	if int32(hr) < 0 {
		return dialogError(hr)
	}
	return nil
}

func showModal(owner, dialog uintptr, mode Mode) ([]string, error) {
	if _, loaded := activeDialogs.LoadOrStore(owner, dialog); loaded {
		return nil, i18n.Err("err.app.picker_busy")
	}
	defer activeDialogs.Delete(owner)
	hr := wincom.Call(dialog, dialogShow, owner)
	if uint32(hr) == hrCancelled {
		return nil, nil
	}
	if int32(hr) < 0 {
		return nil, dialogError(hr)
	}
	if mode == OpenMultiple {
		return selectedPaths(dialog)
	}
	var item uintptr
	if hr := wincom.Call(dialog, dialogGetResult, uintptr(unsafe.Pointer(&item))); int32(hr) < 0 {
		return nil, dialogError(hr)
	}
	path, err := takePath(item)
	if err != nil {
		return nil, err
	}
	return []string{path}, nil
}

// Cancel dismisses a modal dialog during shutdown. The owner STA continues
// pumping messages inside Show, so it can handle this without a second thread.
func Cancel(owner uintptr) {
	if dialog, ok := activeDialogs.Load(owner); ok {
		wincom.Call(dialog.(uintptr), dialogClose, hrCancelled)
	}
}

func selectedPaths(dialog uintptr) ([]string, error) {
	var items uintptr
	if hr := wincom.Call(dialog, openDialogGetResults, uintptr(unsafe.Pointer(&items))); int32(hr) < 0 {
		return nil, dialogError(hr)
	}
	defer wincom.Release(items)
	var count uint32
	if hr := wincom.Call(items, shellArrayGetCount, uintptr(unsafe.Pointer(&count))); int32(hr) < 0 {
		return nil, dialogError(hr)
	}
	paths := make([]string, count)
	for i := range paths {
		var item uintptr
		if hr := wincom.Call(items, shellArrayGetItemAt, uintptr(i), uintptr(unsafe.Pointer(&item))); int32(hr) < 0 {
			return nil, dialogError(hr)
		}
		path, err := takePath(item)
		if err != nil {
			return nil, err
		}
		paths[i] = path
	}
	return paths, nil
}

// takePath consumes the caller-owned IShellItem, including on failure.
func takePath(item uintptr) (string, error) {
	defer wincom.Release(item)
	var name *uint16
	if hr := wincom.Call(item, shellItemGetName, sigdnFileSysPath, uintptr(unsafe.Pointer(&name))); int32(hr) < 0 {
		return "", dialogError(hr)
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(name))
	return windows.UTF16PtrToString(name), nil
}
