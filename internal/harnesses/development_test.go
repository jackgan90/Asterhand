package harnesses

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/devnodes"
)

// Activate is deliberately process-wide. Keep the production service tests in
// a normal process, and exercise development startup and reload in a child.
func TestDevelopmentWorkerPolicy(t *testing.T) {
	const child = "ASTERHAND_TEST_DEV_WORKER_POLICY"
	if os.Getenv(child) != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestDevelopmentWorkerPolicy$", "-test.v")
		cmd.Env = append(os.Environ(), child+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	root := filepath.Join(t.TempDir(), "dev-nodes", "test")
	write := func(name, data string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("nodes.json", `{"schema":1,"count":3,"base_port":31000}`)
	normalHome := t.TempDir()
	self, err := devnodes.Activate(filepath.Join(root, "nodes.json"), "B", true, normalHome)
	if err != nil {
		t.Fatal(err)
	}
	write("B/home/harnesses.json", `{"schema":1,"harnesses":{"codex":{"general_tools_enabled":true,"collab_caller_enabled":true,"desktop_panel_enabled":true,"credential_hash":"unused"}}}`)
	open := func() *Service {
		t.Helper()
		s, err := Open(self.Home, os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		s.DisableVersionProbe = true
		s.CmdRunner = func(context.Context, string, ...string) (string, string, error) {
			t.Fatal("attempted to use an external client for MCP management")
			return "", "", nil
		}
		s.ReconcileManagedOnStartup()
		return s
	}
	s := open()
	t.Run("worker only", func(t *testing.T) { checkDevelopmentIsolation(t, s, normalHome) })
	t.Run("enable and confirm", func(t *testing.T) {
		const enabled = `{"schema":1,"harnesses":{"codex":{"collab_worker_enabled":true}}}`
		write("A/home/harnesses.json", enabled)
		in := UpdatePolicyInput{HarnessID: HarnessCodex, CollabWorkerEnabled: new(true), ManualPath: &os.Args[0]}
		original := s.Status().Revision
		check := func(want ...string) {
			t.Helper()
			_, err := s.UpdatePolicy(in)
			var warning *WorkerConfirmation
			if !errors.As(err, &warning) || !slices.Equal(warning.Nodes, want) {
				t.Fatalf("expected warning for %v, got %v", want, err)
			}
			if s.Status().Revision != original || open().state.Harnesses[HarnessCodex].CollabWorkerEnabled {
				t.Fatal("unconfirmed switch was committed")
			}
			in.ConfirmedNodes = warning.Nodes
		}
		check("A")
		write("C/home/harnesses.json", enabled)
		check("A", "C")
		t.Run("stale confirmation", func(t *testing.T) {
			in.ExpectedRevision = original
			updated, err := s.UpdatePolicy(UpdatePolicyInput{HarnessID: HarnessCodex, ManualPath: &os.Args[0]})
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.UpdatePolicy(in)
			var conflict *core.Error
			if !errors.As(err, &conflict) || conflict.Code != "revision_conflict" {
				t.Fatalf("expected revision conflict after policy edit: %v", err)
			}
			if s.Status().Revision != updated.Revision || open().state.Harnesses[HarnessCodex].CollabWorkerEnabled {
				t.Fatal("stale confirmation changed worker policy")
			}
			in.ExpectedRevision = updated.Revision
		})
		if _, err := s.UpdatePolicy(in); err != nil {
			t.Fatal(err)
		}
		in.ExpectedRevision = ""
		if _, err := s.IsWorkerAccessEnabled(HarnessCodex, AccessWorkspaceWrite); err == nil {
			t.Fatal("enabling a worker also enabled write access")
		}
		if _, err := s.UpdatePolicy(UpdatePolicyInput{HarnessID: HarnessCodex, AllowWorkspaceWrite: new(true)}); err != nil {
			t.Fatal(err)
		}
		s = open()
		if exe, err := s.IsWorkerAccessEnabled(HarnessCodex, AccessWorkspaceWrite); err != nil || exe != os.Args[0] {
			t.Fatalf("reload lost path or write access: %q, %v", exe, err)
		}
		write("A/home/harnesses.json", "broken")
		if _, err := s.UpdatePolicy(UpdatePolicyInput{HarnessID: HarnessCodex, CollabWorkerEnabled: new(false)}); err != nil {
			t.Fatal("other node's configuration prevented revocation", err)
		}
		if _, err := s.UpdatePolicy(in); err == nil {
			t.Fatal("unknown shared state silently allowed enable")
		}
	})
}

func checkDevelopmentIsolation(t *testing.T, s *Service, normalHome string) {
	for _, st := range []StatusView{s.Status(), s.WorkerViews()} {
		for _, h := range st.Harnesses {
			if h.Capabilities.CallerManaged || h.Capabilities.SupportsCaller || h.MCPConfigPath != "" ||
				h.MCPDesired || h.CallerCredentialActive || h.GeneralToolsEnabled || h.CollabCallerEnabled || h.DesktopPanelEnabled {
				t.Fatalf("caller settings exposed for %s", h.ID)
			}
		}
	}
	for _, in := range []UpdatePolicyInput{
		{GeneralToolsEnabled: new(true)}, {CollabCallerEnabled: new(true)}, {DesktopPanelEnabled: new(true)},
		{ReconcileMCP: true}, {TakeOverConflict: true},
	} {
		in.HarnessID = HarnessCodex
		in.CollabWorkerEnabled = new(true)
		if _, err := s.UpdatePolicy(in); err == nil {
			t.Fatal("accepted mixed MCP and worker update")
		}
	}
	if _, err := s.IssueCallerCredential(HarnessCodex); err == nil {
		t.Fatal("issued caller credentials")
	}
	if _, err := s.RevokeCallerCredential(HarnessCodex); err == nil {
		t.Fatal("allowed caller credential management")
	}
	for _, home := range []string{normalHome, devnodes.Candidates()[0].Home} {
		if err := os.MkdirAll(home, 0700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.ResolveWorkspace(home, AccessReadOnly); err == nil {
			t.Fatal("accepted another node's home as a worker workspace")
		}
	}
}
