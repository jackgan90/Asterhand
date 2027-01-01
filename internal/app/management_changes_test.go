package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestManagementResponseDistinguishesStatusFromFailure(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	var replies []ipc.Message
	p := managementPage{app: a, send: func(m ipc.Message) error {
		replies = append(replies, m)
		if len(m.Payload) > ipc.MaxMessageBytes {
			return ipc.ErrTooLarge
		}
		return nil
	}}
	for _, op := range []string{"desktop.settings_get", "desktop.capture_get", "diagnostics.get"} {
		req := ipc.Message{Type: ipc.Request, ID: "id", Op: op}
		data := map[string]string{"error": "conflict", "error_key": "err.management.busy"}
		p.respond(req, data, nil)
		p.respond(req, nil, i18n.Err("err.management.busy"))
		if replies[0].Failed || !bytes.Equal(replies[0].Payload, compactResult(data)) || !replies[1].Failed {
			t.Fatalf("incorrect response flags for %s", op)
		}
		replies = nil
	}
	p.respond(ipc.Message{Type: ipc.Request, ID: "id", Op: "node.info"}, make([]byte, ipc.MaxMessageBytes), nil)
	if len(replies) != 2 || !replies[1].Failed || !bytes.Contains(replies[1].Payload, []byte("err.management.reply_limit")) {
		t.Fatal("missing oversized response failure")
	}
}

func TestManagementWorkspaceFailureParity(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	for _, tc := range []struct {
		err    error
		code   string
		status int
	}{
		{conversation.FailKey("busy", "err.workspace.busy"), "busy", 409},
		{conversation.FailKey("revision_conflict", "err.workspace.conflict"), "revision_conflict", 409},
		{&workspace.Error{Code: "busy"}, "busy", 409},
		{conversation.FailKey("invalid_request", "err.web_search.invalid_settings"), "invalid_request", 400},
	} {
		got := a.managementFailure(ipc.Message{Op: "workspace.permission_save"}, tc.err)
		if got["code"] != tc.code || got["status"] != tc.status || got["error_key"] == nil {
			t.Fatalf("%s: %+v", tc.code, got)
		}
	}
	// An unkeyed service error still uses the desktop's localized fallback.
	failure := a.managementFailure(ipc.Message{Op: "workspace.permission_save"}, &conversation.Error{Code: "busy", Message: "internal detail"})
	if failure["status"] != 409 || failure["error_key"] != "err.management.failed" {
		t.Fatal(failure)
	}
	raw := json.RawMessage(`{"expected_revision":"stale","provider":"builtin"}`)
	w := httptest.NewRecorder()
	a.workspaceWebSearchAPI(w, httptest.NewRequest("POST", "/api/workspace/web-search", bytes.NewReader(raw)))
	_, err := managementDomainCall(t, a, "workspace.web_search_save", raw)
	if err == nil {
		t.Fatal("stale search revision accepted")
	}
	got := a.managementFailure(ipc.Message{Op: "workspace.web_search_save"}, err)
	var body map[string]any
	if json.Unmarshal(w.Body.Bytes(), &body) != nil || w.Code != 409 || got["status"] != w.Code || got["code"] != "revision_conflict" || got["code"] != body["code"] || got["error_key"] != body["message_key"] {
		t.Fatalf("%d %v %+v", w.Code, body, got)
	}
}

func TestManagementInvalidatesOnlyWrittenDomains(t *testing.T) {
	var changed []string
	p := managementPage{send: func(m ipc.Message) error {
		var v struct{ Domain string }
		if m.Type != ipc.Changed || json.Unmarshal(m.Payload, &v) != nil {
			t.Fatal("bad change")
		}
		changed = append(changed, v.Domain)
		return nil
	}}
	for _, op := range []string{"commands.open_logs", "commands.stop", "commands.stop_all", "commands.state", "desktop.record_start", "desktop.record_poll", "desktop.record_cancel", "desktop.hotkey_check", "diagnostics.run", "commands.pick_script", "harnesses.policy_save"} {
		p.invalidate(ipc.Message{Op: op})
		if len(changed) != 0 {
			t.Fatalf("%s invalidated %v", op, changed)
		}
	}
	for _, op := range []string{"commands.save", "commands.delete", "commands.delete_batch", "commands_patch", "commands_create"} {
		m := ipc.Message{Op: op}
		if op == "commands_patch" || op == "commands_create" {
			m.Op = "automation.human_call"
			m.Payload = compactResult(humanCallInput{Name: op})
		}
		p.invalidate(m)
		if len(changed) != 1 || changed[0] != "commands" {
			t.Fatalf("%s invalidated %v", op, changed)
		}
		changed = nil
	}
}

// Use the actual live page subscription. Each write must wake it without a
// subsequent browser poll or an unrelated change to another domain.
func observeManagementChanges(t *testing.T, a *App) func(...string) {
	t.Helper()
	events := make(chan ipc.Message, 64)
	w, err := a.connectManagement(model.ID(), func(m ipc.Message) error { events <- m; return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return func(domains ...string) {
		t.Helper()
		pending := map[string]bool{}
		for _, d := range domains {
			pending[d] = true
		}
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for len(pending) > 0 {
			select {
			case msg := <-events:
				var v struct{ Domain string }
				if msg.Type != ipc.Changed || json.Unmarshal(msg.Payload, &v) != nil {
					t.Fatal("expected change")
				}
				delete(pending, v.Domain)
			case <-timer.C:
				t.Fatalf("missing desktop refresh for %v", pending)
			}
		}
	}
}

func TestManagementExternalCommandAndSettingsChanges(t *testing.T) {
	a, token := captureSettingsNode(t)
	expect := observeManagementChanges(t, a)
	graph := apiTestGraph(filepath.Join(t.TempDir(), "fixture.ps1"))
	command := commandSaveInput{Command: localcommands.Command{Name: "webchange", Graph: graph}, Operation: operations.NewID(time.Now())}
	w := httptest.NewRecorder()
	a.commandsAPI(w, httptest.NewRequest("POST", "/api/local-commands", bytes.NewReader(compactResult(command))))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	expect("commands")
	_, writer := grantTestAutomation(t, a, []string{"edit"}, map[string][]string{"commands": {"*"}})
	result := testAutomationCall(a, writer, "commands_create", operations.NewID(time.Now()), automation.CommandInput{Name: "external", Graph: graph})
	if result.Error != nil {
		t.Fatal(result.Error)
	}
	expect("commands")
	before := a.Input.Status().Desired
	result = testAutomationCall(a, token, "settings_patch", operations.NewID(time.Now()), map[string]any{"settings": "desktop", "expected_revision": before.Revision, "enabled": !before.Enabled})
	if result.Error != nil {
		t.Fatal(result.Error)
	}
	expect("settings")
	if a.Input.Status().Desired.Enabled == before.Enabled {
		t.Fatal("desktop change missing")
	}
	a.notifyRefresh()
	expect("nodes", "settings", "commands", "roles", "harnesses")
}

func TestManagementExternalHarnessChange(t *testing.T) {
	n, _, _ := setupM1WorkerNode(t, &stubWorkerAdapter{})
	expect := observeManagementChanges(t, n.app)
	body := compactResult(map[string]any{"harness_id": "codex", "collab_worker_enabled": false, "expected_revision": n.app.Harnesses.Status().Revision})
	w := httptest.NewRecorder()
	n.app.harnessesAPI(w, httptest.NewRequest(http.MethodPost, "/api/harnesses/policy", bytes.NewReader(body)))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	expect("harnesses")
}

func TestManagementHarnessPolicySaveDoesNotSelfInvalidate(t *testing.T) {
	n, _, _ := setupM1WorkerNode(t, &stubWorkerAdapter{})
	messages := make(chan ipc.Message, 8)
	page, err := n.app.connectManagement(model.ID(), func(m ipc.Message) error {
		messages <- m
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	body := compactResult(map[string]any{
		"harness_id":            "codex",
		"collab_worker_enabled": false,
		"expected_revision":     n.app.Harnesses.Status().Revision,
	})
	page.Handle(ipc.Message{Type: ipc.Request, ID: "policy-1", Op: "harnesses.policy_save", Payload: body})
	page.Close()
	close(messages)
	var responses, changes int
	for msg := range messages {
		switch msg.Type {
		case ipc.Response:
			responses++
			if msg.ID != "policy-1" || msg.Failed || !bytes.Contains(msg.Payload, []byte(`"active_turns"`)) {
				t.Fatalf("unexpected policy response: %+v %s", msg, string(msg.Payload))
			}
		case ipc.Changed:
			changes++
		}
	}
	if responses != 1 || changes != 0 {
		t.Fatalf("expected 1 response and 0 self-invalidations, got responses=%d changes=%d", responses, changes)
	}
}
