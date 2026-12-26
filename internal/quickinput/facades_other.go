//go:build !windows

package quickinput

import (
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/logwindow"
	"github.com/jackgan90/Asterhand/internal/notifications"
)

// NewLogWindowHost returns a platform stub on non-Windows hosts.
func NewLogWindowHost(home string, call CommandHandler) LogWindowHost {
	return logwindow.NewHost(home, logwindow.CommandHandler(call), func() (logwindow.Process, error) {
		return nil, i18n.Err("err.localcmd.log_window_failed")
	})
}

// NewNotificationPresenter returns nil on non-Windows hosts.
func NewNotificationPresenter(string) notifications.Presenter { return nil }

func launchCaptureHost() (hostProcess, error) {
	return nil, i18n.Err("quickinput.capture.native.unavailable")
}
