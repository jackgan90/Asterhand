//go:build windows

package logwindow

import (
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func (l *logSurface) logProfileDirectory(s *webviewhost.Surface) string {
	session := l.session
	if session == "" {
		session = s.Epoch()
	}
	return filepath.Join(s.Home(), "command-log-profiles", session, l.id, s.Epoch())
}

// Run after native/COM disposal, before done closes. This is the retiring UI
// thread, never the host IPC loop. Keep profiles whose browser exit is unknown;
// the parent can remove the session after confirming the entire Job has exited.
func (l *logSurface) cleanupLogProfile(s *webviewhost.Surface) {
	if s.CloseError() == nil {
		if s.CreationPending() {
			s.SetCloseError(i18n.Err("err.quickinput.create_unfinished"))
		} else if s.Environment() != nil && !s.BrowserExited() {
			s.SetCloseError(i18n.Err("err.quickinput.browser_cleaning"))
		}
	}
	err := s.CloseError()
	if err == nil {
		err = os.RemoveAll(l.logProfileDirectory(s))
	}
	if err != nil {
		l.logProgress("profile_cleanup_failed", logFailureCode(err, l.id))
	}
}
