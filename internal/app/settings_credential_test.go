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
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func TestSettingsCredentialSaveDeleteAndValidation(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app

	getW := httptest.NewRecorder()
	a.settingsCredential(getW, httptest.NewRequest(http.MethodGet, "/api/settings/credential", nil))
	if getW.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", getW.Code)
	}

	emptyW := httptest.NewRecorder()
	a.settingsCredential(emptyW, httptest.NewRequest(http.MethodPost, "/api/settings/credential", bytes.NewBufferString(`{"key":"   "}`)))
	if emptyW.Code != http.StatusBadRequest {
		t.Fatalf("empty key status = %d, want 400 (%s)", emptyW.Code, emptyW.Body.String())
	}

	revBefore := nodeSettingsRevision(a.Config.Get())
	saveW := httptest.NewRecorder()
	a.settingsCredential(saveW, httptest.NewRequest(http.MethodPost, "/api/settings/credential", bytes.NewBufferString(`{"key":"new-secret-key"}`)))
	if saveW.Code != http.StatusOK {
		t.Fatalf("save status = %d: %s", saveW.Code, saveW.Body.String())
	}
	var saveResp struct {
		HasKey   bool   `json:"has_key"`
		Revision string `json:"revision"`
		Ready    bool   `json:"ready"`
	}
	if err := json.Unmarshal(saveW.Body.Bytes(), &saveResp); err != nil {
		t.Fatal(err)
	}
	if !saveResp.HasKey || saveResp.Revision != revBefore || saveResp.Ready {
		t.Fatalf("unexpected save response: %+v (revBefore=%s)", saveResp, revBefore)
	}
	if got, err := a.Config.Key(); err != nil || got != "new-secret-key" {
		t.Fatalf("stored key = %q, err = %v", got, err)
	}

	delW := httptest.NewRecorder()
	a.settingsCredential(delW, httptest.NewRequest(http.MethodPost, "/api/settings/credential", bytes.NewBufferString(`{"delete":true}`)))
	if delW.Code != http.StatusOK {
		t.Fatalf("delete status = %d: %s", delW.Code, delW.Body.String())
	}
	var delResp struct {
		HasKey   bool   `json:"has_key"`
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(delW.Body.Bytes(), &delResp); err != nil {
		t.Fatal(err)
	}
	if delResp.HasKey || delResp.Revision != saveResp.Revision {
		t.Fatalf("unexpected delete response: %+v", delResp)
	}
	if _, err := a.Config.Key(); err == nil {
		t.Fatal("expected credential to be deleted")
	}
}

func TestSettingsCredentialRejectedWhenChatBusy(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	release, err := a.Chat.BeginConfiguration()
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	w := httptest.NewRecorder()
	a.settingsCredential(w, httptest.NewRequest(http.MethodPost, "/api/settings/credential", bytes.NewBufferString(`{"key":"busy-key"}`)))
	if w.Code != http.StatusConflict {
		t.Fatalf("busy status = %d, want 409 (%s)", w.Code, w.Body.String())
	}
}

func TestNameOnlyChangeAllowedWithActiveJobWhileExecutionBlocked(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	job := model.Job{ID: "active-job", State: "running"}
	if err := a.Store.Put("job", job.ID, job); err != nil {
		t.Fatal(err)
	}

	// Name-only patch succeeds even when a legacy job is active.
	_, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {a.Config.Get().NodeID}})
	rev := nodeSettingsRevision(a.Config.Get())
	newName := "renamed-during-job"
	reply := testAutomationCall(a, token, "settings_patch", operations.NewID(time.Now()), automation.SettingsPatch{
		Settings: "node",
		Revision: rev,
		Name:     &newName,
	})
	if reply.Error != nil {
		t.Fatalf("name-only patch failed during active job: %+v", reply.Error)
	}
	if a.Config.Get().Name != newName {
		t.Fatalf("name = %q, want %q", a.Config.Get().Name, newName)
	}

	// Changing model while a legacy job is active is still rejected.
	otherModel := ""
	for _, d := range llm.Available() {
		if d.ID == a.Config.Get().LLM.Provider {
			for _, m := range d.Models {
				if m != a.Config.Get().LLM.Model {
					otherModel = m
					break
				}
			}
		}
	}
	if otherModel == "" {
		t.Fatal("expected alternate model")
	}
	modelReply := testAutomationCall(a, token, "settings_patch", operations.NewID(time.Now()), automation.SettingsPatch{
		Settings: "node",
		Revision: nodeSettingsRevision(a.Config.Get()),
		Model:    &otherModel,
	})
	if modelReply.Error == nil {
		t.Fatal("expected model change to be rejected during active job")
	}

	// Changing root via /api/settings while a legacy job is active is still rejected.
	rootResp := saveNodeSettings(t, n, func(v map[string]any) {
		v["root"] = filepath.Join(t.TempDir(), "blocked-root")
	})
	if rootResp.Code != http.StatusConflict {
		t.Fatalf("root change status = %d, want 409 (%s)", rootResp.Code, rootResp.Body.String())
	}
}

func TestAutomationHumanCallSettingsPatchRename(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	rev := nodeSettingsRevision(a.Config.Get())
	body := compactResult(map[string]any{
		"operation":    "settings_patch",
		"operation_id": operations.NewID(time.Now()),
		"arguments": map[string]string{
			"settings":          "node",
			"expected_revision": rev,
			"name":              "Jack's home PC",
		},
	})
	w := httptest.NewRecorder()
	a.automationHumanCall(w, httptest.NewRequest(http.MethodPost, "/api/automation/human-call", bytes.NewReader(body)))
	var resp automation.Response
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || resp.Error != nil {
		t.Fatalf("status=%d error=%+v body=%s", w.Code, resp.Error, w.Body.String())
	}
	if got := a.Config.Get().Name; got != "Jack's home PC" {
		t.Fatalf("name = %q, want %q", got, "Jack's home PC")
	}
}

func TestNodeSettingsRevisionIgnoresUnrelatedWrites(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	_, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {a.Config.Get().NodeID}})
	rev := nodeSettingsRevision(a.Config.Get())

	if _, err := a.Config.UpdateLocalToolsTrust(func(cur config.LocalToolPolicy) (config.LocalToolPolicy, error) {
		cur.ExecutionMode = config.ExecutionModeTurbo
		return cur, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := nodeSettingsRevision(a.Config.Get()); got != rev {
		t.Fatalf("nodeSettingsRevision changed after trust update: %s != %s", got, rev)
	}

	newName := "updated-after-trust"
	okReply := testAutomationCall(a, token, "settings_patch", operations.NewID(time.Now()), automation.SettingsPatch{
		Settings: "node",
		Revision: rev,
		Name:     &newName,
	})
	if okReply.Error != nil {
		t.Fatalf("settings_patch with pre-trust revision failed: %+v", okReply.Error)
	}

	newRev := nodeSettingsRevision(a.Config.Get())
	if newRev == rev {
		t.Fatal("expected nodeSettingsRevision to change after rename")
	}
	anotherName := "stale-attempt"
	conflictReply := testAutomationCall(a, token, "settings_patch", operations.NewID(time.Now()), automation.SettingsPatch{
		Settings: "node",
		Revision: rev,
		Name:     &anotherName,
	})
	if conflictReply.Error == nil || conflictReply.Error.Code != "conflict" {
		t.Fatalf("expected conflict for stale revision, got %+v", conflictReply.Error)
	}
}
