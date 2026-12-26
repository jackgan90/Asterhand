//go:build windows

package quickinput

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
)

func (r recordingResult) saveAs(ctx context.Context, hwnd uintptr, locale string) string {
	path, outcome := runSaveFileDialog(
		ctx,
		hwnd,
		time.Now().Format("Asterhand-20060102-150405")+"."+r.format,
		strings.ToUpper(r.format)+" (*."+r.format+")\x00*."+r.format+"\x00\x00",
		r.format,
		i18n.T(locale, "quickinput.record.saveTitle"),
	)
	if outcome == saveDialogCancelled {
		return "cancel"
	}
	if outcome != saveDialogOK || r.publish(ctx, path) != nil {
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
	return writeClipboardItems(ctx, hwnd, clipboardItem{format: cfHDrop, data: recordingDrop(path)}) == nil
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
