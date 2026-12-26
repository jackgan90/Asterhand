//go:build windows

package webviewhost

import (
	"context"
	"errors"
	"runtime"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var rtlMoveMemory = Kernel32DLL.NewProc("RtlMoveMemory")

// OpenFileNameW matches the Win32 OPENFILENAMEW ABI including the Vista suffix.
type OpenFileNameW struct {
	Size                                     uint32
	Owner, Instance                          uintptr
	Filter, CustomFilter                     *uint16
	MaxCustomFilter, FilterIndex             uint32
	File                                     *uint16
	MaxFile                                  uint32
	FileTitle                                *uint16
	MaxFileTitle                             uint32
	InitialDirectory, Title                  *uint16
	Flags                                    uint32
	FileOffset, FileExtension                uint16
	DefaultExtension                         *uint16
	CustomData, Hook, TemplateName, Reserved uintptr
	ReservedWord, FlagsEx                    uint32
}

type SaveDialogOutcome int

const (
	SaveDialogOK SaveDialogOutcome = iota
	SaveDialogCancelled
	SaveDialogFailed
)

// RunSaveFileDialog displays a Win32 Save As dialog on an STA thread.
func RunSaveFileDialog(ctx context.Context, hwnd uintptr, defaultName, filterSpec, defaultExt, title string) (string, SaveDialogOutcome) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if ctx.Err() != nil {
		return "", SaveDialogCancelled
	}
	if hr, _, _ := Ole32DLL.NewProc("CoInitializeEx").Call(0, 2); int32(hr) >= 0 {
		defer Ole32DLL.NewProc("CoUninitialize").Call()
	}
	buf := make([]uint16, 32768)
	copy(buf, utf16.Encode([]rune(defaultName)))
	filter := utf16.Encode([]rune(filterSpec))
	ext, _ := windows.UTF16PtrFromString(defaultExt)
	titlePtr, _ := windows.UTF16PtrFromString(title)
	dialog := OpenFileNameW{
		Owner:            hwnd,
		Filter:           &filter[0],
		FilterIndex:      1,
		Title:            titlePtr,
		File:             &buf[0],
		MaxFile:          uint32(len(buf)),
		DefaultExtension: ext,
		Flags:            OfnOverwritePrompt | OfnNoChangeDir | OfnPathMustExist | OfnExplorer | OfnDontAddToRecent,
	}
	dialog.Size = uint32(unsafe.Sizeof(dialog))
	ok, _, _ := Comdlg32DLL.NewProc("GetSaveFileNameW").Call(uintptr(unsafe.Pointer(&dialog)))
	runtime.KeepAlive(filter)
	runtime.KeepAlive(buf)
	runtime.KeepAlive(ext)
	runtime.KeepAlive(titlePtr)
	if ok == 0 {
		if status, _, _ := Comdlg32DLL.NewProc("CommDlgExtendedError").Call(); status == 0 {
			return "", SaveDialogCancelled
		}
		return "", SaveDialogFailed
	}
	return windows.UTF16ToString(buf), SaveDialogOK
}

type ClipboardItem struct {
	Format uintptr
	Data   []byte
}

var (
	ErrClipboardCancelled = errors.New("clipboard cancelled")
	ErrClipboardPartial   = errors.New("clipboard partial write")
)

func clipboardMemory(data []byte) uintptr {
	if len(data) == 0 {
		return 0
	}
	memory, _, _ := Kernel32DLL.NewProc("GlobalAlloc").Call(GmemMoveable, uintptr(len(data)))
	if memory == 0 {
		return 0
	}
	ptr, _, _ := Kernel32DLL.NewProc("GlobalLock").Call(memory)
	if ptr == 0 {
		Kernel32DLL.NewProc("GlobalFree").Call(memory)
		return 0
	}
	rtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
	runtime.KeepAlive(data)
	Kernel32DLL.NewProc("GlobalUnlock").Call(memory)
	return memory
}

// WriteClipboardItems atomically replaces the Windows clipboard with one or more
// formats, retrying OpenClipboard up to 6 times (25ms apart) to absorb transient
// clipboard contention from other desktop apps.
func WriteClipboardItems(ctx context.Context, hwnd uintptr, items ...ClipboardItem) error {
	if len(items) == 0 {
		return errors.New("clipboard payload empty")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	handles := make([]uintptr, len(items))
	defer func() {
		for _, h := range handles {
			if h != 0 {
				Kernel32DLL.NewProc("GlobalFree").Call(h)
			}
		}
	}()
	for i, item := range items {
		h := clipboardMemory(item.Data)
		if h == 0 {
			return errors.New("clipboard allocation failed")
		}
		handles[i] = h
	}

	for range 6 {
		if ctx != nil && ctx.Err() != nil {
			return ErrClipboardCancelled
		}
		if ok, _, _ := User32DLL.NewProc("OpenClipboard").Call(hwnd); ok == 0 {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		defer User32DLL.NewProc("CloseClipboard").Call()
		if ok, _, _ := User32DLL.NewProc("EmptyClipboard").Call(); ok == 0 {
			return errors.New("clipboard clear failed")
		}
		for i, item := range items {
			if ok, _, _ := User32DLL.NewProc("SetClipboardData").Call(item.Format, handles[i]); ok == 0 {
				if i > 0 {
					return ErrClipboardPartial
				}
				return errors.New("clipboard set failed")
			}
			handles[i] = 0 // Ownership transferred to Windows.
		}
		return nil
	}
	return errors.New("clipboard busy")
}
