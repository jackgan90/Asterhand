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
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/llm"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func TestManagementSettingsStayOnHumanServices(t *testing.T) {
	a, _ := captureSettingsNode(t)
	baseline := nodeSettingsRevision(a.Config.Get())
	before := a.Input.CaptureStatus().Desired
	for _, tc := range []struct {
		op    string
		input any
	}{
		{"settings.save", map[string]string{"name": "unexpected"}},
		{"desktop.capture_save", map[string]bool{"hide_chat": false}},
		{"automation.human_call", map[string]any{"operation": "roles_create", "arguments": map[string]string{"name": "unexpected"}}},
		{"files.pick", map[string]string{"path": "fake.txt"}},
		{"commands.pick_script", map[string]string{"path": "fake.ps1"}},
		{"shell.open_dir", map[string]string{"directory": "../"}},
	} {
		if _, err := managementDomainCall(t, a, tc.op, tc.input); err == nil {
			t.Fatalf("accepted %s", tc.op)
		}
	}
	if err := os.WriteFile(filepath.Join(a.Config.Home, "startup.log"), []byte("started"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"data", "logs"} {
		got, err := managementDirectory(a.Config.Home, dir)
		if _, statErr := os.Stat(filepath.Join(got, "startup.log")); got != a.Config.Home || statErr != nil || err != nil {
			t.Fatal("unexpected folder selection", dir, err)
		}
	}
	for _, args := range []map[string]any{
		{"settings": "capture", "expected_revision": before.Revision, "hide_chat": !before.HideChat},
		{"settings": "node", "expected_revision": baseline, "name": "management_settings"},
	} {
		id := operations.NewID(time.Now())
		data := domainResult(t, a, "automation.human_call", map[string]any{"operation": "settings_patch", "operation_id": id, "arguments": args})
		response := data.(automation.Response)
		if response.Error != nil || response.Receipt == nil || response.Receipt.Actor != automation.ManagementActor || response.Receipt.State != "completed" {
			t.Fatal(args["settings"], response.Error)
		}
	}
	if a.Config.Get().Name != "management_settings" || a.Input.CaptureStatus().Desired.HideChat == before.HideChat {
		t.Fatal("settings did not reach the shared services")
	}
	key := model.ID()
	for _, in := range []map[string]any{{"key": key}, {"delete": true}} {
		result := domainResult(t, a, "settings.save_credential", in)
		settings := domainResult(t, a, "settings.get", struct{}{})
		if bytes.Contains(compactResult(result), []byte(key)) || bytes.Contains(compactResult(settings), []byte(key)) {
			t.Fatal("credential exposed")
		}
		stored, err := a.Config.Key()
		if in["delete"] == true && err == nil || in["delete"] == nil && (err != nil || stored != key) {
			t.Fatal("credential change missing")
		}
	}
}

func TestManagementRecordingOwnershipEndsWithPage(t *testing.T) {
	a, _ := captureSettingsNode(t)
	open := func() *managementPage {
		t.Helper()
		w, err := a.connectManagement(model.ID(), func(ipc.Message) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(w.Close)
		return w.(*managementPage)
	}
	first, second := open(), open()
	page := model.ID()
	read := func(p *managementPage, op, id string) (string, error) {
		input := map[string]string{"page_id": page}
		if id != "" {
			input["recording_id"] = id
		}
		data, err := a.managementRequest(p.ctx, ipc.Message{ID: "record", Type: ipc.Request, Op: op, Payload: compactResult(input)})
		if err != nil {
			return "", err
		}
		var result struct {
			ID string `json:"recording_id"`
		}
		if json.Unmarshal(compactResult(data), &result) != nil || result.ID == "" {
			t.Fatal("missing recording id")
		}
		return result.ID, nil
	}
	id, err := read(first, "desktop.record_start", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = read(second, "desktop.record_cancel", id); err == nil {
		t.Fatal("recording cancelled by another session")
	}
	if _, err = read(first, "desktop.record_poll", id); err != nil {
		t.Fatal(err)
	}
	first.Close()
	id, err = read(second, "desktop.record_start", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = read(second, "desktop.record_cancel", id); err != nil {
		t.Fatal(err)
	}
}

func TestManagementGroupAdmissionBeforeDecoding(t *testing.T) {
	a, _ := newRawTestApp(t, "")
	t.Cleanup(func() { _ = a.Close() })
	if _, err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"group.join", "group.create", "group.discover", "group.join_decision"} {
		_, err := managementDomainCall(t, a, op, map[string]string{"code": "retired"})
		if key, _, _ := i18n.ErrorDetails(err); key != "err.app.peer_listen_disabled" {
			t.Fatalf("%s: expected listener status, got %q", op, key)
		}
	}
}

func TestManagementSettingsHomeMatchesHTTP(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	desktop := domainResult(t, a, "settings.get", struct{}{})
	response := httptest.NewRecorder()
	a.settings(response, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	if response.Code != http.StatusOK {
		t.Fatal(response.Code)
	}
	for _, body := range [][]byte{compactResult(desktop), response.Body.Bytes()} {
		var settings struct {
			Home   string `json:"home"`
			Config struct {
				NodeID string `json:"node_id"`
			} `json:"config"`
		}
		if err := json.Unmarshal(body, &settings); err != nil {
			t.Fatal(err)
		}
		if settings.Home != a.Config.Home || settings.Config.NodeID != a.Config.Get().NodeID || bytes.Contains(body, []byte(`"protected_roots"`)) {
			t.Fatal("wrong node directory, node identity or unexpected protected paths in settings")
		}
	}
}

func TestManagementRoleDefaultsFollowNodeModelChanges(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	before := a.Config.Get()
	provider, err := llm.Resolve(before.LLM.Provider)
	if err != nil {
		t.Fatal(err)
	}
	var other string
	for _, model := range provider.Describe().Models {
		if model != before.LLM.Model {
			other = model
			break
		}
	}
	if other == "" {
		t.Fatal("fixture requires two models")
	}
	_, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {before.NodeID}})
	update := func(patch automation.SettingsPatch) {
		t.Helper()
		patch.Settings, patch.Revision = "node", nodeSettingsRevision(a.Config.Get())
		reply := testAutomationCall(a, token, "settings_patch", operations.NewID(time.Now()), patch)
		if reply.Error != nil {
			t.Fatal(reply.Error)
		}
	}
	_, versions := a.refreshSnapshot()
	renamed := "name-only"
	update(automation.SettingsPatch{Name: &renamed})
	_, next := a.refreshSnapshot()
	if next["roles"] != versions["roles"] {
		t.Fatal("renaming a node reloaded the role list")
	}
	expect := observeManagementChanges(t, a)
	check := func(want string) {
		t.Helper()
		_, after := a.refreshSnapshot()
		if after["roles"] == next["roles"] {
			t.Fatal("model change did not invalidate roles")
		}
		next = after
		expect("roles")
		roles := domainResult(t, a, "roles.list", struct{}{}).(map[string]any)
		if roles["default_model"] != want {
			t.Fatal("stale inherited model", roles["default_model"])
		}
	}
	update(automation.SettingsPatch{Model: &other})
	check(other)
	body := compactResult(map[string]string{"name": renamed, "model": before.LLM.Model, "expected_revision": nodeSettingsRevision(a.Config.Get())})
	w := httptest.NewRecorder()
	a.settings(w, httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	check(before.LLM.Model)
}
