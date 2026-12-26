//go:build windows

package logwindow

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func TestLogProfileCleanupIsScopedAndRequiresConfirmedExit(t *testing.T) {
	home, session, id := t.TempDir(), model.ID(), model.ID()
	for _, state := range []string{"released", "creation_pending", "exit_unobserved"} {
		role := &logSurface{id: id, session: session}
		s := webviewhost.NewSurface(webviewhost.Options{Home: home, Role: role})
		profile := role.logProfileDirectory(s)
		if err := os.MkdirAll(profile, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(profile, "cache"), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		sibling := filepath.Join(filepath.Dir(profile), model.ID())
		if err := os.MkdirAll(sibling, 0700); err != nil {
			t.Fatal(err)
		}
		progress := make(chan hostipc.Message, 1)
		role.send = func(m hostipc.Message) error { progress <- m; return nil }
		if state == "creation_pending" {
			s.SetLifecycleState(true, nil, false)
		} else {
			s.SetLifecycleState(false, &webviewhost.ComRef{}, state == "released")
		}
		role.cleanupLogProfile(s)
		_, err := os.Stat(profile)
		if state != "released" {
			if err != nil || s.CloseError() == nil {
				t.Fatal("unconfirmed browser profile removed", err)
			}
			select {
			case m := <-progress:
				if m.LogEvent.Stage != "profile_cleanup_failed" || !m.LogEvent.Valid() {
					t.Fatal(m)
				}
			default:
				t.Fatal("no cleanup diagnostic")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal("released profile retained", err)
		}
		if _, err := os.Stat(sibling); err != nil {
			t.Fatal("sibling generation removed", err)
		}
	}
}
