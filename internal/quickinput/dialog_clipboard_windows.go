//go:build windows

package quickinput

import (
	"context"
	"errors"
	"runtime"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var comdlgDLL = windows.NewLazySystemDLL("comdlg32.dll")

// openFileNameW matches the Win32 OPENFILENAMEW ABI including the Vista suffix.
type openFileNameW struct {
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

type saveDialogOutcome int

const (
	saveDialogOK saveDialogOutcome = iota
	saveDialogCancelled
	saveDialogFailed
)

func runSaveFileDialog(ctx context.Context, hwnd uintptr, defaultName, filterSpec, defaultExt, title string) (string, saveDialogOutcome) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if ctx.Err() != nil {
		return "", saveDialogCancelled
	}
	if hr, _, _ := oleDLL.NewProc("CoInitializeEx").Call(0, 2); int32(hr) >= 0 {
		defer oleDLL.NewProc("CoUninitialize").Call()
	}
	buf := make([]uint16, 32768)
	copy(buf, utf16.Encode([]rune(defaultName)))
	filter := utf16.Encode([]rune(filterSpec))
	ext, _ := windows.UTF16PtrFromString(defaultExt)
	titlePtr, _ := windows.UTF16PtrFromString(title)
	dialog := openFileNameW{
		Owner:            hwnd,
		Filter:           &filter[0],
		FilterIndex:      1,
		Title:            titlePtr,
		File:             &buf[0],
		MaxFile:          uint32(len(buf)),
		DefaultExtension: ext,
		Flags:            ofnOverwritePrompt | ofnNoChangeDir | ofnPathMustExist | ofnExplorer | ofnDontAddToRecent,
	}
	dialog.Size = uint32(unsafe.Sizeof(dialog))
	ok, _, _ := comdlgDLL.NewProc("GetSaveFileNameW").Call(uintptr(unsafe.Pointer(&dialog)))
	runtime.KeepAlive(filter)
	runtime.KeepAlive(buf)
	runtime.KeepAlive(ext)
	runtime.KeepAlive(titlePtr)
	if ok == 0 {
		if status, _, _ := comdlgDLL.NewProc("CommDlgExtendedError").Call(); status == 0 {
			return "", saveDialogCancelled
		}
		return "", saveDialogFailed
	}
	return windows.UTF16ToString(buf), saveDialogOK
}

type clipboardItem struct {
	format uintptr
	data   []byte
}

var (
	errClipboardCancelled = errors.New("clipboard cancelled")
	errClipboardPartial   = errors.New("clipboard partial write")
)

func clipboardMemory(data []byte) uintptr {
	if len(data) == 0 {
		return 0
	}
	memory, _, _ := captureKernel.NewProc("GlobalAlloc").Call(gmemMoveable, uintptr(len(data)))
	if memory == 0 {
		return 0
	}
	ptr, _, _ := captureKernel.NewProc("GlobalLock").Call(memory)
	if ptr == 0 {
		captureKernel.NewProc("GlobalFree").Call(memory)
		return 0
	}
	captureCopy.Call(ptr, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
	runtime.KeepAlive(data)
	captureKernel.NewProc("GlobalUnlock").Call(memory)
	return memory
}

// writeClipboardItems atomically replaces the Windows clipboard with one or more
// formats, retrying OpenClipboard up to 6 times (25ms apart) to absorb transient
// clipboard contention from other desktop apps.
func writeClipboardItems(ctx context.Context, hwnd uintptr, items ...clipboardItem) error {
	if len(items) == 0 {
		return errors.New("clipboard payload empty")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	handles := make([]uintptr, len(items))
	defer func() {
		for _, h := range handles {
			if h != 0 {
				captureKernel.NewProc("GlobalFree").Call(h)
			}
		}
	}()
	for i, item := range items {
		h := clipboardMemory(item.data)
		if h == 0 {
			return errors.New("clipboard allocation failed")
		}
		handles[i] = h
	}

	for range 6 {
		if ctx != nil && ctx.Err() != nil {
			return errClipboardCancelled
		}
		if ok, _, _ := uiDLL.NewProc("OpenClipboard").Call(hwnd); ok == 0 {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		defer uiDLL.NewProc("CloseClipboard").Call()
		if ok, _, _ := uiDLL.NewProc("EmptyClipboard").Call(); ok == 0 {
			return errors.New("clipboard clear failed")
		}
		for i, item := range items {
			if ok, _, _ := uiDLL.NewProc("SetClipboardData").Call(item.format, handles[i]); ok == 0 {
				if i > 0 {
					return errClipboardPartial
				}
				return errors.New("clipboard set failed")
			}
			handles[i] = 0 // Ownership transferred to Windows.
		}
		return nil
	}
	return errors.New("clipboard busy")
}
