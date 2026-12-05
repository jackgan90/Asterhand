//go:build windows

package harnesses

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func resolveExistingPath(abs string) (string, error) {
	openPath := strings.TrimSpace(abs)
	if len(openPath) >= 248 && len(openPath) >= 3 && openPath[1] == ':' && openPath[2] == '\\' && !strings.HasPrefix(openPath, `\\?\`) {
		openPath = `\\?\` + openPath
	}
	ptr, err := windows.UTF16PtrFromString(openPath)
	if err != nil {
		return filepath.EvalSymlinks(abs)
	}
	h, err := windows.CreateFile(ptr, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return "", os.ErrNotExist
		}
		return filepath.EvalSymlinks(abs)
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, 512)
	n, fpErr := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if fpErr == nil && n >= uint32(len(buf)) {
		buf = make([]uint16, n+1)
		n, fpErr = windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	}
	if fpErr != nil || n == 0 || n >= uint32(len(buf)) {
		return filepath.EvalSymlinks(abs)
	}
	resolved := windows.UTF16ToString(buf[:n])
	if strings.HasPrefix(resolved, `\\?\UNC\`) {
		resolved = `\\` + strings.TrimPrefix(resolved, `\\?\UNC\`)
	} else {
		resolved = strings.TrimPrefix(resolved, `\\?\`)
	}
	return filepath.Clean(resolved), nil
}
