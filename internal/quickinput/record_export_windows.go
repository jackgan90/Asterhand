//go:build windows

package quickinput

import (
	"context"
	"encoding/binary"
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

func (r recordingResult) saveAs(ctx context.Context, hwnd uintptr, locale string) string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if ctx.Err() != nil {
		return "cancel"
	}
	if hr, _, _ := oleDLL.NewProc("CoInitializeEx").Call(0, 2); int32(hr) >= 0 {
		defer oleDLL.NewProc("CoUninitialize").Call()
	}
	buf := make([]uint16, 32768)
	copy(buf, utf16.Encode([]rune(time.Now().Format("Asterhand-20060102-150405")+"."+r.format)))
	filter := utf16.Encode([]rune(strings.ToUpper(r.format) + " (*." + r.format + ")\x00*." + r.format + "\x00\x00"))
	ext, _ := windows.UTF16PtrFromString(r.format)
	title, _ := windows.UTF16PtrFromString(i18n.T(locale, "quickinput.record.saveTitle"))
	dialog := captureFileDialog{owner: hwnd, filter: &filter[0], index: 1, title: title, file: &buf[0], maxFile: uint32(len(buf)), defExt: ext,
		flags: 0x2 | 0x8 | 0x800 | 0x80000 | 0x2000000}
	dialog.size = uint32(unsafe.Sizeof(dialog))
	dll := windows.NewLazySystemDLL("comdlg32.dll")
	if ok, _, _ := dll.NewProc("GetSaveFileNameW").Call(uintptr(unsafe.Pointer(&dialog))); ok == 0 {
		if status, _, _ := dll.NewProc("CommDlgExtendedError").Call(); status == 0 {
			return "cancel"
		}
		return "write"
	}
	if r.publish(ctx, windows.UTF16ToString(buf)) != nil {
		return "write"
	}
	return ""
}

// File drop uses a double-NUL-terminated list of UTF-16 absolute paths.
// Unlike a bitmap this transfers the original animation, audio and timing.
func recordingDrop(path string) []byte {
	units := utf16.Encode([]rune(path))
	const header = 20
	data := make([]byte, header+2*(len(units)+2))
	binary.LittleEndian.PutUint32(data, header)
	binary.LittleEndian.PutUint32(data[16:], 1)
	for i, u := range units {
		binary.LittleEndian.PutUint16(data[header+2*i:], u)
	}
	return data
}

func putRecordingDrop(ctx context.Context, hwnd uintptr, path string) bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mem := clipboardMemory(recordingDrop(path))
	if mem == 0 {
		return false
	}
	defer func() {
		if mem != 0 {
			captureKernel.NewProc("GlobalFree").Call(mem)
		}
	}()
	for range 6 {
		if ctx.Err() != nil {
			return false
		}
		if ok, _, _ := uiDLL.NewProc("OpenClipboard").Call(hwnd); ok == 0 {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		defer uiDLL.NewProc("CloseClipboard").Call()
		if ok, _, _ := uiDLL.NewProc("EmptyClipboard").Call(); ok == 0 {
			return false
		}
		if ok, _, _ := uiDLL.NewProc("SetClipboardData").Call(15, mem); ok == 0 {
			return false
		}
		mem = 0
		return true
	}
	return false
}

func (r recordingResult) copyFile(ctx context.Context, hwnd uintptr, home string) string {
	root := filepath.Join(home, recordingCache)
	if !plainRecordingDirectory(root) {
		return "write"
	}
	dir, err := os.MkdirTemp(root, "copied-")
	if err != nil {
		return "write"
	}
	path := filepath.Join(dir, "Asterhand."+r.format)
	if r.copyTo(ctx, path) != nil {
		_ = os.Remove(dir)
		return "write"
	}
	if !putRecordingDrop(ctx, hwnd, path) {
		removeRecording(path)
		return "clipboard"
	}
	// The last successful copy must survive closure of the preview.
	cleanRecordingCache(root, "copied-", filepath.Base(dir))
	return ""
}

func plainRecordingDirectory(path string) bool {
	native, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(native)
	return err == nil && attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

// A killed job may leave a partial take. Only clean names made by our own
// staging code, on the next start of this node's single capture host. Never
// follow junctions, enumerate unrelated files recursively or touch user saves.
func cleanRecordingCache(root, prefix, keep string) {
	if !plainRecordingDirectory(root) {
		return
	}
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		name := entry.Name()
		if name == keep || !entry.IsDir() || !strings.HasPrefix(name, prefix) {
			continue
		}
		suffix := strings.TrimPrefix(name, prefix)
		if suffix == "" || strings.Trim(suffix, "0123456789") != "" {
			continue
		}
		dir := filepath.Join(root, name)
		if !plainRecordingDirectory(dir) {
			continue
		}
		base := "recording"
		if prefix == "copied-" {
			base = "Asterhand"
		}
		for _, ext := range []string{".mp4", ".gif"} {
			path := filepath.Join(dir, base+ext)
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
				_ = os.Remove(path)
			}
		}
		_ = os.Remove(dir)
	}
}
