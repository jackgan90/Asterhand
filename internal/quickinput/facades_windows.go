//go:build windows

package quickinput

import (
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/logwindow"
	"github.com/jackgan90/Asterhand/internal/noticehost"
	"github.com/jackgan90/Asterhand/internal/notifications"
)

// NativeFactory creates a SurfaceFactory backed by the isolated Windows input host.
func NativeFactory(c *Controller) SurfaceFactory {
	return nativeFactory(c, launchWindowsHost)
}

func nativeFactory(c *Controller, launch hostLauncher) SurfaceFactory {
	return func() (Surface, error) {
		c.mu.Lock()
		generation := c.surfaceGeneration
		c.mu.Unlock()
		s, err := startRemoteSurface(c.home, c.Status().Desired.Theme, &c.draft, launch, func(err error) { c.failedGeneration(generation, err) }, c.Status().RecoveryNotice != "")
		if s == nil {
			// A typed nil Surface would make ReadySurface retain a nonexistent
			// host for cleanup, preventing a tray retry after a launch failure.
			return nil, err
		}
		if err == nil {
			s.mu.Lock()
			s.onCapture = c.receiveCapture
			s.chat = c.chat
			s.commands = c.commands
			s.mu.Unlock()
			c.mu.Lock()
			handler := c.liveEditors
			c.status.RuntimeVersion = s.runtime
			c.mu.Unlock()
			s.serveEditors(handler)
		}
		return s, err
	}
}

// NewLogWindowHost constructs a supervised Windows command log window host.
func NewLogWindowHost(home string, call CommandHandler) LogWindowHost {
	return logwindow.NewHost(home, logwindow.CommandHandler(call), func() (logwindow.Process, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		return launchWindowsHostMode(filepath.Dir(exe), true)
	})
}

// NewNotificationPresenter constructs a supervised Windows desktop notification host.
func NewNotificationPresenter(home string) notifications.Presenter {
	return noticehost.NewHost(home, func() (noticehost.Process, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		return launchWindowsHostKind(filepath.Dir(exe), "--notification-host")
	})
}

func launchCaptureHost() (hostProcess, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return launchWindowsHostKind(filepath.Dir(exe), "--capture-host")
}
