//go:build windows

package launch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

type fakeStartupApprovalStore struct {
	disabled   bool
	clearCalls int
	clearErr   error
	readErr    error
}

func (f *fakeStartupApprovalStore) IsDisabled(string) (bool, error) {
	if f.readErr != nil {
		return false, f.readErr
	}
	return f.disabled, nil
}

func (f *fakeStartupApprovalStore) Clear(string) error {
	f.clearCalls++
	if f.clearErr != nil {
		return f.clearErr
	}
	f.disabled = false
	return nil
}

type autoStartFixture struct {
	installRoot string
	homeDir     string
	startupDir  string
	exePath     string
	launcher    string
	approval    *fakeStartupApprovalStore
	manager     *AutoStartManager
}

func newAutoStartFixture(t *testing.T, prefix string) autoStartFixture {
	t.Helper()
	base := winfs.ExpandShortPath(t.TempDir())
	installRoot := filepath.Join(base, prefix+" Program")
	homeDir := filepath.Join(base, "星伴 Data")
	startupDir := filepath.Join(base, prefix+" Startup")
	exeDir := filepath.Join(installRoot, "versions", "v-test")
	if err := os.MkdirAll(exeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(homeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(startupDir, 0755); err != nil {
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
	approval := &fakeStartupApprovalStore{}
	backend := NewWindowsAutoStartBackend(WindowsAutoStartOptions{
		Home:           homeDir,
		Executable:     func() (string, error) { return exePath, nil },
		StartupDir:     func() (string, error) { return startupDir, nil },
		IsOSDisabled:   approval.IsDisabled,
		ClearOSDisable: approval.Clear,
	})
	return autoStartFixture{
		installRoot: installRoot,
		homeDir:     homeDir,
		startupDir:  startupDir,
		exePath:     exePath,
		launcher:    launcher,
		approval:    approval,
		manager:     NewAutoStartManagerWithBackend(backend),
	}
}

func TestAutoStartLifecycleAndWScriptInterop(t *testing.T) {
	fx := newAutoStartFixture(t, wscriptPrefix())
	ctx := context.Background()

	st := fx.manager.Status()
	if !st.Supported || !st.Available || st.Enabled || st.Conflict || st.DisabledByOS || st.Mechanism != autoStartMechanismWindows {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	st, err := fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-enable-1", Enabled: true})
	if err != nil {
		t.Fatalf("enable failed: %v", err)
	}
	if !st.Available || !st.Enabled || st.Conflict || st.DisabledByOS || st.LastOperation != "op-auto-enable-1" {
		t.Fatalf("unexpected enabled status: %+v", st)
	}
	lnkPath := filepath.Join(fx.startupDir, shortcutFileName)

	// Verify generated startup .lnk via WScript.Shell COM reader includes --no-browser.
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
		t.Fatalf("unexpected WScript startup paths: %+v", info)
	}
	if info.Arguments != autoStartArguments || info.Description != shortcutDescription || info.WindowStyle != 7 {
		t.Fatalf("unexpected WScript startup metadata: %+v", info)
	}
	if !samePath(info.IconLocation, fx.launcher+",0") {
		t.Fatalf("unexpected WScript startup icon location: %q", info.IconLocation)
	}

	// OS disabling via StartupApproved reports disabled_by_os and enabled=false, and explicit enable clears override.
	fx.approval.disabled = true
	st = fx.manager.Status()
	if st.Enabled || !st.DisabledByOS || st.Reason != "disabled_by_os" {
		t.Fatalf("expected disabled_by_os status, got: %+v", st)
	}
	clearsBefore := fx.approval.clearCalls
	st, err = fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-restore-1", Enabled: true})
	if err != nil {
		t.Fatalf("restore from OS disabled failed: %v", err)
	}
	if !st.Enabled || st.DisabledByOS || fx.approval.clearCalls != clearsBefore+1 {
		t.Fatalf("expected override cleared and enabled=true, got st=%+v clearCalls=%d", st, fx.approval.clearCalls)
	}

	// Legacy start.ps1 -NoBrowser startup shortcut is recognized as owned, upgradable, and removable.
	psCreateLegacy := `$s = (New-Object -ComObject WScript.Shell).CreateShortcut($env:LNK_PATH); $s.TargetPath = (Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'); $s.Arguments = '-NoProfile -WindowStyle Hidden -File "' + (Join-Path $env:INSTALL_ROOT 'start.ps1') + '" -NoBrowser'; $s.WorkingDirectory = $env:INSTALL_ROOT; $s.Save()`
	runPowerShellEnv(t, psCreateLegacy, map[string]string{"LNK_PATH": lnkPath, "INSTALL_ROOT": fx.installRoot})
	st = fx.manager.Status()
	if !st.Enabled || st.Conflict {
		t.Fatalf("expected legacy startup shortcut recognized as owned enabled, got: %+v", st)
	}
	fx.approval.disabled = true
	st, err = fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-disable-1", Enabled: false})
	if err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	if st.Enabled || st.DisabledByOS || st.Conflict || st.LastOperation != "op-auto-disable-1" {
		t.Fatalf("unexpected disabled status: %+v", st)
	}
	if _, err := os.Stat(lnkPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected startup shortcut removed, got err=%v", err)
	}
	if fx.approval.disabled {
		t.Fatalf("expected stale approval entry cleared when removing owned startup shortcut")
	}
}

func TestAutoStartExternalConflictApprovalFailureAndNotInstalled(t *testing.T) {
	fx := newAutoStartFixture(t, wscriptPrefix())
	ctx := context.Background()
	lnkPath := filepath.Join(fx.startupDir, shortcutFileName)

	// External .lnk causes 409 on enable and neither overwrites file nor clears registry.
	psExternal := `$s = (New-Object -ComObject WScript.Shell).CreateShortcut($env:LNK_PATH); $s.TargetPath = (Join-Path $env:SystemRoot 'System32\notepad.exe'); $s.Save()`
	runPowerShellEnv(t, psExternal, map[string]string{"LNK_PATH": lnkPath})
	originalBytes, err := os.ReadFile(lnkPath)
	if err != nil {
		t.Fatal(err)
	}
	fx.approval.disabled = true
	clearsBefore := fx.approval.clearCalls

	st, err := fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-conflict-on", Enabled: true})
	var ae *AutoStartError
	if !errors.As(err, &ae) || ae.Status != 409 || ae.Code != "conflict" {
		t.Fatalf("expected 409 conflict, got st=%+v err=%v", st, err)
	}
	if fx.approval.clearCalls != clearsBefore {
		t.Fatalf("expected approval untouched on conflict, got %d clears", fx.approval.clearCalls-clearsBefore)
	}
	afterBytes, err := os.ReadFile(lnkPath)
	if err != nil || !bytes.Equal(originalBytes, afterBytes) {
		t.Fatalf("external startup shortcut modified on conflict enable")
	}

	// Disable during conflict leaves external file and approval untouched.
	st, err = fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-conflict-off", Enabled: false})
	if err != nil || !st.Conflict || st.Enabled {
		t.Fatalf("expected safe no-op on external conflict, got st=%+v err=%v", st, err)
	}
	if fx.approval.clearCalls != clearsBefore {
		t.Fatalf("expected approval untouched on conflict disable")
	}

	// Registry clear failure on fresh enable rolls back the newly written .lnk so Partial=false.
	if err := os.Remove(lnkPath); err != nil {
		t.Fatal(err)
	}
	fx.approval.disabled = true
	fx.approval.clearErr = errors.New("access denied")
	st, err = fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-clear-fail-new", Enabled: true})
	if !errors.As(err, &ae) || ae.Status != 503 || ae.Code != "io_error" || ae.Partial {
		t.Fatalf("expected clean rollback io_error (Partial=false) on fresh enable clear fail, got st=%+v err=%v", st, err)
	}
	if _, statErr := os.Stat(lnkPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected rolled-back .lnk removed, got err=%v", statErr)
	}

	// Registry clear failure when an owned .lnk already existed marks Partial=true and leaves DisabledByOS=true.
	fx.approval.clearErr = nil
	if _, err := fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-seed", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	fx.approval.disabled = true
	fx.approval.clearErr = errors.New("access denied")
	st, err = fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-clear-fail-existing", Enabled: true})
	if !errors.As(err, &ae) || ae.Status != 503 || ae.Code != "io_error" || !ae.Partial {
		t.Fatalf("expected Partial=true io_error when approval clear fails on existing lnk, got st=%+v err=%v", st, err)
	}
	if !st.DisabledByOS {
		t.Fatalf("expected disabled_by_os preserved when clear failed, got: %+v", st)
	}

	// Read error from approval store surfaces unavailable rather than reporting enabled=true.
	fx.approval.clearErr = nil
	fx.approval.readErr = errors.New("reg query failed")
	readErrStatus := fx.manager.Status()
	if readErrStatus.Available || readErrStatus.Enabled || readErrStatus.Reason != "startup_unavailable" {
		t.Fatalf("expected startup_unavailable when IsOSDisabled fails, got: %+v", readErrStatus)
	}
	fx.approval.readErr = nil

	// Non-existent Startup folder reports disabled on Inspect and is created on Apply(true).
	missingStartup := filepath.Join(fx.homeDir, "Missing", "Startup")
	missingMgr := NewAutoStartManagerWithBackend(NewWindowsAutoStartBackend(WindowsAutoStartOptions{
		Home:           fx.homeDir,
		Executable:     func() (string, error) { return fx.exePath, nil },
		StartupDir:     func() (string, error) { return missingStartup, nil },
		IsOSDisabled:   fx.approval.IsDisabled,
		ClearOSDisable: fx.approval.Clear,
	}))
	missingInit := missingMgr.Status()
	if !missingInit.Available || missingInit.Enabled || missingInit.Conflict {
		t.Fatalf("expected clean disabled status for non-existent startup dir, got: %+v", missingInit)
	}
	if enabledMissing, enableErr := missingMgr.Set(ctx, AutoStartChange{Operation: "op-auto-missing-dir", Enabled: true}); enableErr != nil || !enabledMissing.Enabled {
		t.Fatalf("expected Apply(true) to create missing startup dir, st=%+v err=%v", enabledMissing, enableErr)
	}

	// Case variants produce identical startup mutex names.
	m1, err := startupMutexName(fx.startupDir)
	if err != nil {
		t.Fatal(err)
	}
	m2, err := startupMutexName(strings.ToUpper(fx.startupDir) + `\`)
	if err != nil {
		t.Fatal(err)
	}
	if m1 == "" || m1 != m2 || !strings.HasPrefix(m1, `Local\AsterhandStartup-`) {
		t.Fatalf("expected stable AsterhandStartup mutex name across aliases, got %q vs %q", m1, m2)
	}

	// Locking Asterhand.lnk without FILE_SHARE_DELETE rejects disable cleanly with Partial=false.
	lockedPath := filepath.Join(fx.startupDir, shortcutFileName)
	if _, err := fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-lock-seed", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	pLock, convErr := syscall.UTF16PtrFromString(lockedPath)
	if convErr != nil {
		t.Fatal(convErr)
	}
	hLock, lockFileErr := syscall.CreateFile(pLock, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if lockFileErr != nil {
		t.Fatal(lockFileErr)
	}
	_, rmErr := fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-lock-disable", Enabled: false})
	_ = syscall.CloseHandle(hLock)
	if !errors.As(rmErr, &ae) || ae.Code != "io_error" || ae.Partial {
		t.Fatalf("expected non-partial io_error when Remove blocked by sharing violation, got: %v", rmErr)
	}
	if _, statErr := os.Stat(lockedPath); statErr != nil {
		t.Fatalf("expected locked shortcut still present, err=%v", statErr)
	}

	// Uninstalled / missing launcher returns not_installed.
	if err := os.Remove(fx.launcher); err != nil {
		t.Fatal(err)
	}
	uninstalled := fx.manager.Status()
	if !uninstalled.Supported || uninstalled.Available || uninstalled.Reason != "not_installed" {
		t.Fatalf("expected not_installed status, got: %+v", uninstalled)
	}
	_, err = fx.manager.Set(ctx, AutoStartChange{Operation: "op-auto-uninstalled", Enabled: true})
	if !errors.As(err, &ae) || ae.Code != "not_installed" {
		t.Fatalf("expected not_installed error, got: %v", err)
	}
}
