//go:build windows

package launch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	"golang.org/x/sys/windows"
)

type shortcutFixture struct {
	installRoot string
	homeDir     string
	desktopDir  string
	exePath     string
	launcher    string
	manager     *ShortcutManager
}

// WScript.Shell saves through the system ANSI code page. Use a representable
// path for COM interop and exercise Unicode independently on every machine.
func wscriptPrefix() string {
	switch windows.GetACP() {
	case 936, 65001:
		return "星伴"
	default:
		return "Asterhand"
	}
}

func newShortcutFixture(t *testing.T, prefix string) shortcutFixture {
	t.Helper()
	base := winfs.ExpandShortPath(t.TempDir())
	installRoot := filepath.Join(base, prefix+" Program")
	homeDir := filepath.Join(base, "星伴 Data")
	desktopDir := filepath.Join(base, prefix+" Desktop")
	exeDir := filepath.Join(installRoot, "versions", "v-test")
	if err := os.MkdirAll(exeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(homeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(desktopDir, 0755); err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(exeDir, "asterhand.exe")
	launcher := filepath.Join(installRoot, "AsterhandLauncher.exe")
	if err := os.WriteFile(exePath, []byte("exe-stub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte("launcher-stub"), 0755); err != nil {
		t.Fatal(err)
	}
	record, err := json.Marshal(Installation{
		Schema:     1,
		Executable: exePath,
		Data:       homeDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installRoot, "installation.json"), record, 0600); err != nil {
		t.Fatal(err)
	}
	mgr := NewShortcutManagerWith(ShortcutOptions{
		Home:       homeDir,
		Executable: func() (string, error) { return exePath, nil },
		DesktopDir: func() (string, error) { return desktopDir, nil },
	})
	return shortcutFixture{
		installRoot: installRoot,
		homeDir:     homeDir,
		desktopDir:  desktopDir,
		exePath:     exePath,
		launcher:    launcher,
		manager:     mgr,
	}
}

func runPowerShellEnv(t *testing.T, script string, env map[string]string) string {
	t.Helper()
	script = "$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false); " + script
	cmd := exec.Command("powershell.exe", "-NoProfile", "-Command", script)
	cmd.Env = append([]string{}, os.Environ()...)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("powershell failed: %v\n%s", err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestShortcutLifecycleAndWScriptInterop(t *testing.T) {
	fx := newShortcutFixture(t, wscriptPrefix())
	ctx := context.Background()

	st := fx.manager.Status()
	if !st.Supported || !st.Available || st.Enabled || st.Conflict {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	st, err := fx.manager.Set(ctx, ShortcutChange{Operation: "op-enable-1", Enabled: true})
	if err != nil {
		t.Fatalf("enable failed: %v", err)
	}
	if !st.Available || !st.Enabled || st.Conflict || st.LastOperation != "op-enable-1" {
		t.Fatalf("unexpected enabled status: %+v", st)
	}
	lnkPath := filepath.Join(fx.desktopDir, shortcutFileName)
	if _, statErr := os.Stat(lnkPath); statErr != nil {
		t.Fatalf("expected shortcut file at %s: %v", lnkPath, statErr)
	}

	// Verify generated .lnk with Windows WScript.Shell COM reader.
	psRead := `$s = (New-Object -ComObject WScript.Shell).CreateShortcut($env:LNK_PATH); [pscustomobject]@{TargetPath=$s.TargetPath; Arguments=$s.Arguments; WorkingDirectory=$s.WorkingDirectory; IconLocation=$s.IconLocation; Description=$s.Description; WindowStyle=$s.WindowStyle} | ConvertTo-Json -Compress`
	raw := runPowerShellEnv(t, psRead, map[string]string{"LNK_PATH": lnkPath})
	var info struct {
		TargetPath       string `json:"TargetPath"`
		Arguments        string `json:"Arguments"`
		WorkingDirectory string `json:"WorkingDirectory"`
		IconLocation     string `json:"IconLocation"`
		Description      string `json:"Description"`
		WindowStyle      int    `json:"WindowStyle"`
	}
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		t.Fatalf("parse ps shortcut json %q: %v", raw, err)
	}
	if !samePath(info.TargetPath, fx.launcher) || !samePath(info.WorkingDirectory, fx.installRoot) {
		t.Fatalf("unexpected WScript shortcut paths: %+v", info)
	}
	if info.Arguments != "" || info.Description != shortcutDescription || info.WindowStyle != 7 {
		t.Fatalf("unexpected WScript shortcut metadata: %+v", info)
	}
	if !samePath(info.IconLocation, fx.launcher+",0") {
		t.Fatalf("unexpected WScript shortcut icon location: %q", info.IconLocation)
	}

	// Manual deletion on desktop is reflected immediately without cache drift.
	if err := os.Remove(lnkPath); err != nil {
		t.Fatal(err)
	}
	st = fx.manager.Status()
	if st.Enabled || st.Conflict {
		t.Fatalf("expected disabled status after manual delete, got: %+v", st)
	}

	// Legacy start.ps1 shortcut created via WScript.Shell is recognized as owned and removable.
	psCreateLegacy := `$s = (New-Object -ComObject WScript.Shell).CreateShortcut($env:LNK_PATH); $s.TargetPath = (Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'); $s.Arguments = '-NoProfile -WindowStyle Hidden -File "' + (Join-Path $env:INSTALL_ROOT 'start.ps1') + '" -NoBrowser'; $s.WorkingDirectory = $env:INSTALL_ROOT; $s.Save()`
	runPowerShellEnv(t, psCreateLegacy, map[string]string{"LNK_PATH": lnkPath, "INSTALL_ROOT": fx.installRoot})
	st = fx.manager.Status()
	if !st.Enabled || st.Conflict {
		t.Fatalf("expected legacy shortcut recognized as owned enabled, got: %+v", st)
	}
	st, err = fx.manager.Set(ctx, ShortcutChange{Operation: "op-disable-1", Enabled: false})
	if err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	if st.Enabled || st.Conflict || st.LastOperation != "op-disable-1" {
		t.Fatalf("unexpected disabled status: %+v", st)
	}
	if _, err := os.Stat(lnkPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected shortcut removed, got err=%v", err)
	}
}

func TestShortcutExternalConflictAndNotInstalledAndIdempotency(t *testing.T) {
	fx := newShortcutFixture(t, wscriptPrefix())
	ctx := context.Background()
	lnkPath := filepath.Join(fx.desktopDir, shortcutFileName)

	// External .lnk pointing elsewhere causes conflict on inspect and 409 on enable, never deleted on disable.
	psExternal := `$s = (New-Object -ComObject WScript.Shell).CreateShortcut($env:LNK_PATH); $s.TargetPath = (Join-Path $env:SystemRoot 'System32\notepad.exe'); $s.Save()`
	runPowerShellEnv(t, psExternal, map[string]string{"LNK_PATH": lnkPath})
	originalBytes, err := os.ReadFile(lnkPath)
	if err != nil {
		t.Fatal(err)
	}

	st := fx.manager.Status()
	if !st.Available || st.Enabled || !st.Conflict || st.Reason != "conflict" {
		t.Fatalf("expected conflict status, got: %+v", st)
	}
	st, err = fx.manager.Set(ctx, ShortcutChange{Operation: "op-conflict-on", Enabled: true})
	var se *ShortcutError
	if !errors.As(err, &se) || se.Status != 409 || se.Code != "conflict" {
		t.Fatalf("expected 409 conflict error, got st=%+v err=%v", st, err)
	}
	afterBytes, err := os.ReadFile(lnkPath)
	if err != nil || !bytes.Equal(originalBytes, afterBytes) {
		t.Fatalf("external shortcut modified after conflict enable: err=%v", err)
	}

	// Disabling during external conflict is a safe no-op that preserves the external shortcut.
	st, err = fx.manager.Set(ctx, ShortcutChange{Operation: "op-conflict-off", Enabled: false})
	if err != nil {
		t.Fatalf("expected disable no-op on external conflict, got: %v", err)
	}
	if !st.Conflict || st.Enabled {
		t.Fatalf("expected conflict preserved, got: %+v", st)
	}
	afterBytes, err = os.ReadFile(lnkPath)
	if err != nil || !bytes.Equal(originalBytes, afterBytes) {
		t.Fatalf("external shortcut deleted or altered on disable")
	}

	// Operation ID idempotency and mismatch conflict.
	if err := os.Remove(lnkPath); err != nil {
		t.Fatal(err)
	}
	first, err := fx.manager.Set(ctx, ShortcutChange{Operation: "op-idemp-1", Enabled: true})
	if err != nil || !first.Enabled {
		t.Fatalf("first op failed: %+v %v", first, err)
	}
	if err := os.Remove(lnkPath); err != nil {
		t.Fatal(err)
	}
	replay, err := fx.manager.Set(ctx, ShortcutChange{Operation: "op-idemp-1", Enabled: true})
	if err != nil || !replay.Enabled {
		t.Fatalf("idempotent replay did not return cached outcome: %+v %v", replay, err)
	}
	_, err = fx.manager.Set(ctx, ShortcutChange{Operation: "op-idemp-1", Enabled: false})
	if !errors.As(err, &se) || se.Status != 409 {
		t.Fatalf("expected 409 on reused operation_id with different enabled, got: %v", err)
	}

	// Uninstalled / missing launcher returns not_installed.
	if err := os.Remove(fx.launcher); err != nil {
		t.Fatal(err)
	}
	uninstalled := fx.manager.Status()
	if !uninstalled.Supported || uninstalled.Available || uninstalled.Reason != "not_installed" {
		t.Fatalf("expected not_installed status, got: %+v", uninstalled)
	}
	_, err = fx.manager.Set(ctx, ShortcutChange{Operation: "op-uninstalled-1", Enabled: true})
	if !errors.As(err, &se) || se.Code != "not_installed" {
		t.Fatalf("expected not_installed error, got: %v", err)
	}
}

func TestShortcutAuthorizeRunsUnderLockAndPreservesReplayContract(t *testing.T) {
	fx := newShortcutFixture(t, "星伴")
	ctx := context.Background()
	lnkPath := filepath.Join(fx.desktopDir, shortcutFileName)

	// Hold the platform launch lock; Authorize must wait until the lock is acquired.
	unlock, err := acquireLaunchLock(ctx, fx.homeDir)
	if err != nil {
		t.Fatalf("acquire launch lock: %v", err)
	}
	var authCalls atomic.Int32
	denyErr := errors.New("authorization denied")
	done := make(chan error, 1)
	go func() {
		_, setErr := fx.manager.Set(ctx, ShortcutChange{
			Operation: "op-auth-lock-1",
			Enabled:   true,
			Authorize: func() error {
				authCalls.Add(1)
				return denyErr
			},
		})
		done <- setErr
	}()

	time.Sleep(80 * time.Millisecond)
	if authCalls.Load() != 0 {
		unlock()
		t.Fatalf("expected Authorize not invoked before launch lock acquired, got %d calls", authCalls.Load())
	}
	unlock()

	if setErr := <-done; !errors.Is(setErr, denyErr) {
		t.Fatalf("expected denyErr after lock release, got: %v", setErr)
	}
	if authCalls.Load() != 1 {
		t.Fatalf("expected Authorize called once under lock, got %d", authCalls.Load())
	}
	if _, statErr := os.Stat(lnkPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no shortcut written when Authorize failed, err=%v", statErr)
	}

	// Non-ShortcutError authorization failure must not pollute the idempotency cache.
	st, err := fx.manager.Set(ctx, ShortcutChange{
		Operation: "op-auth-lock-1",
		Enabled:   true,
		Authorize: func() error { return nil },
	})
	if err != nil || !st.Enabled {
		t.Fatalf("expected retry with passing Authorize to succeed, st=%+v err=%v", st, err)
	}

	// Replay enforces Authorize when set and otherwise returns the original cached ShortcutStatus.
	if err := os.Remove(lnkPath); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.manager.Set(ctx, ShortcutChange{
		Operation: "op-auth-lock-1",
		Enabled:   true,
		Authorize: func() error { return denyErr },
	}); !errors.Is(err, denyErr) {
		t.Fatalf("expected Authorize enforced on replay, got: %v", err)
	}
	replay, err := fx.manager.Set(ctx, ShortcutChange{
		Operation: "op-auth-lock-1",
		Enabled:   true,
		Authorize: func() error { return nil },
	})
	if err != nil || !replay.Enabled {
		t.Fatalf("expected cached Enabled=true on authorized shortcut replay, st=%+v err=%v", replay, err)
	}
}
