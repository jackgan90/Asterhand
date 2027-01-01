package launch

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

func TestLaunchWindowFlags(t *testing.T) {
	for _, tc := range []struct {
		open     bool
		args     string
		mode     WindowMode
		conflict bool
	}{
		{false, "", Silent, false},
		{true, "", ManagementWindow, false},
		{true, "--no-browser", Silent, false},
		{true, "--no-window", Silent, false},
		{true, "--no-browser --no-window", Silent, false},
		{true, "--browser", BrowserWindow, false},
		{false, "--browser", BrowserWindow, false},
		{true, "--no-window --browser", Silent, true},
		{false, "--browser --no-browser", Silent, true},
	} {
		flags := flag.NewFlagSet("launcher", flag.ContinueOnError)
		var window WindowFlags
		window.Register(flags)
		if err := flags.Parse(strings.Fields(tc.args)); err != nil {
			t.Fatal(err)
		}
		got, err := window.Mode(tc.open)
		if got != tc.mode || (err != nil) != tc.conflict {
			t.Errorf("open=%t args=%q: mode=%v err=%v", tc.open, tc.args, got, err)
		}
	}
}

func TestLaunchBrowserOnlyOnExplicitRequestAndNeverLogsCredentials(t *testing.T) {
	path, install := installationFixture(t)
	server, record := statusFixture(t, install.Data, healthy)
	writeJSON(t, filepath.Join(install.Data, "runtime.json"), record)
	r := defaultRunner()
	calls := 0
	r.browser = func(url string) error {
		calls++
		if url != server.URL+"/#login="+testToken {
			t.Fatal("unexpected login URL")
		}
		return errors.New(url)
	}
	r.activate = func(string, activation.Target) error { return activation.ErrUnavailable }
	err := r.run(path, ManagementWindow)
	if key, _, _ := i18n.ErrorDetails(err); key != "err.management.unavailable" || calls != 0 {
		t.Fatal("failed activation fell back to browser", calls, key)
	}
	err = r.run(path, BrowserWindow)
	if err == nil || calls != 1 || strings.Contains(err.Error(), testToken) {
		t.Fatal("browser failure was not sanitized")
	}
	dir := LogError(path, err)
	log, readErr := os.ReadFile(filepath.Join(dir, "launcher.log"))
	if readErr != nil || len(log) == 0 || strings.Contains(string(log), testToken) {
		t.Fatal("browser failure diagnostic missing or disclosed credentials", readErr)
	}
}

func TestLaunchHeadlessKeepsExplicitBrowserOnly(t *testing.T) {
	path, install := installationFixture(t)
	server, record := statusFixture(t, install.Data, healthy)
	record.Headless = true
	writeJSON(t, filepath.Join(install.Data, "runtime.json"), record)
	r := defaultRunner()
	r.activate = func(string, activation.Target) error { t.Fatal("activated a headless node"); return nil }
	opened := 0
	r.browser = func(url string) error {
		if url != server.URL+"/#login="+testToken {
			t.Fatal("incorrect browser target")
		}
		opened++
		return nil
	}
	if err := r.run(path, Silent); err != nil {
		t.Fatal(err)
	}
	if err := r.run(path, ManagementWindow); err == nil {
		t.Fatal("headless node accepted management")
	}
	if err := r.run(path, BrowserWindow); err != nil || opened != 1 {
		t.Fatal("explicit browser unavailable", opened, err)
	}
}
