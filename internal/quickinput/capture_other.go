//go:build !windows

package quickinput

import (
	"os"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

func openRecordingSource(string, string, string) (*os.File, int64, error) {
	return nil, 0, i18n.Err("quickinput.capture.native.unavailable")
}

func launchCaptureHost() (hostProcess, error) {
	return nil, i18n.Err("quickinput.capture.native.unavailable")
}
func reportCaptureError(string) {}
