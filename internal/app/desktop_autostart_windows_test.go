//go:build windows

package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func stageInstalledAutoStartManager(t *testing.T, a *App) (lnkPath string, osDisabled *bool) {
	t.Helper()
	base := t.TempDir()
	installRoot := filepath.Join(base, "Program Files")
	exeDir := filepath.Join(installRoot, "versions", "v1")
	startupDir := filepath.Join(base, "Startup")
	if err := os.MkdirAll(exeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(startupDir, 0755); err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(exeDir, "asterhand.exe")
	launcher := filepath.Join(installRoot, "AsterhandLauncher.exe")
	if err := os.WriteFile(exePath, []byte("exe"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte("launcher"), 0755); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(launch.Installation{Schema: 1, Executable: exePath, Data: a.Config.Home})
	if err := os.WriteFile(filepath.Join(installRoot, "installation.json"), meta, 0600); err != nil {
		t.Fatal(err)
	}
	flag := false
	a.AutoStart = launch.NewAutoStartManagerWithBackend(launch.NewWindowsAutoStartBackend(launch.WindowsAutoStartOptions{
		Home:       a.Config.Home,
		Executable: func() (string, error) { return exePath, nil },
		StartupDir: func() (string, error) { return startupDir, nil },
		IsOSDisabled: func(string) (bool, error) {
			return flag, nil
		},
		ClearOSDisable: func(string) error {
			flag = false
			return nil
		},
	}))
	return filepath.Join(startupDir, "Asterhand.lnk"), &flag
}

func TestDesktopAutoStartWindowsIntegration(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	lnkPath, osDisabled := stageInstalledAutoStartManager(t, a)
	cookie, csrf := loginTestSession(t, a)
	_, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {"*"}})

	// Enable via HTTP writes real Startup .lnk file.
	body, _ := json.Marshal(launch.AutoStartChange{Operation: "win-auto-enable-1", Enabled: true})
	postReq := httptest.NewRequest(http.MethodPost, "/api/desktop/autostart", bytes.NewReader(body))
	postReq.Host = a.Address()
	postReq.AddCookie(cookie)
	postReq.Header.Set("Origin", "http://"+a.Address())
	postReq.Header.Set("X-Asterhand-CSRF", csrf)
	postRec := httptest.NewRecorder()
	a.local(postRec, postReq)
	if postRec.Code != 200 {
		t.Fatalf("POST /api/desktop/autostart failed: %d %s", postRec.Code, postRec.Body.String())
	}
	if _, err := os.Stat(lnkPath); err != nil {
		t.Fatalf("expected startup .lnk created on disk: %v", err)
	}

	// Simulate Windows Task Manager disabling the startup entry; settings_get reflects disabled_by_os.
	*osDisabled = true
	getReply := testAutomationCall(a, token, "settings_get", "", automation.Empty{})
	var settingsData struct {
		AutoStart launch.AutoStartStatus `json:"auto_start"`
	}
	_ = json.Unmarshal(compactResult(getReply.Data), &settingsData)
	if settingsData.AutoStart.Enabled || !settingsData.AutoStart.DisabledByOS {
		t.Fatalf("expected disabled_by_os via settings_get, got: %+v", settingsData.AutoStart)
	}

	// Explicit enable via automation clears OS disablement override.
	restoreReply := testAutomationCall(a, token, "settings_auto_start", operations.NewID(time.Now()), automation.AutoStart{Enabled: true})
	if restoreReply.Error != nil || restoreReply.Receipt == nil || restoreReply.Receipt.State != "completed" {
		t.Fatalf("expected automation restore to succeed, got: %+v", restoreReply)
	}
	if *osDisabled {
		t.Fatalf("expected OS disabled override cleared after enable")
	}

	// Disable via automation removes real .lnk on disk.
	offReply := testAutomationCall(a, token, "settings_auto_start", operations.NewID(time.Now()), automation.AutoStart{Enabled: false})
	if offReply.Error != nil {
		t.Fatalf("automation disable failed: %+v", offReply.Error)
	}
	if _, err := os.Stat(lnkPath); !os.IsNotExist(err) {
		t.Fatalf("expected startup .lnk removed, err=%v", err)
	}
}
