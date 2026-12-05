//go:build windows

package launch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	autoStartMechanismWindows = "windows_startup_folder"
	autoStartArguments        = "--no-browser"
	startupApprovedSubkey     = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\StartupFolder`
)

func windowsStartupApprovalIsDisabled(name string) (bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, startupApprovedSubkey, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer key.Close()

	data, _, err := key.GetBinaryValue(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return len(data) > 0 && (data[0]&1) == 1, nil
}

func windowsStartupApprovalClear(name string) error {
	ro, err := registry.OpenKey(registry.CURRENT_USER, startupApprovedSubkey, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	_, _, valErr := ro.GetValue(name, nil)
	_ = ro.Close()
	if valErr != nil {
		if errors.Is(valErr, registry.ErrNotExist) {
			return nil
		}
		return valErr
	}

	key, err := registry.OpenKey(registry.CURRENT_USER, startupApprovedSubkey, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer key.Close()

	if err = key.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// WindowsAutoStartOptions configures the Windows Startup folder auto-start backend.
type WindowsAutoStartOptions struct {
	Home           string
	Executable     func() (string, error)
	StartupDir     func() (string, error)
	IsOSDisabled   func(name string) (bool, error)
	ClearOSDisable func(name string) error
}

type windowsAutoStartBackend struct {
	opts WindowsAutoStartOptions
}

// NewWindowsAutoStartBackend creates a Windows Startup folder AutoStartBackend.
func NewWindowsAutoStartBackend(opts WindowsAutoStartOptions) AutoStartBackend {
	if opts.Executable == nil {
		opts.Executable = os.Executable
	}
	if opts.StartupDir == nil {
		opts.StartupDir = defaultStartupDir
	}
	if opts.IsOSDisabled == nil {
		opts.IsOSDisabled = windowsStartupApprovalIsDisabled
	}
	if opts.ClearOSDisable == nil {
		opts.ClearOSDisable = windowsStartupApprovalClear
	}
	return &windowsAutoStartBackend{opts: opts}
}

func newPlatformAutoStartBackend(home string) AutoStartBackend {
	return NewWindowsAutoStartBackend(WindowsAutoStartOptions{Home: home})
}

func defaultStartupDir() (string, error) {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_Startup, windows.KF_FLAG_DONT_VERIFY)
	if err != nil || strings.TrimSpace(dir) == "" {
		return "", NewAutoStartError(503, "startup_unavailable", "err.launch.autostart_dir_unavailable", nil)
	}
	return filepath.Clean(dir), nil
}

func (b *windowsAutoStartBackend) Supported() bool   { return true }
func (b *windowsAutoStartBackend) Mechanism() string { return autoStartMechanismWindows }

func (b *windowsAutoStartBackend) resolveTarget() (installRoot, launcherPath, startupDir string, st AutoStartStatus, err *AutoStartError) {
	st = AutoStartStatus{Supported: true, Mechanism: autoStartMechanismWindows}
	exe, exeErr := b.opts.Executable()
	if exeErr != nil || strings.TrimSpace(exe) == "" {
		st.Reason = "not_installed"
		st.MessageKey = "status.desktop.autostart_not_installed"
		return "", "", "", st, NewAutoStartError(503, "not_installed", "status.desktop.autostart_not_installed", nil)
	}
	if canonical, cErr := canonicalPath(exe); cErr == nil {
		exe = canonical
	}
	installPath := FindInstallation(exe, b.opts.Home)
	if installPath == "" {
		st.Reason = "not_installed"
		st.MessageKey = "status.desktop.autostart_not_installed"
		return "", "", "", st, NewAutoStartError(503, "not_installed", "status.desktop.autostart_not_installed", nil)
	}
	installRoot = filepath.Dir(installPath)
	launcherPath = filepath.Join(installRoot, "AsterhandLauncher.exe")
	info, statErr := os.Stat(launcherPath)
	if statErr != nil || !info.Mode().IsRegular() {
		st.Reason = "not_installed"
		st.MessageKey = "status.desktop.autostart_not_installed"
		return "", "", "", st, NewAutoStartError(503, "not_installed", "status.desktop.autostart_not_installed", nil)
	}
	dir, dErr := b.opts.StartupDir()
	dir = strings.TrimSpace(dir)
	if dErr != nil || dir == "" || !filepath.IsAbs(dir) {
		st.Reason = "startup_unavailable"
		st.MessageKey = "err.launch.autostart_dir_unavailable"
		return "", "", "", st, NewAutoStartError(503, "startup_unavailable", "err.launch.autostart_dir_unavailable", nil)
	}
	startupDir = filepath.Clean(dir)
	st.Available = true
	return installRoot, launcherPath, startupDir, st, nil
}

func (b *windowsAutoStartBackend) Inspect() AutoStartStatus {
	installRoot, launcherPath, startupDir, st, resolveErr := b.resolveTarget()
	if resolveErr != nil {
		return st
	}
	exists, owned := inspectShortcutFile(filepath.Join(startupDir, shortcutFileName), installRoot, launcherPath)
	switch {
	case exists && owned:
		disabled, err := b.opts.IsOSDisabled(shortcutFileName)
		if err != nil {
			st.Available = false
			st.Reason = "startup_unavailable"
			st.MessageKey = "err.launch.autostart_update_failed"
			st.MessageArgs = map[string]string{"err": err.Error()}
			return st
		}
		if disabled {
			st.DisabledByOS = true
			st.Reason = "disabled_by_os"
			st.MessageKey = "status.desktop.autostart_disabled_by_os"
		} else {
			st.Enabled = true
		}
	case exists && !owned:
		st.Conflict = true
		st.Reason = "conflict"
		st.MessageKey = "err.launch.autostart_conflict"
	}
	return st
}

func (b *windowsAutoStartBackend) Apply(ctx context.Context, enabled bool, authorize func() error) (AutoStartStatus, error) {
	installRoot, launcherPath, startupDir, st, resolveErr := b.resolveTarget()
	if resolveErr != nil {
		return st, resolveErr
	}
	lockCtx, cancel := context.WithTimeout(ctx, shortcutLockTimeout)
	defer cancel()
	unlockHome, lockErr := acquireLaunchLock(lockCtx, b.opts.Home)
	if lockErr != nil {
		return b.Inspect(), NewAutoStartError(503, "busy", "err.launch.mutex_busy", nil)
	}
	defer unlockHome()

	unlockStartup, startupLockErr := acquireStartupLock(lockCtx, startupDir)
	if startupLockErr != nil {
		return b.Inspect(), NewAutoStartError(503, "busy", "err.launch.mutex_busy", nil)
	}
	defer unlockStartup()

	shortcutPath := filepath.Join(startupDir, shortcutFileName)
	exists, owned := inspectShortcutFile(shortcutPath, installRoot, launcherPath)
	if authorize != nil {
		if authErr := authorize(); authErr != nil {
			return b.Inspect(), authErr
		}
	}
	if enabled {
		if exists && !owned {
			return b.Inspect(), NewAutoStartError(409, "conflict", "err.launch.autostart_conflict", nil)
		}
		if mkErr := os.MkdirAll(startupDir, 0755); mkErr != nil {
			return b.Inspect(), NewAutoStartError(503, "io_error", "err.launch.autostart_update_failed", map[string]string{"err": mkErr.Error()})
		}
		if writeErr := writeShellLink(shortcutPath, installRoot, launcherPath, autoStartArguments); writeErr != nil {
			ae := NewAutoStartError(503, "io_error", "err.launch.autostart_update_failed", map[string]string{"err": writeErr.Error()})
			ae.Partial = true
			return b.Inspect(), ae
		}
		notifyShellPath(shcneCreate|shcneUpdateItem, shortcutPath)
		if clearErr := b.opts.ClearOSDisable(shortcutFileName); clearErr != nil {
			ae := NewAutoStartError(503, "io_error", "err.launch.autostart_update_failed", map[string]string{"err": clearErr.Error()})
			if !exists {
				if rmErr := os.Remove(shortcutPath); rmErr == nil || errors.Is(rmErr, os.ErrNotExist) {
					notifyShellPath(shcneDelete, shortcutPath)
					return b.Inspect(), ae
				}
			}
			ae.Partial = true
			return b.Inspect(), ae
		}
		return b.Inspect(), nil
	}

	if exists && owned {
		if rmErr := os.Remove(shortcutPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			ae := NewAutoStartError(503, "io_error", "err.launch.autostart_update_failed", map[string]string{"err": rmErr.Error()})
			if stillExists, stillOwned := inspectShortcutFile(shortcutPath, installRoot, launcherPath); !(stillExists && stillOwned) {
				ae.Partial = true
			}
			return b.Inspect(), ae
		}
		notifyShellPath(shcneDelete, shortcutPath)
		_ = b.opts.ClearOSDisable(shortcutFileName)
	}
	return b.Inspect(), nil
}
