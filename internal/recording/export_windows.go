//go:build windows

package recording

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

func (r Result) SaveAs(ctx context.Context, hwnd uintptr, locale string) string {
	path, outcome := webviewhost.RunSaveFileDialog(
		ctx,
		hwnd,
		time.Now().Format("Asterhand-20060102-150405")+"."+r.Format,
		strings.ToUpper(r.Format)+" (*."+r.Format+")\x00*."+r.Format+"\x00\x00",
		r.Format,
		i18n.T(locale, "quickinput.record.saveTitle"),
	)
	if outcome == webviewhost.SaveDialogCancelled {
		return "cancel"
	}
	if outcome != webviewhost.SaveDialogOK || r.Publish(ctx, path) != nil {
		return "write"
	}
	return ""
}

// DropPayload builds a CF_HDROP double-NUL-terminated UTF-16 path list.
func DropPayload(path string) []byte {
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

func PutDrop(ctx context.Context, hwnd uintptr, path string) bool {
	return webviewhost.WriteClipboardItems(ctx, hwnd, webviewhost.ClipboardItem{Format: webviewhost.CfHDrop, Data: DropPayload(path)}) == nil
}

func (r Result) CopyFile(ctx context.Context, hwnd uintptr, home string) string {
	root := filepath.Join(home, CacheDir)
	if !PlainDirectory(root) {
		return "write"
	}
	dir, err := os.MkdirTemp(root, "copied-")
	if err != nil {
		return "write"
	}
	path := filepath.Join(dir, "Asterhand."+r.Format)
	if r.CopyTo(ctx, path) != nil {
		_ = os.Remove(dir)
		return "write"
	}
	if !PutDrop(ctx, hwnd, path) {
		RemoveRecording(path)
		return "clipboard"
	}
	// The last successful copy must survive closure of the preview.
	CleanCache(root, "copied-", filepath.Base(dir))
	return ""
}

func PlainDirectory(path string) bool {
	native, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(native)
	return err == nil && attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

// CleanCache removes stale staging takes/copies without following junctions.
func CleanCache(root, prefix, keep string) {
	if !PlainDirectory(root) {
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
		if !PlainDirectory(dir) {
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
