//go:build windows

package harnesses

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

func resolveExistingPath(abs string) (string, error) {
	resolved, err := winfs.ResolveExistingPath(strings.TrimSpace(abs))
	if err == nil {
		return filepath.Clean(resolved), nil
	}
	if winfs.IsNotExist(err) {
		return "", os.ErrNotExist
	}
	return filepath.EvalSymlinks(abs)
}
