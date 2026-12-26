//go:build windows

package webviewhost

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// CheckRuntimePolicy verifies that no Windows WebView2 policy overrides
// AdditionalBrowserArguments, UserDataFolder, or BrowserExecutableFolder for
// the host executable or wildcard.
func CheckRuntimePolicy() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
			for _, option := range []string{"AdditionalBrowserArguments", "UserDataFolder", "BrowserExecutableFolder"} {
				key, err := registry.OpenKey(root, `Software\Policies\Microsoft\Edge\WebView2\`+option, registry.QUERY_VALUE|view)
				if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
					continue
				}
				if err != nil {
					return runtimeOverrideError()
				}
				err = checkPolicyValues(key, []string{filepath.Base(executable), "*"})
				key.Close()
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func checkPolicyValues(key registry.Key, names []string) error {
	for _, name := range names {
		value, _, err := key.GetStringValue(name)
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			continue
		}
		if err != nil || value != "" {
			return runtimeOverrideError()
		}
	}
	return nil
}

func runtimeOverrideError() error {
	return &Error{
		Code:   "runtime_override",
		Key:    "err.quickinput.runtime_override",
		Detail: i18n.T(i18n.Effective(), "err.quickinput.runtime_override"),
	}
}
