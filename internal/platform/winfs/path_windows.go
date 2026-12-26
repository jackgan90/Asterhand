//go:build windows

package winfs

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

const maxFinalPathUTF16 = 32768

// IsNotExist reports whether err represents a missing file or directory across
// Go os/syscall and Win32 error types.
func IsNotExist(err error) bool {
	if err == nil {
		return false
	}
	return os.IsNotExist(err) ||
		errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.ENOENT) ||
		errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

// FinalPathByHandle returns the canonical normalized path for an open handle,
// stripping \\?\ and converting \\?\UNC\ to \\.
func FinalPathByHandle(h windows.Handle) (string, error) {
	const fileNameNormalized = uint32(0)
	var stack [windows.MAX_PATH]uint16
	n, err := windows.GetFinalPathNameByHandle(h, &stack[0], uint32(len(stack)), fileNameNormalized)
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", os.ErrInvalid
	}
	if n < uint32(len(stack)) {
		return filepath.Clean(StripExtendedPrefix(windows.UTF16ToString(stack[:n]))), nil
	}
	if n >= maxFinalPathUTF16 {
		return "", ErrPathTooLong
	}
	buf := make([]uint16, n+1)
	written, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized)
	if err != nil {
		return "", err
	}
	if written == 0 {
		return "", os.ErrInvalid
	}
	if written >= maxFinalPathUTF16 {
		return "", ErrPathTooLong
	}
	if written >= uint32(len(buf)) {
		return "", os.ErrInvalid
	}
	return filepath.Clean(StripExtendedPrefix(windows.UTF16ToString(buf[:written]))), nil
}

// ResolveExistingPath resolves an existing file or directory path through
// symlinks, directory junctions, and 8.3 short names using an open handle and
// GetFinalPathNameByHandle. Paths reaching LongPathThreshold automatically use
// an extended-length prefix.
func ResolveExistingPath(path string) (string, error) {
	openPath := ToExtendedPath(StripExtendedPrefix(path))
	ptr, err := windows.UTF16PtrFromString(openPath)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(
		ptr,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	return FinalPathByHandle(h)
}
