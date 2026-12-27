//go:build !windows

package winfs

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// ExpandShortPath is a no-op on platforms without Windows DOS aliases.
func ExpandShortPath(path string) string { return path }

// IsNotExist reports whether err represents a missing file or directory.
func IsNotExist(err error) bool {
	if err == nil {
		return false
	}
	return os.IsNotExist(err) || errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT)
}

// ResolveExistingPath resolves an existing path through symlinks.
func ResolveExistingPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
