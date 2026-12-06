//go:build windows

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const workspaceSearchPath = "/api/workspace/web-search"

func webSearchHTTP(a *App, method string, body any, cookie *http.Cookie, csrf, origin string) *httptest.ResponseRecorder {
	data, _ := json.Marshal(body)
	r := httptest.NewRequest(method, "http://"+a.webAddress+workspaceSearchPath, bytes.NewReader(data))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	r.Header.Set("X-Asterhand-CSRF", csrf)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	a.local(rec, r)
	return rec
}

func readWebSearchStatus(t *testing.T, response *httptest.ResponseRecorder, status int) workspace.WebSearchStatus {
	t.Helper()
	if response.Code != status {
		t.Fatalf("got HTTP %d, want %d: %s", response.Code, status, response.Body)
	}
	var state workspace.WebSearchStatus
	if status == http.StatusOK && json.Unmarshal(response.Body.Bytes(), &state) != nil {
		t.Fatal("invalid web search status", response.Body.String())
	}
	return state
}

func TestWebSearchHumanAPIAndAutomationReadOnly(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	cookie, csrf := loginTestSession(t, a)
	origin := "http://" + a.webAddress
	readWebSearchStatus(t, webSearchHTTP(a, "GET", nil, nil, "", ""), 401)
	initial := readWebSearchStatus(t, webSearchHTTP(a, "GET", nil, cookie, "", ""), 200)
	if initial.Provider != "builtin" || !initial.Configured || initial.Revision != config.DefaultWebSearchRevision {
		t.Fatal(initial)
	}
	input := map[string]any{"expected_revision": initial.Revision, "provider": "tavily", "api_key": "fixture-secret-one"}
	readWebSearchStatus(t, webSearchHTTP(a, "POST", input, nil, csrf, origin), 401)
	readWebSearchStatus(t, webSearchHTTP(a, "POST", input, cookie, "", origin), 403)
	readWebSearchStatus(t, webSearchHTTP(a, "POST", input, cookie, csrf, "https://outside.example"), 403)

	files, err := a.Chat.Workspace()
	if err != nil {
		t.Fatal(err)
	}
	policy := files.Status().Policy
	if err := files.AcquireTurn("human-hot-switch", policy); err != nil {
		t.Fatal(err)
	}
	defer files.ReleaseTurn("human-hot-switch", true)
	for _, key := range []string{"fixture-secret-one", "fixture-secret-two"} {
		input["api_key"] = key
		response := webSearchHTTP(a, "POST", input, cookie, csrf, origin)
		saved := readWebSearchStatus(t, response, 200)
		if !saved.HasKey || !saved.Configured || saved.Revision == input["expected_revision"] || strings.Contains(response.Body.String(), key) {
			t.Fatal("invalid or sensitive status", response.Body.String())
		}
		if live := files.Status(); live.WebSearch == nil || *live.WebSearch != saved || live.Policy != policy || !live.Busy {
			t.Fatal("web search did not hot update an active workspace", live)
		}
		conflict := webSearchHTTP(a, "POST", input, cookie, csrf, origin)
		readWebSearchStatus(t, conflict, 409)
		if !strings.Contains(conflict.Body.String(), `"code":"revision_conflict"`) {
			t.Fatal(conflict.Body.String())
		}
		input["expected_revision"] = saved.Revision
	}
	conf := a.Config.Get().LocalTools.WebSearch
	active := conf.CredentialRefs["tavily"]
	refs, _ := filepath.Glob(filepath.Join(a.Config.Home, "web_search_tavily_*.secret"))
	if len(refs) != 1 || filepath.Base(refs[0]) != active+".secret" {
		t.Fatal("old secret was not reclaimed", refs)
	}
	content, _ := os.ReadFile(refs[0])
	configFile, _ := os.ReadFile(filepath.Join(a.Config.Home, "config.json"))
	if key, err := a.Config.Credential(active); err != nil || key != "fixture-secret-two" ||
		bytes.Contains(content, []byte(key)) || bytes.Contains(configFile, []byte("fixture-secret-")) {
		t.Fatal("credential reference or DPAPI storage invalid", err)
	}
	assertWebSearchAutomationProjection(t, a, files.ID(), conf.Revision)
	general := httptest.NewRequest("GET", "http://"+a.webAddress+"/api/settings", nil)
	general.AddCookie(cookie)
	generalResponse := httptest.NewRecorder()
	a.local(generalResponse, general)
	if generalResponse.Code != 200 || strings.Contains(generalResponse.Body.String(), active) {
		t.Fatal("general settings projected the private Web search reference")
	}
	reset := map[string]any{"expected_revision": conf.Revision, "clear_api_key": true}
	saved := readWebSearchStatus(t, webSearchHTTP(a, "POST", reset, cookie, csrf, origin), 200)
	if saved.HasKey || saved.Configured || saved.Revision == conf.Revision {
		t.Fatal(saved)
	}
	if _, err := a.Config.Credential(active); !os.IsNotExist(err) {
		t.Fatal("cleared key was not removed", err)
	}
	input = map[string]any{"expected_revision": saved.Revision, "provider": "searxng", "base_url": "http://169.254.169.254"}
	invalidEndpoint := webSearchHTTP(a, "POST", input, cookie, csrf, origin)
	readWebSearchStatus(t, invalidEndpoint, http.StatusBadRequest)
	var public automation.Error
	if json.Unmarshal(invalidEndpoint.Body.Bytes(), &public) != nil ||
		public.Code != "invalid_request" || public.MessageKey != "err.web_search.invalid_endpoint" {
		t.Fatal(invalidEndpoint.Body.String())
	}
	input["base_url"] = "http://127.0.0.1:8080/instance"
	response := webSearchHTTP(a, "POST", input, cookie, csrf, origin)
	saved = readWebSearchStatus(t, response, 200)
	if !saved.EndpointConfigured || !saved.Configured || strings.Contains(response.Body.String(), "127.0.0.1") {
		t.Fatal(response.Body.String())
	}
}

func assertWebSearchAutomationProjection(t *testing.T, a *App, workspaceID, revision string) {
	t.Helper()
	principal, token := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, map[string][]string{"workspaces": {workspaceID}, "conversations": {"*"}})
	writeListed := false
	for _, definition := range a.Automation.Registry.Definitions(principal) {
		assertNoWebSearchAutomationTool(t, definition.Name)
		writeListed = writeListed || (definition.Name == "workspace_files_mutate" && definition.Write)
	}
	if !writeListed {
		t.Fatal("automation caller is missing the ordinary workspace write tool")
	}
	for _, op := range []string{"workspaces_get", "conversations_capabilities"} {
		reply := testAutomationCall(a, token, op, "", automation.WorkspaceInput{Workspace: workspaceID})
		var status workspace.Status
		raw := compactResult(reply.Data)
		if reply.Error != nil || json.Unmarshal(raw, &status) != nil || status.WebSearch == nil ||
			status.WebSearch.Revision != revision || strings.Contains(string(raw), "credential_refs") ||
			strings.Contains(string(raw), "fixture-secret-") || strings.Contains(string(raw), "base_url") {
			t.Fatalf("%s did not return a typed redacted status: %s %v", op, raw, reply.Error)
		}
	}
	if _, registered := a.Automation.Registry.Definition("workspace_web_search"); registered {
		t.Fatal("search settings unexpectedly registered in automation")
	}
	if reply := testAutomationCall(a, token, "workspace_web_search", "", map[string]string{"provider": "exa"}); reply.Error == nil || reply.Error.Code != "forbidden" {
		t.Fatalf("unexpected response from automation dispatch: %+v", reply)
	}
}

func assertNoWebSearchAutomationTool(t *testing.T, name string) {
	t.Helper()
	if strings.Contains(strings.ReplaceAll(name, "_", ""), "websearch") {
		t.Errorf("search settings unexpectedly exposed as %s", name)
	}
}

func TestWebSearchCLIAndMCPReadOnly(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	provider, endpoint := "searxng", "http://127.0.0.1:8123/search-instance"
	saved, err := a.updateWebSearch(t.Context(), webSearchSettingsInput{
		ExpectedRevision: config.DefaultWebSearchRevision, Provider: &provider, BaseURL: &endpoint,
	})
	if err != nil {
		t.Fatal(err)
	}
	files, err := a.Chat.Workspace()
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := a.Chat.SetWorkspacePolicy(t.Context(), false, files.Status().Policy)
	if err != nil || disabled.Authorized || disabled.WebSearch == nil || *disabled.WebSearch != saved {
		t.Fatalf("disabled workspace lost the saved search config: %+v %v", disabled, err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	input := automation.WorkspaceInput{Workspace: files.ID()}
	ops := []string{"workspaces_get", "conversations_capabilities"}
	for _, op := range ops {
		stdout.Reset()
		args := []string{op, "--home", a.Config.Home, "--input", "-"}
		if err := automation.RunCLI(ctx, args, bytes.NewReader(compactResult(input)), &stdout, &stderr, AutomationDefinitions()); err != nil {
			t.Fatalf("CLI %s: %v %s %s", op, err, stdout.String(), stderr.String())
		}
		checkWebSearchProjection(t, stdout.Bytes(), saved)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAutomationMCPChild$")
	cmd.Env = append(os.Environ(), "ASTERHAND_AUTOMATION_MCP_CHILD=1", "ASTERHAND_AUTOMATION_TEST_HOME="+a.Config.Home)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stderr = &stderr
	session, err := mcp.NewClient(&mcp.Implementation{Name: "web-search-fixture", Version: "1"}, nil).
		Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("MCP: %v %s", err, stderr.String())
	}
	defer session.Close()
	writeListed := false
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatal("MCP tools/list:", err)
		}
		assertNoWebSearchAutomationTool(t, tool.Name)
		writeListed = writeListed || tool.Name == "workspace_files_mutate"
	}
	if !writeListed {
		t.Fatal("MCP did not list the ordinary workspace write tool")
	}
	for _, op := range ops {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: op, Arguments: input})
		if err != nil || result.IsError {
			t.Fatalf("MCP %s: %+v %v", op, result, err)
		}
		checkWebSearchProjection(t, compactResult(result.StructuredContent), saved)
	}
}

func checkWebSearchProjection(t *testing.T, response []byte, saved workspace.WebSearchStatus) {
	t.Helper()
	var result struct{ Data workspace.Status }
	if err := json.Unmarshal(response, &result); err != nil || result.Data.Authorized || result.Data.WebSearch == nil ||
		*result.Data.WebSearch != saved || bytes.Contains(response, []byte("search-instance")) ||
		bytes.Contains(response, []byte("credential_refs")) {
		t.Fatalf("invalid read-only search projection: %s %v", response, err)
	}
}

func TestWebSearchCredentialCommitFailurePreservesOldReference(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	provider, oldKey, newKey := "brave", "fixture-original", "fixture-uncommitted"
	initial := a.Config.Get().LocalTools.WebSearch
	saved, err := a.updateWebSearch(t.Context(), webSearchSettingsInput{ExpectedRevision: initial.Revision, Provider: &provider, APIKey: &oldKey})
	if err != nil {
		t.Fatal(err)
	}
	oldRef := a.Config.Get().LocalTools.WebSearch.CredentialRefs[provider]
	path := filepath.Join(a.Config.Home, "config.json")
	backup := filepath.Join(a.Config.Home, "config.backup")
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Remove(path)
		_ = os.Rename(backup, path)
	}()
	_, err = a.updateWebSearch(t.Context(), webSearchSettingsInput{ExpectedRevision: saved.Revision, APIKey: &newKey})
	if conversation.PublicError(err).Code != "io_error" {
		t.Fatal("commit failure did not surface", err)
	}
	after := a.Config.Get().LocalTools.WebSearch
	keys, _ := filepath.Glob(filepath.Join(a.Config.Home, "web_search_brave_*.secret"))
	if len(keys) != 1 || after.Revision != saved.Revision || after.CredentialRefs[provider] != oldRef {
		t.Fatal("failed commit changed the active config or left an uncommitted key")
	}
	if key, err := a.Config.Credential(oldRef); err != nil || key != oldKey {
		t.Fatal("failed commit removed or replaced the old secret", err)
	}
}
