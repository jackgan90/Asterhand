//go:build windows

package launch

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// Native shortcuts must round-trip even when WScript's ANSI encoding cannot
// represent the desktop, installation root or Startup folder.
func TestUnicodeShortcutPaths(t *testing.T) {
	desktop := newShortcutFixture(t, "星伴")
	startup := newAutoStartFixture(t, "星伴")
	for _, tc := range []struct {
		name, dir, launcher, args string
		set                       func(bool) (bool, error)
	}{
		{"desktop", desktop.desktopDir, desktop.launcher, "", func(enable bool) (bool, error) {
			st, err := desktop.manager.Set(t.Context(), ShortcutChange{Operation: "unicode-desktop-" + strconv.FormatBool(enable), Enabled: enable})
			return st.Enabled, err
		}},
		{"startup", startup.startupDir, startup.launcher, autoStartArguments, func(enable bool) (bool, error) {
			st, err := startup.manager.Set(t.Context(), AutoStartChange{Operation: "unicode-startup-" + strconv.FormatBool(enable), Enabled: enable})
			return st.Enabled, err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if enabled, err := tc.set(true); err != nil || !enabled {
				t.Fatalf("enable: %v, %v", enabled, err)
			}
			path := filepath.Join(tc.dir, shortcutFileName)
			target, args, err := readShellLink(path)
			if err != nil || !samePath(target, tc.launcher) || args != tc.args {
				t.Fatalf("read %q: target=%q args=%q err=%v", path, target, args, err)
			}
			if enabled, err := tc.set(false); err != nil || enabled {
				t.Fatalf("disable: %v, %v", enabled, err)
			}
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected shortcut removal, got %v", err)
			}
		})
	}
}
