//go:build windows

package quickinput

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
)

func clipboardMemory(data []byte) uintptr {
	if len(data) == 0 {
		return 0
	}
	memory, _, _ := captureKernel.NewProc("GlobalAlloc").Call(2, uintptr(len(data)))
	if memory == 0 {
		return 0
	}
	ptr, _, _ := captureKernel.NewProc("GlobalLock").Call(memory)
	if ptr == 0 {
		captureKernel.NewProc("GlobalFree").Call(memory)
		return 0
	}
	captureCopy.Call(ptr, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
	captureKernel.NewProc("GlobalUnlock").Call(memory)
	return memory
}

func copyCapture(ctx context.Context, hwnd uintptr, data, dib []byte) string {
	const failure = "quickinput.capture.native.clipboard"
	if dib == nil {
		dib = pngDIB(data)
	}
	if len(dib) == 0 || hwnd == 0 {
		return failure
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name, _ := windows.UTF16PtrFromString("PNG")
	format, _, _ := uiDLL.NewProc("RegisterClipboardFormatW").Call(uintptr(unsafe.Pointer(name)))
	if format == 0 {
		return failure
	}
	buffers := [2]uintptr{clipboardMemory(data), clipboardMemory(dib)}
	defer func() {
		for _, h := range buffers {
			if h != 0 {
				captureKernel.NewProc("GlobalFree").Call(h)
			}
		}
	}()
	if buffers[0] == 0 || buffers[1] == 0 {
		return failure
	}
	for attempt := 0; attempt < 6; attempt++ {
		if ctx.Err() != nil {
			return "cancel"
		}
		if ok, _, _ := uiDLL.NewProc("OpenClipboard").Call(hwnd); ok == 0 {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		defer uiDLL.NewProc("CloseClipboard").Call()
		if ok, _, _ := uiDLL.NewProc("EmptyClipboard").Call(); ok == 0 {
			return failure
		}
		for i, id := range []uintptr{format, 8} { // CF_DIB
			if ok, _, _ := uiDLL.NewProc("SetClipboardData").Call(id, buffers[i]); ok == 0 {
				if i == 1 {
					return "quickinput.capture.native.partial"
				}
				return failure
			}
			buffers[i] = 0 // Ownership transferred to Windows.
		}
		return ""
	}
	return failure
}

// OPENFILENAMEW including the Vista suffix.
type captureFileDialog struct {
	size                           uint32
	owner, instance                uintptr
	filter, custom                 *uint16
	maxCustom, index               uint32
	file                           *uint16
	maxFile                        uint32
	fileTitle                      *uint16
	maxTitle                       uint32
	dir, title                     *uint16
	flags                          uint32
	offset, extension              uint16
	defExt                         *uint16
	data, hook, template, reserved uintptr
	reserved2, flagsEx             uint32
}

func saveCapture(ctx context.Context, hwnd uintptr, locale string, data []byte) string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if ctx.Err() != nil {
		return "cancel"
	}
	if hr, _, _ := oleDLL.NewProc("CoInitializeEx").Call(0, 2); int32(hr) >= 0 {
		defer oleDLL.NewProc("CoUninitialize").Call()
	}
	buf := make([]uint16, 32768)
	copy(buf, utf16.Encode([]rune(time.Now().Format("Asterhand-20060102-150405.png"))))
	filter := utf16.Encode([]rune("PNG (*.png)\x00*.png\x00\x00"))
	ext, _ := windows.UTF16PtrFromString("png")
	title, _ := windows.UTF16PtrFromString(i18n.T(locale, "quickinput.capture.native.save"))
	dialog := captureFileDialog{owner: hwnd, filter: &filter[0], index: 1, title: title, file: &buf[0], maxFile: uint32(len(buf)), defExt: ext,
		flags: 0x2 | 0x8 | 0x800 | 0x80000 | 0x2000000} // Overwrite prompt, no chdir, path exists, Explorer, no recent files.
	dialog.size = uint32(unsafe.Sizeof(dialog))
	dll := windows.NewLazySystemDLL("comdlg32.dll")
	if ok, _, _ := dll.NewProc("GetSaveFileNameW").Call(uintptr(unsafe.Pointer(&dialog))); ok == 0 {
		if status, _, _ := dll.NewProc("CommDlgExtendedError").Call(); status == 0 {
			return "cancel"
		}
		return "quickinput.capture.native.save_failed"
	}
	path := windows.UTF16ToString(buf)
	if !strings.EqualFold(filepath.Ext(path), ".png") {
		return "quickinput.capture.native.save_failed"
	}
	if err := publishCapture(ctx, path, data); err != nil {
		return "quickinput.capture.native.save_failed"
	}
	return ""
}

func publishCapture(ctx context.Context, path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".asterhand-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return os.Rename(file.Name(), path)
}
