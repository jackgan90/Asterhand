package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestDesktopPanelSettingIsOnSupportedWebCardsWithReviewCapability(t *testing.T) {
	n, _, _ := setupM1WorkerNode(t, &stubWorkerAdapter{})
	check := func(method, path, body string, wantCodex, wantAG bool) {
		t.Helper()
		res := httptest.NewRecorder()
		n.app.harnessesAPI(res, httptest.NewRequest(method, path, strings.NewReader(body)))
		if res.Code != http.StatusOK {
			t.Fatalf("%s returned %d: %s", path, res.Code, res.Body.String())
		}
		var status struct {
			Harnesses []struct {
				ID            string `json:"id"`
				Panel         *bool  `json:"desktop_panel_enabled"`
				ReviewSupport *bool  `json:"desktop_panel_review_supported"`
				Caller        bool   `json:"collab_caller_enabled"`
				Worker        bool   `json:"collab_worker_enabled"`
				Desired       bool   `json:"mcp_desired"`
			} `json:"harnesses"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		foundCodex, foundAG := false, false
		for _, h := range status.Harnesses {
			switch h.ID {
			case harnesses.HarnessCodex:
				foundCodex = true
				if h.Panel == nil || *h.Panel != wantCodex || h.ReviewSupport == nil || !*h.ReviewSupport || h.Caller || !h.Worker || h.Desired {
					t.Fatalf("incorrect Codex settings: %+v (wantPanel=%v)", h, wantCodex)
				}
			case harnesses.HarnessAntigravity:
				foundAG = true
				if h.Panel == nil || *h.Panel != wantAG || h.ReviewSupport == nil || *h.ReviewSupport || !h.Caller || h.Worker || !h.Desired {
					t.Fatalf("incorrect Antigravity settings: %+v (wantPanel=%v)", h, wantAG)
				}
			default:
				if h.Panel != nil || h.ReviewSupport != nil {
					t.Fatalf("%s has no desktop panel setting: %+v", h.ID, h)
				}
			}
		}
		if !foundCodex || !foundAG {
			t.Fatalf("missing expected harness cards: codex=%v ag=%v", foundCodex, foundAG)
		}
	}
	check(http.MethodGet, "/api/harnesses/status", "", false, false)
	check(http.MethodPost, "/api/harnesses/policy", `{"harness_id":"codex","desktop_panel_enabled":true}`, true, false)
	check(http.MethodPost, "/api/harnesses/policy", `{"harness_id":"antigravity","desktop_panel_enabled":true}`, true, true)
	check(http.MethodGet, "/api/harnesses/status", "", true, true)
}

func TestEnabledDesktopPanelKeepsPublicHarnessCatalogUnchanged(t *testing.T) {
	n, _, _ := setupM1WorkerNode(t, &stubWorkerAdapter{})
	_, err := n.app.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: harnesses.HarnessCodex, CollabCallerEnabled: new(true), DesktopPanelEnabled: new(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	token, err := n.app.Harnesses.CallerTokenForTest(harnesses.HarnessCodex)
	if err != nil {
		t.Fatal(err)
	}
	registry := n.app.Automation.Registry
	principal, err := registry.Authorize(token)
	if err != nil || !principal.DesktopPanelEnabled {
		t.Fatalf("expected panel-enabled caller: %v", err)
	}
	for _, d := range registry.Definitions(principal) {
		switch d.Name {
		case "_desktop_worker_view", "panel_read", "panel_open", "panel_action":
			t.Fatalf("private operation %s appeared in the automation catalog", d.Name)
		}
	}
	for name, args := range map[string]any{
		"harnesses_list": harnessesListInput{},
		"harnesses_get":  harnessesGetInput{HarnessID: harnesses.HarnessCodex},
	} {
		resp := testAutomationCall(n.app, token, name, "", args)
		if resp.Error != nil {
			t.Fatal(resp.Error)
		}
		def, ok := registry.Definition(name)
		if !ok {
			t.Fatalf("missing definition for %s", name)
		}
		data, err := json.Marshal([]any{resp.Data, def.Schema, def.OutputSchema})
		if err != nil || bytes.Contains(data, []byte("desktop_panel_enabled")) || bytes.Contains(data, []byte("desktop_panel_review_supported")) {
			t.Fatalf("unexpected %s projection of Web preferences: %v", name, err)
		}
	}
}
