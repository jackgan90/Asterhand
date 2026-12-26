package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/localcommands"
)

func TestAutomationCoverage(t *testing.T) {
	var manifest struct {
		Version int `json:"api_version"`
		Groups  []struct {
			ID         string   `json:"id"`
			Operations []string `json:"operations"`
			Tests      []string `json:"tests"`
		} `json:"groups"`
	}
	root := filepath.Join("..", "..")
	b, err := os.ReadFile(filepath.Join(root, "contracts", "automation-coverage.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(b, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version != 1 {
		t.Fatal("unsupported manifest")
	}
	names := map[string]string{}
	for _, group := range manifest.Groups {
		for _, name := range group.Operations {
			if names[name] != "" {
				t.Fatal("duplicate coverage", name)
			}
			names[name] = group.ID
		}
		for _, file := range group.Tests {
			if _, err := os.Stat(filepath.Join(root, file)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, d := range AutomationDefinitions() {
		if strings.HasPrefix(d.Name, "tasks_") {
			t.Errorf("retired task operation %s is still public", d.Name)
		}
		if names[d.Name] == "" {
			t.Errorf("operation %s lacks coverage and validation evidence", d.Name)
		}
		delete(names, d.Name)
		if d.Schema["type"] != "object" || d.OutputSchema["type"] != "object" {
			t.Errorf("%s lacks shared schemas", d.Name)
		}
		data, ok := d.OutputSchema["properties"].(map[string]any)["data"].(map[string]any)
		if !ok || len(data) == 0 {
			t.Errorf("%s lacks an explicit result schema", d.Name)
		}
		if d.ScopeFamily == "" {
			t.Errorf("%s lacks an explicit declarative ScopeFamily", d.Name)
		}
		if (automation.DefaultTimeoutPolicy(d.Name) != nil) != (d.TimeoutPolicy != nil) {
			t.Errorf("%s client/server TimeoutPolicy registration mismatch", d.Name)
		}
	}
	reconcilable := map[string]bool{
		"node_chat_send": true, "roles_create": true, "drafts_commit": true, "settings_patch": true,
		"workspace_files_mutate": true, "workspace_versions_restore": true, "workspace_operations_resolve": true,
		"conversations_create": true, "conversations_send": true, "workers_create": true, "workers_send": true,
		"diagnostics_run": true, "batches_submit": true, "settings_desktop_shortcut": true, "settings_auto_start": true,
	}
	for _, d := range AutomationDefinitions() {
		if reconcilable[d.Name] && d.Reconciler == nil {
			t.Errorf("%s missing declarative Reconciler", d.Name)
		}
		if !reconcilable[d.Name] && d.Reconciler != nil {
			t.Errorf("%s unexpectedly registered a Reconciler", d.Name)
		}
	}
	for name := range names {
		t.Errorf("coverage advertises missing operation %s", name)
	}
	// Enforce that every canonical automation operation name directly matches
	// ^[a-zA-Z0-9_-]+$ (no dots or illegal chars) so CLI, HTTP, and all MCP
	// clients share identical tool names without boundary translation.
	for _, d := range AutomationDefinitions() {
		if d.Name == "" {
			t.Errorf("empty operation name")
			continue
		}
		for i := 0; i < len(d.Name); i++ {
			c := d.Name[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
				t.Errorf("operation name %q contains invalid character %q; only [a-zA-Z0-9_-] is allowed", d.Name, c)
				break
			}
		}
	}
}

func TestCommandAndGraphSchemasAreSelfDescribing(t *testing.T) {
	defs := AutomationDefinitions()
	if server := automation.NewMCPServer(nil, automation.Principal{Roles: []string{"read", "edit", "execute"}}, defs); server == nil {
		t.Fatal("failed to construct MCP server with enriched schemas")
	}
	byName := map[string]automation.Definition{}
	for _, d := range defs {
		byName[d.Name] = d
	}
	for _, op := range []string{"commands_create", "commands_patch", "commands_validate", "commands_run", "logs_read"} {
		if _, ok := byName[op]; !ok {
			t.Fatalf("missing definition %s", op)
		}
	}
	createText := string(compactResult(byName["commands_create"].Schema))
	for _, want := range []string{
		"^[A-Za-z][A-Za-z0-9_-]{0,63}$",
		"^[a-zA-Z0-9_-]{16,64}$",
		"0..16 aliases",
		"max 8 active instances per command, 32 node-wide",
		"0..8000",
		"1..16",
		".bat, .cmd, or .ps1",
		"non-breakaway Job object",
		"only 'abort'",
	} {
		if !strings.Contains(createText, want) {
			t.Fatalf("commands_create schema missing %q", want)
		}
	}
	validateOut := string(compactResult(byName["commands_validate"].OutputSchema))
	if !strings.Contains(validateOut, "empty string on unsaved commands_validate output") {
		t.Fatalf("commands_validate output schema missing empty id/revision note")
	}
	n := newNode(t, &fakeExecutor{})
	a := n.app
	_, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"commands": {"*"}})
	valid := automation.CommandValidate{Candidate: automation.CommandInput{Name: "valid_cmd", Graph: apiTestGraph(filepath.Join(t.TempDir(), "missing.ps1"))}}
	reply := testAutomationCall(a, token, "commands_validate", "", valid)
	if reply.Error != nil {
		t.Fatalf("expected valid candidate, got %v", reply.Error)
	}
	shortID := localcommands.Command{Name: "short_id", Graph: apiTestGraph(filepath.Join(t.TempDir(), "missing.ps1"))}
	shortID.Graph.Nodes[1].ID = "short"
	badIDReply := testAutomationCall(a, token, "commands_validate", "", automation.CommandValidate{Candidate: automation.CommandInput{Name: shortID.Name, Graph: shortID.Graph}})
	if badIDReply.Error == nil || badIDReply.Error.MessageKey != "err.graph.identity" || !strings.Contains(badIDReply.Error.Message, "16") {
		t.Fatalf("unexpected identity validation error: %+v", badIDReply.Error)
	}
	badStart := apiTestGraph(filepath.Join(t.TempDir(), "missing.ps1"))
	badStart.Nodes[0].Script = filepath.Join(t.TempDir(), "x.ps1")
	badStartReply := testAutomationCall(a, token, "commands_validate", "", automation.CommandValidate{Candidate: automation.CommandInput{Name: "bad_start", Graph: badStart}})
	if badStartReply.Error == nil || badStartReply.Error.MessageKey != "err.graph.node" || !strings.Contains(badStartReply.Error.Message, "start/script/end") {
		t.Fatalf("unexpected node validation error: %+v", badStartReply.Error)
	}
}
