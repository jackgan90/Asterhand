//go:build !windows

package inputhost

import "github.com/jackgan90/Asterhand/internal/i18n"

// Run is the dedicated Windows GUI host entrypoint; unsupported on non-Windows.
func Run([]string) error {
	return i18n.Err("err.quickinput.host_platform_unsupported")
}
