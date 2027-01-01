//go:build windows

package winfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

const maxFinalPathUTF16 = 32768

// PathIdentity maps junctions and DOS aliases to the same case-insensitive
// name for process and window identifiers. It is not an authorization check.
func PathIdentity(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := ResolveExistingPath(abs)
	if IsNotExist(err) {
		real = abs
	} else if err != nil {
		return "", err
	}
	return strings.ToLower(ExpandShortPath(real)), nil
}

// ExpandShortPath expands existing DOS aliases on a local drive without
// replacing junctions by their targets. Keep missing suffixes verbatim.
// This is a spelling adjustment, never proof of identity or authorization.
func ExpandShortPath(path string) string {
	if !strings.Contains(path, "~") || !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 {
		return path
	}
	path = filepath.FromSlash(path)
	for end := len(path); end > 3; {
		prefix := path[:end]
		if !strings.Contains(prefix, "~") {
			break
		}
		p, err := windows.UTF16PtrFromString(ToExtendedPath(prefix))
		if err != nil {
			break
		}
		buf := make([]uint16, windows.MAX_PATH)
		n, err := windows.GetLongPathName(p, &buf[0], uint32(len(buf)))
		if err == nil && n >= uint32(len(buf)) && n < maxFinalPathUTF16 {
			buf = make([]uint16, n+1)
			n, err = windows.GetLongPathName(p, &buf[0], uint32(len(buf)))
		}
		if err == nil && n > 0 && n < uint32(len(buf)) {
			return StripExtendedPrefix(windows.UTF16ToString(buf[:n])) + path[end:]
		}
		if !IsNotExist(err) {
			break
		}
		end = strings.LastIndexByte(prefix, '\\')
	}
	return path
}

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
