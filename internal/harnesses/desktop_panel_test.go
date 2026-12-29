package harnesses

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/automation/core"
)

func TestDesktopPanelPreferenceAndCallerPermissions(t *testing.T) {
	for _, tc := range []struct {
		id         string
		wantReview bool
	}{
		{id: HarnessCodex, wantReview: true},
		{id: HarnessAntigravity, wantReview: false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			home := t.TempDir()
			// Simulate an upgrade with a pre-existing worker and no panel preference.
			old := `{"schema":1,"harnesses":{"` + tc.id + `":{"id":"` + tc.id + `","collab_worker_enabled":true}}}`
			if err := os.WriteFile(filepath.Join(home, "harnesses.json"), []byte(old), 0600); err != nil {
				t.Fatal(err)
			}
			s := isolatedService(t, home, os.Args[0])
			view, _ := s.Get(tc.id)
			if view.DesktopPanelEnabled || !view.CollabWorkerEnabled {
				t.Fatalf("unexpected upgraded settings: %+v", view)
			}
			if !view.Capabilities.SupportsDesktopPanel || view.Capabilities.SupportsDesktopPanelReview != tc.wantReview {
				t.Fatalf("unexpected panel capabilities for %s: %+v", tc.id, view.Capabilities)
			}
			update := func(input UpdatePolicyInput) {
				t.Helper()
				input.HarnessID = tc.id
				if _, err := s.UpdatePolicy(input); err != nil {
					t.Fatal(err)
				}
			}
			update(UpdatePolicyInput{DesktopPanelEnabled: new(true)})
			s = isolatedService(t, home, os.Args[0])
			if view, _ := s.Get(tc.id); !view.DesktopPanelEnabled || !view.CollabWorkerEnabled ||
				view.GeneralToolsEnabled || view.CollabCallerEnabled || view.CallerCredentialActive || view.MCPDesired {
				t.Fatalf("saving a display preference changed access: %+v", view)
			}
			update(UpdatePolicyInput{CollabCallerEnabled: new(true)})
			token, err := s.CallerTokenForTest(tc.id)
			if err != nil {
				t.Fatal(err)
			}
			auth := func(panel, caller, general bool) core.Principal {
				t.Helper()
				p, ok, err := s.AuthenticateCaller(token)
				if err != nil || !ok || p.DesktopPanelEnabled != panel ||
					p.AllowsToolset(core.ToolsetCollab) != caller || p.AllowsToolset(core.ToolsetGeneral) != general {
					t.Fatalf("incorrect effective access: %+v, ok=%v err=%v", p, ok, err)
				}
				return p
			}
			before := auth(true, true, false)
			update(UpdatePolicyInput{DesktopPanelEnabled: new(false)})
			after := auth(false, true, false)
			if before.CollabCallerEpoch != after.CollabCallerEpoch {
				t.Fatal("disabling the panel revoked the regular caller")
			}
			update(UpdatePolicyInput{GeneralToolsEnabled: new(true), DesktopPanelEnabled: new(true)})
			auth(true, true, true)
			update(UpdatePolicyInput{CollabCallerEnabled: new(false)})
			auth(false, false, true)
			update(UpdatePolicyInput{CollabCallerEnabled: new(true)})
			auth(true, true, true)
		})
	}
}

func TestDesktopPanelOnlyAcceptsSupportedHostsAndServerAuthentication(t *testing.T) {
	s := isolatedService(t, t.TempDir(), os.Args[0])
	for _, id := range []string{HarnessClaudeCode, HarnessDeepSeek} {
		_, err := s.UpdatePolicy(UpdatePolicyInput{
			HarnessID: id, CollabCallerEnabled: new(true), DesktopPanelEnabled: new(true),
		})
		if err == nil {
			t.Fatalf("accepted unsupported panel on %s", id)
		}
		if h, _ := s.Get(id); h.DesktopPanelEnabled || h.CollabCallerEnabled || h.CallerCredentialActive {
			t.Fatalf("partially applied rejected update for %s", id)
		}
	}
	var p core.Principal
	if err := json.Unmarshal([]byte(`{"desktop_panel_enabled":true,"DesktopPanelEnabled":true}`), &p); err != nil || p.DesktopPanelEnabled {
		t.Fatalf("invalid handling of a client-supplied panel flag: enabled=%v err=%v", p.DesktopPanelEnabled, err)
	}
}
