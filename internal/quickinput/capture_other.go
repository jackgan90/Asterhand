//go:build !windows

package quickinput

import "github.com/jackgan90/Asterhand/internal/i18n"

func launchCaptureHost() (hostProcess, error) {
	return nil, i18n.Err("quickinput.capture.native.unavailable")
}
func reportCaptureError(string) {}
