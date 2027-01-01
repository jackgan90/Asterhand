//go:build windows

package management

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/buildinfo"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/platform/bundleverify"
	wv "github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

func buildManagementHost(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, bundleverify.ManagementHostExecutable)
	cmd := exec.Command("go", "build", "-ldflags=-H=windowsgui", "-o", exe, "../../cmd/asterhand-management-host")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build host: %v\n%s", err, out)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	record, err := json.Marshal(bundleverify.Identity{Schema: 1, Version: buildinfo.Version, Source: buildinfo.SourceDigest, SHA256: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, bundleverify.ManagementHostManifest), record, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func waitForManagedWindow(t *testing.T, pid uint32) uintptr {
	t.Helper()
	class, _ := windows.UTF16PtrFromString("Asterhand.Management")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var h uintptr
		for {
			h, _, _ = wv.User32DLL.NewProc("FindWindowExW").Call(0, h, uintptr(unsafe.Pointer(class)), 0)
			if h == 0 {
				break
			}
			var owner uint32
			wv.User32DLL.NewProc("GetWindowThreadProcessId").Call(h, uintptr(unsafe.Pointer(&owner)))
			visible, _, _ := wv.User32DLL.NewProc("IsWindowVisible").Call(h)
			if owner == pid && visible != 0 {
				return h
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no visible window owned by the launched management process")
	return 0
}

func TestManagementNativeHost(t *testing.T) {
	if os.Getenv("ASTERHAND_MGMT_GATE") != "1" {
		t.Skip("ASTERHAND_MGMT_GATE=1")
	}
	home := t.TempDir()
	settings := make(chan struct{}, 1)
	c := New(Options{Launcher: platformLauncher{directory: buildManagementHost(t)}, Home: home, Instance: "A",
		Connect: func(_ string, send func(ipc.Message) error) (Window, error) {
			return &nativeTestView{send: send, ready: settings}, nil
		}})
	t.Cleanup(func() { _ = c.Close() })
	l, err := activation.Listen(home, c.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if err = activation.Activate(home, activation.Target{View: "settings"}); err != nil {
		t.Fatalf("activate: %v", err)
	}
	c.mu.Lock()
	s := c.active
	c.mu.Unlock()
	if s == nil {
		t.Fatal("host exited after launch")
	}
	pid := s.host.(*windowsHost).child.PID
	hwnd := waitForManagedWindow(t, pid)
	select {
	case <-settings:
	case <-s.done:
		t.Fatal("host exited before requesting the settings view")
	case <-time.After(10 * time.Second):
		t.Fatal("the settings view did not request node data")
	}
	if err = activation.Activate(home, activation.Target{}); err != nil {
		t.Fatal(err)
	}
	if got := waitForManagedWindow(t, pid); got != hwnd {
		t.Fatal("activation created another window")
	}
	wv.User32DLL.NewProc("PostMessageW").Call(hwnd, wv.WmClose, 0, 0)
	select {
	case <-s.done:
		if s.exitErr != nil {
			t.Fatal(s.exitErr)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("user close did not release the process")
	}
	if p := loadPlacement(home); !validPlacement(p) {
		t.Fatalf("missing restore rectangle: %+v", p)
	}
	if err = c.Open(activation.Target{}); err != nil {
		t.Fatal(err)
	}
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(home, "ui", "management", "profile")
	if err := os.Rename(profile, profile+"-released"); err != nil {
		t.Fatalf("profile still locked: %v", err)
	}
}

// The real workbench now issues read requests immediately after activation.
// Keep this platform test independent of App while answering those reads.
type nativeTestView struct {
	send  func(ipc.Message) error
	ready chan struct{}
}

func (v *nativeTestView) Handle(m ipc.Message) {
	if m.Type != ipc.Request {
		return
	}
	data := map[string]string{
		"node.info":                 `{"node_id":"test-node","name":"Studio","peer_listen_state":"disabled"}`,
		"peers.list":                `[]`,
		"group.get":                 `{"state":"ungrouped"}`,
		"commands.list_page":        `{"items":[],"revision":"initial","total":0}`,
		"workers.interactions_list": `{"items":[],"has_more":false}`,
		"settings.get":              `{"revision":"r1","config":{"node_id":"test-node","name":"Studio","llm":{}},"providers":[]}`,
		"desktop.settings_get":      `{"supported":true,"desired":{"revision":"r2","theme_id":"star","locale":"auto","binding":{"key":"KeyK","modifiers":["ctrl"]}}}`,
		"desktop.shortcut_get":      `{"supported":false}`,
		"desktop.autostart_get":     `{"supported":false}`,
	}[m.Op]
	if data == "" {
		return
	}
	err := v.send(ipc.Message{Type: ipc.Response, ID: m.ID, Op: m.Op, Payload: json.RawMessage(data)})
	if err == nil && m.Op == "settings.get" {
		select {
		case v.ready <- struct{}{}:
		default:
		}
	}
}
func (*nativeTestView) Close() {}
