package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigV1ToV2LosslessMigrationPreservesPeerListenAndTools(t *testing.T) {
	home := t.TempDir()
	v1 := `{
  "peer_protocol": 2,
  "node_id": "NODE_LEGACY_001",
  "name": "LivingRoomPC",
  "web_listen": "127.0.0.1:17432",
  "peer_listen": "100.64.0.10:17433",
  "endpoint": "https://100.64.0.10:17433",
  "llm": {"provider": "deepseek", "model": "deepseek/deepseek-flash", "credential_ref": "deepseek"},
  "local_runtime_tools": {
    "enabled": false,
    "revision": "user-disabled-rev",
    "execution_mode": "turbo",
    "trust_revision": "user-trust-rev",
    "trust_rules": [
      {"id": "r1", "kind": "folder", "pattern": "D:\\Work", "action": "allow", "label": "Work"}
    ],
    "web_search": {
      "provider": "tavily",
      "revision": "ws-rev-1",
      "credential_refs": {"tavily": "web_search_tavily_abc123"}
    }
  }
}`
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(v1), 0600); err != nil {
		t.Fatal(err)
	}
	mgr, err := Open(home)
	if err != nil {
		t.Fatalf("Open v1 failed: %v", err)
	}
	got := mgr.Get()
	if got.ConfigVersion != CurrentConfigVersion {
		t.Fatalf("ConfigVersion = %d, want %d", got.ConfigVersion, CurrentConfigVersion)
	}
	if got.PeerProtocol != CurrentPeerProtocol {
		t.Fatalf("PeerProtocol = %d, want %d", got.PeerProtocol, CurrentPeerProtocol)
	}
	// CRITICAL: PeerListen and Endpoint MUST survive v1->v2 / PeerProtocol 2->4 upgrade!
	if got.PeerListen != "100.64.0.10:17433" || got.Endpoint != "https://100.64.0.10:17433" {
		t.Fatalf("PeerListen/Endpoint wiped during upgrade: %q / %q", got.PeerListen, got.Endpoint)
	}
	if len(got.Roles) != 1 || got.Roles[0].ID != DefaultRoleID || !got.Roles[0].NameDefault {
		t.Fatalf("unexpected migrated roles: %+v", got.Roles)
	}
	defTools := got.DefaultRole().Tools
	if defTools.Enabled != false || defTools.Revision != "user-disabled-rev" ||
		defTools.ExecutionMode != ExecutionModeTurbo || defTools.TrustRevision != "user-trust-rev" ||
		len(defTools.TrustRules) != 1 || defTools.TrustRules[0].ID != "r1" {
		t.Fatalf("default role tools lost during migration: %+v", defTools)
	}
	ws := got.EffectiveWebSearch()
	if ws.Provider != "tavily" || ws.Revision != "ws-rev-1" || ws.CredentialRefs["tavily"] != "web_search_tavily_abc123" {
		t.Fatalf("web search lost during migration: %+v", ws)
	}
	// Disk config.json should now omit legacy local_runtime_tools and have config_version=2
	rawDisk, err := os.ReadFile(filepath.Join(home, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawDisk), "local_runtime_tools") {
		t.Fatalf("migrated v2 config.json still persisted legacy local_runtime_tools:\n%s", rawDisk)
	}
	// Idempotent reopen preserves everything
	reopened, err := Open(home)
	if err != nil {
		t.Fatalf("reopen v2 failed: %v", err)
	}
	if reopened.Get().DefaultRole().Tools.Revision != "user-disabled-rev" || reopened.Get().PeerListen != "100.64.0.10:17433" {
		t.Fatalf("reopen drifted: %+v", reopened.Get())
	}
}

func TestConfigV1PeerProtocolBelow2StillClearsLegacyListen(t *testing.T) {
	home := t.TempDir()
	v0 := `{"peer_protocol": 1, "node_id": "N1", "peer_listen": "100.64.0.10:17433", "endpoint": "https://100.64.0.10:17433"}`
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(v0), 0600); err != nil {
		t.Fatal(err)
	}
	mgr, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	if mgr.Get().PeerListen != "" || mgr.Get().Endpoint != "" {
		t.Fatalf("PeerProtocol<2 guard failed to clear old listener: %+v", mgr.Get())
	}
}

func TestConfigV2CorruptRolesRejectedNeverRecreated(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"empty roles", `{"config_version": 2, "node_id": "N1", "roles": []}`},
		{"missing default", `{"config_version": 2, "node_id": "N1", "roles": [{"id": "r_0123456789abcdef", "name": "Coach", "revision": "rev1"}]}`},
		{"archived default", `{"config_version": 2, "node_id": "N1", "roles": [{"id": "default", "name": "助手", "archived": true, "revision": "rev1"}]}`},
		{"invalid role id", `{"config_version": 2, "node_id": "N1", "roles": [{"id": "default", "name": "助手", "revision": "rev1"}, {"id": "BadID!", "name": "Coach", "revision": "rev2"}]}`},
		{"newer config version", `{"config_version": 99, "node_id": "N1"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(tc.raw), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := Open(home)
			if err == nil {
				t.Fatalf("expected error for corrupt v2 config (%s), got nil", tc.name)
			}
			if tc.name == "newer config version" {
				if !errors.Is(err, ErrConfigVersionNewer) {
					t.Fatalf("got %v, want ErrConfigVersionNewer", err)
				}
			} else if !errors.Is(err, ErrRolesCorrupt) {
				t.Fatalf("got %v, want ErrRolesCorrupt", err)
			}
		})
	}
}

func TestRoleNameValidationAndDefaultReservation(t *testing.T) {
	for _, valid := range []string{"英语老师", "Math Coach", "Alice-2", "A"} {
		if got, err := ValidateRoleName("  " + valid + "  "); err != nil || got != valid {
			t.Fatalf("ValidateRoleName(%q) = (%q, %v), want (%q, nil)", valid, got, err, valid)
		}
	}
	for _, invalid := range []string{
		"",
		"   ",
		strings.Repeat("a", MaxRoleNameRunes+1),
		"Line1\nLine2",
		"Ctrl\x07Name",
		"Bidi\u202eName",
		"_Alice_",
		"*Bob*",
		"`Code`",
		"Has`Backtick",
		"[Click](https://example.com)",
		"not set yet",
		"  (Pick Something You Like) ",
		"NOT SET YET",
	} {
		if _, err := ValidateRoleName(invalid); !errors.Is(err, ErrRoleNameInvalid) {
			t.Fatalf("ValidateRoleName(%q) = %v, want ErrRoleNameInvalid", invalid, err)
		}
	}

	// Default role reservation when NameDefault == true
	roles := []RoleConfig{
		{ID: DefaultRoleID, Name: "助手", NameDefault: true},
		{ID: "r_0123456789abcdef", Name: "English Coach", Archived: false},
		{ID: "r_fedcba9876543210", Name: "Old Coach", Archived: true},
	}
	if err := CheckRoleNameUnique(roles, "", "Assistant"); !errors.Is(err, ErrRoleNameConflict) {
		t.Fatalf("expected reserved English default name conflict, got %v", err)
	}
	if err := CheckRoleNameUnique(roles, "", "助手"); !errors.Is(err, ErrRoleNameConflict) {
		t.Fatalf("expected reserved Chinese default name conflict, got %v", err)
	}
	if err := CheckRoleNameUnique(roles, "", "english coach"); !errors.Is(err, ErrRoleNameConflict) {
		t.Fatalf("expected case-insensitive active role conflict, got %v", err)
	}
	// Archived role name may be reused by a new active role
	if err := CheckRoleNameUnique(roles, "", "Old Coach"); err != nil {
		t.Fatalf("archived role name should not block active role: %v", err)
	}
	// Once default role is manually renamed (NameDefault=false), "Assistant" is released
	roles[0].NameDefault = false
	roles[0].Name = "管家"
	if err := CheckRoleNameUnique(roles, "", "Assistant"); err != nil {
		t.Fatalf("expected released default name after NameDefault=false, got %v", err)
	}
}

func TestRoleDeepCopyAndAgentIDMapping(t *testing.T) {
	mgr, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.UpdateRoleTrust(DefaultRoleID, func(cur RoleToolPolicy) (RoleToolPolicy, error) {
		cur.TrustRules = []TrustRule{{ID: "r1", Kind: "folder", Pattern: `D:\A`, Action: "allow"}}
		return cur, nil
	}); err != nil {
		t.Fatal(err)
	}
	snap := mgr.Get()
	snap.Roles[0].Name = "MUTATED"
	snap.Roles[0].Tools.TrustRules[0].Pattern = "MUTATED"
	fresh := mgr.Get()
	if fresh.Roles[0].Name == "MUTATED" || fresh.Roles[0].Tools.TrustRules[0].Pattern == "MUTATED" {
		t.Fatalf("Manager.Get() aliased Roles or TrustRules: %+v", fresh.Roles)
	}

	id := NewRoleID(nil)
	if !ValidRoleID(id) || len(id) != 18 {
		t.Fatalf("invalid generated role ID: %q", id)
	}
	agentID, ok := OpenClawAgentIDForRole(id)
	if !ok || agentID != "role_"+id || len(agentID) != 23 {
		t.Fatalf("unexpected OpenClaw agentID: %q (%v)", agentID, ok)
	}
	back, ok := RoleIDForOpenClawAgent(agentID)
	if !ok || back != id {
		t.Fatalf("round-trip RoleIDForOpenClawAgent failed: %q (%v)", back, ok)
	}
	if aid, ok := OpenClawAgentIDForRole(DefaultRoleID); !ok || aid != "main" {
		t.Fatalf("default agent mapping failed: %q (%v)", aid, ok)
	}
	if raw, err := json.Marshal(fresh); err != nil || !strings.Contains(string(raw), `"config_version":2`) {
		t.Fatalf("unexpected v2 json: %s (%v)", raw, err)
	}

	// R5-P3-2: Config.RolesRevision advances on catalog changes (create/rename/desc/archive/delete)
	// and stays unchanged on non-catalog edits (persona, model override, tools).
	rev0 := mgr.Get().RolesRevision
	if rev0 == "" {
		t.Fatal("expected initial RolesRevision to be populated")
	}
	// Non-catalog edit (persona) -> RolesRevision MUST stay unchanged.
	if _, err := mgr.Update(func(c Config) (Config, error) {
		c.Roles[0].Persona = "only persona changed"
		return c, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := mgr.Get().RolesRevision; got != rev0 {
		t.Fatalf("R5-P3-2: persona-only edit must not change RolesRevision (%q -> %q)", rev0, got)
	}
	// Catalog edit (add role) -> RolesRevision MUST change.
	if _, err := mgr.Update(func(c Config) (Config, error) {
		c.Roles = append(c.Roles, RoleConfig{ID: "r_00000000000000aa", Name: "新角色", Revision: "rev-new"})
		return c, nil
	}); err != nil {
		t.Fatal(err)
	}
	rev1 := mgr.Get().RolesRevision
	if rev1 == rev0 {
		t.Fatalf("R5-P3-2: adding a role must advance RolesRevision (stuck at %q)", rev0)
	}
	// Catalog edit (archive role) -> RolesRevision MUST change again.
	if _, err := mgr.Update(func(c Config) (Config, error) {
		c.Roles[len(c.Roles)-1].Archived = true
		return c, nil
	}); err != nil {
		t.Fatal(err)
	}
	if rev2 := mgr.Get().RolesRevision; rev2 == rev1 {
		t.Fatalf("R5-P3-2: archiving a role must advance RolesRevision (stuck at %q)", rev1)
	}
}

func TestConfigV2PersistsV4AndKeepsListener(t *testing.T) {
	home := t.TempDir()
	m, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg := m.Get()
	cfg.PeerProtocol = 3
	cfg.PeerListen = "100.64.0.10:17433"
	cfg.Endpoint = "https://" + cfg.PeerListen
	if err = m.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(home); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var persisted Config
	if err = json.Unmarshal(data, &persisted); err != nil || persisted.PeerProtocol != 4 || persisted.Endpoint != cfg.Endpoint || persisted.PeerListen != cfg.PeerListen {
		t.Fatal("v2 upgrade", err)
	}
}
