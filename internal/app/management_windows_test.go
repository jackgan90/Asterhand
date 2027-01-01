//go:build windows

package app

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/management"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/testutil/runtimefixture"
)

type managementTestHost struct{ net.Conn }

func (managementTestHost) GrantForeground()                   {}
func (h managementTestHost) Launch() (management.Host, error) { return h, nil }

func TestManagementAppShutdown(t *testing.T) {
	c, err := config.Open(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.Get()
	cfg.WebListen, cfg.PeerListen = "127.0.0.1:0", "127.0.0.1:0"
	if err = c.Save(cfg); err != nil {
		t.Fatal(err)
	}
	runtimefixture.Configure(t, c)
	a, err := New(c, &fakeExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if a.Management == nil || a.Management.State() != management.Stopped {
		t.Fatal("unexpected host at node startup")
	}
	// Use the real per-home activation pipe and application lifecycle with a
	// duplex test host. The native companion itself has a separate desktop gate.
	parent, child := net.Pipe()
	t.Cleanup(func() { child.Close(); parent.Close() })
	if err := child.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	a.Management = management.New(management.Options{Launcher: managementTestHost{parent}, Home: c.Home, ScriptPath: a.validatePickedScript, Connect: a.connectManagement})
	if _, err = a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	open := make(chan error, 1)
	go func() { open <- activation.Activate(c.Home, activation.Target{View: "commands"}) }()
	host, _, err := ipc.AcceptHost(child, child)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Close() })
	if err := host.Send(ipc.Message{Type: ipc.Ready, ID: "management-app-test-window"}); err != nil {
		t.Fatal(err)
	}
	if m, err := readManagementHost(host); err != nil || m.Type != ipc.Activate {
		t.Fatalf("missing activation: %v %v", m, err)
	}
	if err := <-open; err != nil {
		t.Fatal(err)
	}
	verifyManagementRequests(t, host, a)
	verifyManagementEntryPoints(t, host, a)
	for _, tc := range []struct{ path, key string }{
		{filepath.Join(c.Home, "private.ps1"), "err.management.protected"},
		{filepath.Join(t.TempDir(), "note.txt"), "err.localcmd.unsupported_ext"},
		{filepath.Join(t.TempDir(), "script.ps1"), ""},
	} {
		if err := os.WriteFile(tc.path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		var wantPath string
		if tc.key == "" {
			wantPath, err = filepath.EvalSymlinks(tc.path)
			if err != nil {
				t.Fatal(err)
			}
		}
		req := ipc.Message{Type: ipc.FilePick, ID: "picker", Payload: ipc.Body(ipc.Selection{Path: tc.path, Script: true})}
		if err := host.Send(req); err != nil {
			t.Fatal(err)
		}
		m, err := readManagementHost(host)
		var reply ipc.Selection
		if err != nil || m.Type != ipc.Response || m.Op != "commands.pick_script" || json.Unmarshal(m.Payload, &reply) != nil ||
			m.Failed != (tc.key != "") || reply.ErrorKey != tc.key || reply.Path != wantPath {
			t.Fatalf("want path %q and error %q, got %s, %v", wantPath, tc.key, m.Payload, err)
		}
	}
	if err := host.SendAndWait(context.Background(), ipc.Message{Type: ipc.CloseRequest}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.Close() }()
	if m, err := readManagementHost(host); err != nil || m.Type != ipc.Shutdown {
		t.Fatalf("missing forced shutdown: %v %v", m, err)
	}
	// Admission must be closed before the host has finished exiting.
	l, err := activation.Listen(c.Home, func(activation.Target) error { return nil })
	if err != nil {
		t.Errorf("activation still bound at shutdown: %v", err)
	} else {
		l.Close()
	}
	child.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(a.Editors.Pages()) != 0 {
		t.Fatal("editor page still registered after shutdown")
	}
	if a.Management.State() != management.Stopped {
		t.Fatal("host retained after App.Close")
	}
}

func readManagementHost(host *ipc.Peer) (ipc.Message, error) {
	for {
		m, err := host.Read()
		if err != nil || m.Type != ipc.Changed {
			return m, err
		}
	}
}

func verifyManagementRequests(t *testing.T, host *ipc.Peer, a *App) {
	t.Helper()
	for _, op := range []string{"node.info", "settings.get", "peers.list", "desktop.capture_get", "roles.list", "commands.list_page", "workers.list", "workers.interactions_list"} {
		req := ipc.Message{Type: ipc.Request, ID: "integration", Op: op, Payload: json.RawMessage("{}")}
		if err := host.Send(req); err != nil {
			t.Fatal(err)
		}
		m, err := readManagementHost(host)
		if err != nil || m.Type != ipc.Response || m.Op != op || m.ID != req.ID || !json.Valid(m.Payload) {
			t.Fatalf("reply for %s: %v", op, err)
		}
		var response map[string]json.RawMessage
		if json.Unmarshal(m.Payload, &response) == nil && response["error"] != nil {
			t.Errorf("%s rejected, key=%s", op, response["error_key"])
		}
	}
	a.updateDesktopAppearance(a.Input.Status())
	m, err := readManagementHost(host)
	var appearance ipc.AppearanceInfo
	if err != nil || m.Type != ipc.Appearance || json.Unmarshal(m.Payload, &appearance) != nil || appearance.Locale != a.Input.Status().EffectiveLocale {
		t.Fatalf("appearance change: %s %v", m.Type, err)
	}
}

func TestManagementHumanRoleRevisions(t *testing.T) {
	a := newRoleTestApp(t)
	call := func(op string, args any) (any, error) {
		return a.managementRequest(t.Context(), ipc.Message{Type: ipc.Request, ID: "role", Op: op, Payload: compactResult(args)})
	}
	v, err := call("roles.create", map[string]any{"name": "Management test", "tools_enabled": true})
	if err != nil {
		t.Fatal(err)
	}
	created := v.(webRoleDetail)
	if !created.Tools.Enabled || created.Revision == "" {
		t.Fatal("human tools preference or revision lost")
	}
	patch := map[string]string{"role_id": created.ID, "name": "Changed"}
	if _, err = call("roles.patch", patch); err == nil {
		t.Fatal("missing revision accepted")
	}
	patch["expected_revision"] = created.Revision
	updated, err := call("roles.patch", patch)
	if err != nil || updated.(webRoleDetail).Revision == created.Revision {
		t.Fatalf("role patch: %v", err)
	}
	if _, err = call("roles.patch", patch); err == nil {
		t.Fatal("stale revision accepted")
	}
	if _, err = call("roles.delete", map[string]string{"role_id": created.ID, "expected_revision": updated.(webRoleDetail).Revision, "confirm_name": "wrong"}); err == nil {
		t.Fatal("deleted without matching confirmation")
	}
}

func TestManagementExternalRoleAndToolChanges(t *testing.T) {
	a := newRoleTestApp(t)
	cookie, csrf := loginRoleAPIApp(t, a)
	expect := observeManagementChanges(t, a)
	post := func(path string, body any) {
		t.Helper()
		r := doRoleAPI(t, a, cookie, csrf, "POST", path, body)
		if r.Code < 200 || r.Code >= 300 {
			t.Fatalf("%s: %d %s", path, r.Code, r.Body)
		}
	}
	post("/api/roles", map[string]any{"name": "From browser"})
	expect("roles")
	role := a.Config.Get().DefaultRole()
	post("/api/workspace/permission", map[string]any{"enabled": !role.Tools.Enabled, "expected_revision": role.Tools.Revision})
	expect("roles", "settings")
	post("/api/workspace/web-search", map[string]any{"provider": "tavily", "expected_revision": a.Config.Get().EffectiveWebSearch().Revision})
	expect("settings")
}
