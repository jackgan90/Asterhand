//go:build windows

package quickinput

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
)

func copyCapture(ctx context.Context, hwnd uintptr, data, dib []byte) string {
	const failure = "quickinput.capture.native.clipboard"
	if dib == nil {
		dib = pngDIB(data)
	}
	if len(dib) == 0 || hwnd == 0 {
		return failure
	}
	name, _ := windows.UTF16PtrFromString("PNG")
	format, _, _ := uiDLL.NewProc("RegisterClipboardFormatW").Call(uintptr(unsafe.Pointer(name)))
	if format == 0 {
		return failure
	}
	err := writeClipboardItems(ctx, hwnd,
		clipboardItem{format: format, data: data},
		clipboardItem{format: cfDIB, data: dib},
	)
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errClipboardCancelled):
		return "cancel"
	case errors.Is(err, errClipboardPartial):
		return "quickinput.capture.native.partial"
	default:
		return failure
	}
}

func saveCapture(ctx context.Context, hwnd uintptr, locale string, data []byte) string {
	path, outcome := runSaveFileDialog(
		ctx,
		hwnd,
		time.Now().Format("Asterhand-20060102-150405.png"),
		"PNG (*.png)\x00*.png\x00\x00",
		"png",
		i18n.T(locale, "quickinput.capture.native.save"),
	)
	if outcome == saveDialogCancelled {
		return "cancel"
	}
	if outcome != saveDialogOK || !strings.EqualFold(filepath.Ext(path), ".png") {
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
