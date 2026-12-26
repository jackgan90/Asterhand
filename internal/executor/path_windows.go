//go:build windows

package executor

import (
	"errors"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

func resolveExistingPath(path string) (string, error) {
	resolved, err := winfs.ResolveExistingPath(path)
	if errors.Is(err, winfs.ErrPathTooLong) {
		return "", i18n.Err("err.executor.path_too_long")
	}
	return resolved, err
}
