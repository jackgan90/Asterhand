package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/executor"
)

func loginRoleAPIApp(t *testing.T, a *App) (*http.Cookie, string) {
	t.Helper()
	login := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(`{"token":"`+a.loginToken+`"}`))
	login.Host = a.Address()
	login.Header.Set("Origin", "http://"+a.Address())
	resp := httptest.NewRecorder()
	a.local(resp, login)
	if resp.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", resp.Code, resp.Body.String())
	}
	var session map[string]string
	if err := json.Unmarshal(resp.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	return resp.Result().Cookies()[0], session["csrf"]
}

func doRoleAPI(t *testing.T, a *App, cookie *http.Cookie, csrf, method, target string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var body *bytes.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(raw)
	} else {
		body = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, body)
	req.Host = a.Address()
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", "http://"+a.Address())
		req.Header.Set("Content-Type", "application/json")
		if csrf != "" {
			req.Header.Set("X-Asterhand-CSRF", csrf)
		}
	}
	resp := httptest.NewRecorder()
	a.local(resp, req)
	return resp
}

func TestWebRolesAPIAndUIPrefLastLocalRole(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("role workspace and identity metadata sync tests require Windows")
	}
	a := newRoleTestApp(t)
	if err := a.Config.SetKey("test-deepseek-key"); err != nil {
		t.Fatal(err)
	}

	// Unauthenticated request is rejected.
	unauth := doRoleAPI(t, a, nil, "", http.MethodGet, "/api/roles", nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/roles = %d, want 401", unauth.Code)
	}

	cookie, csrf := loginRoleAPIApp(t, a)

	// Missing CSRF on write is rejected.
	noCSRF := doRoleAPI(t, a, cookie, "", http.MethodPost, "/api/roles", map[string]any{"name": "Math"})
	if noCSRF.Code != http.StatusForbidden {
		t.Fatalf("POST /api/roles without CSRF = %d, want 403", noCSRF.Code)
	}

	// GET /api/roles lists default role + provider models + has_key.
	listResp := doRoleAPI(t, a, cookie, csrf, http.MethodGet, "/api/roles?include_archived=1", nil)
	if listResp.Code != http.StatusOK {
		t.Fatalf("GET /api/roles = %d %s", listResp.Code, listResp.Body.String())
	}
	var listBody struct {
		Items  []webRoleDetail `json:"items"`
		Models []string        `json:"models"`
		HasKey bool            `json:"has_key"`
	}
	if err := json.Unmarshal(listResp.Body.Bytes(), &listBody); err != nil {
		t.Fatal(err)
	}
	if len(listBody.Items) != 1 || listBody.Items[0].ID != config.DefaultRoleID || !listBody.HasKey || len(listBody.Models) == 0 {
		t.Fatalf("unexpected initial roles payload: %+v", listBody)
	}

	// POST /api/roles creates a new role with tools_enabled=true.
	createResp := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/roles", map[string]any{
		"name":          "English Tutor",
		"description":   "Daily speaking practice",
		"persona":       "Speak concisely in English.",
		"tools_enabled": true,
	})
	if createResp.Code != http.StatusOK {
		t.Fatalf("POST /api/roles = %d %s", createResp.Code, createResp.Body.String())
	}
	var created webRoleDetail
	if err := json.Unmarshal(createResp.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !wire.ValidRoleID(created.ID) || created.ID == config.DefaultRoleID || created.Name != "English Tutor" {
		t.Fatalf("unexpected created role: %+v", created)
	}
	if !created.Tools.Enabled {
		t.Fatalf("expected human POST /api/roles to honor tools_enabled=true: %+v", created)
	}

	// PATCH /api/roles/{id} updates role and increments revision.
	patchResp := doRoleAPI(t, a, cookie, csrf, http.MethodPatch, "/api/roles/"+created.ID, map[string]any{
		"expected_revision": created.Revision,
		"description":       "Updated speaking practice",
	})
	if patchResp.Code != http.StatusOK {
		t.Fatalf("PATCH /api/roles = %d %s", patchResp.Code, patchResp.Body.String())
	}
	var patched webRoleDetail
	if err := json.Unmarshal(patchResp.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Description != "Updated speaking practice" || patched.Revision == created.Revision {
		t.Fatalf("unexpected patched role: %+v", patched)
	}

	// POST /api/ui-pref/last-local-role remembers the active local role and survives hello.
	prefResp := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/ui-pref/last-local-role", map[string]any{
		"role_id": created.ID,
	})
	if prefResp.Code != http.StatusOK {
		t.Fatalf("POST /api/ui-pref/last-local-role = %d %s", prefResp.Code, prefResp.Body.String())
	}
	router := chatRouter{a: a}
	localHello, err := router.Call(context.Background(), conversation.Request{Action: "hello"})
	if err != nil {
		t.Fatalf("local hello failed: %v", err)
	}
	if localHello.LastLocalRole != created.ID {
		t.Fatalf("local hello last_local_role_id = %q, want %q", localHello.LastLocalRole, created.ID)
	}

	// Simulate runtime IDENTITY.md drift and verify GET ?check_sync=1 + resolve.
	idPath := filepath.Join(executor.RoleWorkspaceDir(executor.RuntimeRootDir(a.Config.Home), created.ID), "IDENTITY.md")
	if err := os.MkdirAll(filepath.Dir(idPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(idPath, []byte("# IDENTITY.md\n\n- **Name:** Coach Alex\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	syncGet := doRoleAPI(t, a, cookie, csrf, http.MethodGet, "/api/roles/"+created.ID+"?check_sync=1", nil)
	if syncGet.Code != http.StatusOK {
		t.Fatalf("GET /api/roles/{id}?check_sync=1 = %d %s", syncGet.Code, syncGet.Body.String())
	}
	var drifted webRoleDetail
	if err := json.Unmarshal(syncGet.Body.Bytes(), &drifted); err != nil {
		t.Fatal(err)
	}
	if drifted.MetadataSync == nil || drifted.MetadataSync.Status != "backend_changed" || drifted.MetadataSync.ObservedBackend.Value != "Coach Alex" {
		t.Fatalf("expected backend_changed drift, got %+v", drifted.MetadataSync)
	}

	// Local hello surfaces role_sync_alerts, while filterPeerChat strips all local-only fields.
	localHello, err = router.Call(context.Background(), conversation.Request{Action: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if len(localHello.RoleSyncAlerts) != 1 || localHello.RoleSyncAlerts[0].RoleID != created.ID {
		t.Fatalf("expected 1 local role_sync_alert, got %+v", localHello.RoleSyncAlerts)
	}
	filtered := localHello
	filterPeerChat(&filtered, func(string) bool { return false })
	if len(filtered.RoleSyncAlerts) != 0 || len(filtered.HistoryTargets) != 0 || filtered.LastLocalRole != "" {
		t.Fatalf("filterPeerChat must strip local-only fields: %+v", filtered)
	}

	// Resolve drift by adopting backend name.
	resolveResp := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/roles/"+created.ID+"/metadata-sync/resolve", map[string]any{
		"action":                 "adopt_backend",
		"expected_role_revision": drifted.Revision,
		"expected_source_hash":   drifted.MetadataSync.ObservedSourceHash,
		"expected_sync_revision": drifted.MetadataSync.SyncRevision,
	})
	if resolveResp.Code != http.StatusOK {
		t.Fatalf("resolve drift = %d %s", resolveResp.Code, resolveResp.Body.String())
	}
	var resolved struct {
		Role webRoleDetail `json:"role"`
	}
	if err := json.Unmarshal(resolveResp.Body.Bytes(), &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.Role.Name != "Coach Alex" {
		t.Fatalf("expected adopted name Coach Alex, got %+v", resolved.Role)
	}

	// DELETE before archive is rejected with 400 + err.role.delete_requires_archived.
	delActive := doRoleAPI(t, a, cookie, csrf, http.MethodDelete, "/api/roles/"+created.ID, map[string]any{
		"confirm_name":      "Coach Alex",
		"expected_revision": resolved.Role.Revision,
	})
	if delActive.Code != http.StatusBadRequest {
		t.Fatalf("DELETE active role = %d, want 400 (%s)", delActive.Code, delActive.Body.String())
	}

	// Archive the role; local hello now exposes it in history_targets and resets last_local_role_id to default.
	archResp := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/roles/"+created.ID+"/archive", map[string]any{
		"expected_revision": resolved.Role.Revision,
	})
	if archResp.Code != http.StatusOK {
		t.Fatalf("archive role = %d %s", archResp.Code, archResp.Body.String())
	}
	var archived webRoleDetail
	if err := json.Unmarshal(archResp.Body.Bytes(), &archived); err != nil {
		t.Fatal(err)
	}
	if !archived.Archived {
		t.Fatalf("expected archived=true: %+v", archived)
	}

	// Archived role cannot be set as last_local_role_id.
	badPref := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/ui-pref/last-local-role", map[string]any{
		"role_id": created.ID,
	})
	if badPref.Code != http.StatusBadRequest {
		t.Fatalf("setting archived role as last_local_role_id = %d, want 400", badPref.Code)
	}

	// Local hello moves archived role into history_targets and resets last_local_role_id to default.
	afterArch, err := router.Call(context.Background(), conversation.Request{Action: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if afterArch.LastLocalRole != config.DefaultRoleID {
		t.Fatalf("archived last_local_role_id should fall back to default, got %q", afterArch.LastLocalRole)
	}
	if len(afterArch.HistoryTargets) != 1 || len(afterArch.HistoryTargets[0].Roles) != 1 || afterArch.HistoryTargets[0].Roles[0].Role != created.ID {
		t.Fatalf("expected archived role in history_targets, got %+v", afterArch.HistoryTargets)
	}

	// DELETE with wrong confirm_name is rejected with 400.
	delWrong := doRoleAPI(t, a, cookie, csrf, http.MethodDelete, "/api/roles/"+created.ID, map[string]any{
		"confirm_name":      "Wrong Name",
		"expected_revision": archived.Revision,
	})
	if delWrong.Code != http.StatusBadRequest {
		t.Fatalf("DELETE with wrong confirm_name = %d, want 400 (%s)", delWrong.Code, delWrong.Body.String())
	}

	// DELETE with exact confirm_name succeeds permanently.
	delOK := doRoleAPI(t, a, cookie, csrf, http.MethodDelete, "/api/roles/"+created.ID, map[string]any{
		"confirm_name":      "Coach Alex",
		"expected_revision": archived.Revision,
	})
	if delOK.Code != http.StatusOK {
		t.Fatalf("DELETE archived role = %d %s", delOK.Code, delOK.Body.String())
	}

	// Role is gone.
	afterDel := doRoleAPI(t, a, cookie, csrf, http.MethodGet, "/api/roles/"+created.ID, nil)
	if afterDel.Code != http.StatusNotFound {
		t.Fatalf("GET deleted role = %d, want 404", afterDel.Code)
	}
}

func TestWebRoleWorkspacePermissionToggleSucceeds(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("role workspace tests require Windows")
	}
	a := newRoleTestApp(t)
	cookie, csrf := loginRoleAPIApp(t, a)

	createResp := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/roles", map[string]any{
		"name":          "Tool Toggle Role",
		"tools_enabled": true,
	})
	if createResp.Code != http.StatusOK {
		t.Fatalf("POST /api/roles = %d %s", createResp.Code, createResp.Body.String())
	}
	var created webRoleDetail
	if err := json.Unmarshal(createResp.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	// Disable tools via Web endpoint (previously returned 409 busy due to double BeginStaticConfig).
	offResp := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/roles/"+created.ID+"/workspace/permission", map[string]any{
		"enabled":           false,
		"expected_revision": created.Tools.Revision,
	})
	if offResp.Code != http.StatusOK {
		t.Fatalf("disable role tools = %d %s", offResp.Code, offResp.Body.String())
	}
	var offBody struct {
		Role webRoleDetail `json:"role"`
	}
	if err := json.Unmarshal(offResp.Body.Bytes(), &offBody); err != nil {
		t.Fatal(err)
	}
	if offBody.Role.Tools.Enabled {
		t.Fatalf("expected tools disabled, got %+v", offBody.Role.Tools)
	}

	// Re-enable tools and switch execution_mode to turbo.
	onResp := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/roles/"+created.ID+"/workspace/permission", map[string]any{
		"enabled":           true,
		"expected_revision": offBody.Role.Tools.Revision,
	})
	if onResp.Code != http.StatusOK {
		t.Fatalf("re-enable role tools = %d %s", onResp.Code, onResp.Body.String())
	}
	turboResp := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/roles/"+created.ID+"/workspace/permission", map[string]any{
		"execution_mode": "turbo",
	})
	if turboResp.Code != http.StatusOK {
		t.Fatalf("set role turbo mode = %d %s", turboResp.Code, turboResp.Body.String())
	}
	var turboBody struct {
		Role webRoleDetail `json:"role"`
	}
	if err := json.Unmarshal(turboResp.Body.Bytes(), &turboBody); err != nil {
		t.Fatal(err)
	}
	if turboBody.Role.Tools.ExecutionMode != config.ExecutionModeTurbo {
		t.Fatalf("expected turbo mode, got %+v", turboBody.Role.Tools)
	}

	// Archive the role, then verify stale Web tab cannot toggle turbo or remove trust rules (R2-P1-3).
	archResp := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/roles/"+created.ID+"/archive", map[string]any{
		"expected_revision": turboBody.Role.Revision,
	})
	if archResp.Code != http.StatusOK {
		t.Fatalf("archive role = %d %s", archResp.Code, archResp.Body.String())
	}
	staleMode := doRoleAPI(t, a, cookie, csrf, http.MethodPost, "/api/roles/"+created.ID+"/workspace/permission", map[string]any{
		"execution_mode": "standard",
	})
	if staleMode.Code != http.StatusConflict {
		t.Fatalf("expected 409 role_archived mutating archived role trust mode, got %d %s", staleMode.Code, staleMode.Body.String())
	}
	if role, ok := a.Config.Get().Role(created.ID); !ok || role.Tools.ExecutionMode != config.ExecutionModeTurbo {
		t.Fatalf("archived role execution_mode was mutated: %+v", role.Tools)
	}

	// R3-P3-1: No-op PATCH on active default role MUST keep Revision unchanged.
	defBefore := a.Config.Get().DefaultRole()
	noop := doRoleAPI(t, a, cookie, csrf, http.MethodPatch, "/api/roles/default", map[string]any{
		"expected_revision": defBefore.Revision,
		"description":       defBefore.Description,
	})
	if noop.Code != http.StatusOK {
		t.Fatalf("no-op PATCH failed: %d %s", noop.Code, noop.Body.String())
	}
	if defAfter := a.Config.Get().DefaultRole(); defAfter.Revision != defBefore.Revision {
		t.Fatalf("R3-P3-1: no-op PATCH unexpectedly bumped Revision from %q to %q", defBefore.Revision, defAfter.Revision)
	}
}

func TestWebRolePatchValidationOrderHTTP(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("role API tests require Windows")
	}
	a := newRoleTestApp(t)
	cookie, csrf := loginRoleAPIApp(t, a)
	ctx := context.Background()

	activeRole, err := a.CreateRole(ctx, CreateRoleInput{Name: "HTTP Active Role"})
	if err != nil {
		t.Fatal(err)
	}
	toDelete, err := a.CreateRole(ctx, CreateRoleInput{Name: "HTTP Deleted Role"})
	if err != nil {
		t.Fatal(err)
	}
	archived, err := a.SetRoleArchived(ctx, toDelete.ID, true, toDelete.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteRole(ctx, archived.ID, archived.Revision); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name       string
		roleID     string
		revision   string
		wantStatus int
		wantCode   string
	}{
		{
			name:       "deleted_role_invalid_name_returns_404_role_deleted",
			roleID:     archived.ID,
			revision:   archived.Revision,
			wantStatus: http.StatusNotFound,
			wantCode:   "role_deleted",
		},
		{
			name:       "active_role_invalid_name_returns_400_invalid_request",
			roleID:     activeRole.ID,
			revision:   activeRole.Revision,
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doRoleAPI(t, a, cookie, csrf, http.MethodPatch, "/api/roles/"+tc.roleID, map[string]any{
				"expected_revision": tc.revision,
				"name":              "   ",
			})
			if rec.Code != tc.wantStatus {
				t.Fatalf("PATCH /api/roles/%s status = %d, want %d (body=%s)", tc.roleID, rec.Code, tc.wantStatus, rec.Body.String())
			}
			var body struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Code != tc.wantCode {
				t.Fatalf("PATCH /api/roles/%s code = %q, want %q", tc.roleID, body.Code, tc.wantCode)
			}
		})
	}
}
