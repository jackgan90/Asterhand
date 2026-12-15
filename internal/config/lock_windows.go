//go:build windows

package config

import (
	"errors"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
)

func Lock(home string) (func(), error) {
	path, err := windows.UTF16PtrFromString(filepath.Join(home, "service.lock"))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, i18n.Wrap("err.config.service_locked", nil, err)
	}
	return func() { windows.CloseHandle(h) }, nil
}

func IsLockBusy(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
