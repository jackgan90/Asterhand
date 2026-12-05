//go:build !windows

package harnesses

import "path/filepath"

func resolveExistingPath(abs string) (string, error) {
	return filepath.EvalSymlinks(abs)
}
