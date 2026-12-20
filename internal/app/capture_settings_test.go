package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/drafts"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/quickinput"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func captureSettingsNode(t *testing.T) (*App, string) {
	t.Helper()
	a := newNode(t, &fakeExecutor{}).app
	if !a.Input.Status().Supported {
		t.Skip("requires Windows shortcut support")
	}
	a.Input.Attach(&desktopTestRegistrar{}, func() (quickinput.Surface, error) { return &desktopTestSurface{}, nil })
	await(t, "capture registration", func() bool { return a.Input.CaptureStatus().Registration == "registered" })
	_, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {a.Config.Get().NodeID}})
	return a, token
}

func TestCaptureSettingsWebCLIAndMCP(t *testing.T) {
	a, token := captureSettingsNode(t)
	cookie, csrf := loginTestSession(t, a)
	web := func(method, path string, body any) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, bytes.NewReader(compactResult(body)))
		request.Host = a.Address()
		request.AddCookie(cookie)
		request.Header.Set("Origin", "http://"+a.Address())
		request.Header.Set("X-Asterhand-CSRF", csrf)
		response := httptest.NewRecorder()
		a.local(response, request)
		return response
	}
	got := web(http.MethodGet, "/api/desktop/capture", nil)
	var st quickinput.CaptureStatus
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &st) != nil || !st.Desired.HideChat || st.Effective == nil {
		t.Fatal(got.Code, got.Body.String())
	}
	inputRevision := a.Input.Status().Desired.Revision
	if res := web(http.MethodPost, "/api/desktop/check", map[string]any{"action": "capture", "binding": quickinput.DefaultBinding()}); res.Code != 409 {
		t.Fatal(res.Code, res.Body.String())
	}
	op := operations.NewID(time.Now())
	body := map[string]any{"operation": "settings_patch", "operation_id": op, "arguments": map[string]any{
		"settings": "capture", "expected_revision": st.Desired.Revision, "hide_chat": false,
	}}
	res := web(http.MethodPost, "/api/automation/human-call", body)
	afterWeb := a.Input.CaptureStatus()
	if res.Code != 200 || afterWeb.Desired.HideChat || afterWeb.LastOperation != op || bytes.Contains(res.Body.Bytes(), []byte("automation_publication")) {
		t.Fatal(res.Code, res.Body.String(), afterWeb)
	}
	cli := []string{"settings_patch", "--home", a.Config.Home, "--input", "-", "--operation-id", operations.NewID(time.Now())}
	args := map[string]any{"settings": "capture", "expected_revision": afterWeb.Desired.Revision, "enabled": false}
	var out, diag bytes.Buffer
	if err := automation.RunCLI(t.Context(), cli, bytes.NewReader(compactResult(args)), &out, &diag, AutomationDefinitions()); err != nil {
		t.Fatal(err, out.String(), diag.String())
	}
	afterCLI := a.Input.CaptureStatus()
	if afterCLI.Desired.Enabled || afterCLI.Desired.HideChat || afterCLI.Effective != nil || bytes.Contains(out.Bytes(), []byte("automation_publication")) {
		t.Fatal(afterCLI, out.String())
	}
	cs, closeMCP := openTestWaitMCPSession(t, a, token)
	defer closeMCP()
	call := func(name string, params map[string]any) []byte {
		result, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: params})
		if err != nil || result.IsError {
			t.Fatal(name, result, err)
		}
		return compactResult(result.StructuredContent)
	}
	call("settings_check_hotkey", map[string]any{"action": "capture", "binding": st.Desired.Binding})
	call("settings_patch", map[string]any{"settings": "capture", "expected_revision": afterCLI.Desired.Revision, "reset": true})
	data := call("settings_get", map[string]any{})
	var result struct {
		Data struct {
			Capture quickinput.CaptureStatus `json:"capture"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &result) != nil || bytes.Contains(data, []byte("automation_publication")) || !result.Data.Capture.Desired.HideChat || result.Data.Capture.Effective == nil || result.Data.Capture.Effective.String() != "Ctrl+Alt+S" || a.Input.Status().Desired.Revision != inputRevision {
		t.Fatal(string(data))
	}
}

func TestCaptureSettingsRejectInvalidInputAndGuardRevision(t *testing.T) {
	a, token := captureSettingsNode(t)
	_, readOnly := grantTestAutomation(t, a, []string{"read"}, map[string][]string{"node": {"*"}})
	_, otherNode := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {"elsewhere"}})
	write := func(token, operation string, args any) automation.Response {
		return testAutomationCall(a, token, operation, operations.NewID(time.Now()), args)
	}
	p := a.Input.CaptureStatus().Desired
	patch := func(fields map[string]any) map[string]any {
		fields["settings"] = "capture"
		fields["expected_revision"] = p.Revision
		return fields
	}
	valid := patch(map[string]any{"hide_chat": false})
	for _, subject := range []string{readOnly, otherNode} {
		for _, reply := range []automation.Response{write(subject, "settings_patch", valid), write(subject, "settings_check_hotkey", map[string]any{"action": "capture", "binding": p.Binding})} {
			if reply.Error == nil || reply.Error.Code != "forbidden" {
				t.Fatal(reply)
			}
		}
	}
	for _, fields := range []map[string]any{
		{}, {"hide_chat": nil}, {"hide_chat": false, "binding": nil}, {"enabled": nil, "hide_chat": false}, {"theme_id": nil, "enabled": false},
		{"reset": true, "enabled": false}, {"hide_chat": true, "locale": "auto"}, {"mode": "silent"}, {"binding": map[string]string{"key": "KeyA"}},
	} {
		reply := write(token, "settings_patch", patch(fields))
		if reply.Error == nil || reply.Error.Code != "invalid_parameters" {
			t.Fatal(fields, reply)
		}
	}
	if legacy := write(token, "settings_check_hotkey", map[string]any{"binding": quickinput.DefaultBinding()}); legacy.Error != nil {
		t.Fatal(legacy)
	}
	for _, action := range []any{"", nil, "other"} {
		reply := write(token, "settings_check_hotkey", map[string]any{"binding": p.Binding, "action": action})
		if reply.Error == nil || reply.Error.Code != "invalid_parameters" {
			t.Fatal(reply)
		}
	}
	collision := write(token, "settings_patch", patch(map[string]any{"binding": quickinput.DefaultBinding()}))
	if collision.Error == nil || collision.Error.Code != "conflict" || collision.Error.MessageKey != "err.quickinput.hotkey_collision" {
		t.Fatal(collision)
	}
	id := operations.NewID(time.Now())
	for range 2 {
		reply := testAutomationCall(a, token, "settings_patch", id, valid)
		if reply.Error != nil || reply.Receipt == nil || !reply.Receipt.Accepted {
			t.Fatal(reply)
		}
	}
	stale := write(token, "settings_patch", valid)
	if stale.Error == nil || stale.Error.Code != "conflict" || stale.Error.MessageKey != "err.quickinput.revision_conflict" {
		t.Fatal(stale)
	}
}

func TestCaptureSettingsDraftAndBatch(t *testing.T) {
	a, token := captureSettingsNode(t)
	p := a.Input.CaptureStatus().Desired
	target := drafts.Target{Kind: "settings", Settings: "capture", Node: a.Config.Get().NodeID, Baseline: p.Revision}
	if err := a.validateLiveTarget("settings", target); err != nil {
		t.Fatal(err)
	}
	valid := map[string]any{"enabled": false, "binding": p.Binding, "hide_chat": true}
	if err := automation.ValidateDraftContent("settings", target, compactResult(valid)); err != nil {
		t.Fatal(err)
	}
	for _, draft := range []map[string]any{
		{"enabled": false, "binding": p.Binding},
		{"enabled": false, "binding": p.Binding, "hide_chat": nil},
		{"enabled": false, "binding": p.Binding, "hide_chat": true, "name": "node"},
	} {
		if err := automation.ValidateDraftContent("settings", target, compactResult(draft)); err == nil {
			t.Fatal("accepted invalid capture draft", draft)
		}
	}
	batch := automation.BatchSubmit{OnError: "continue"}
	for _, hide := range []bool{false, true} {
		batch.Items = append(batch.Items, automation.BatchItem{Operation: "settings_patch", Arguments: compactResult(map[string]any{
			"settings": "capture", "expected_revision": p.Revision, "hide_chat": hide,
		})})
	}
	id := operations.NewID(time.Now())
	reply := testAutomationCall(a, token, "batches_submit", id, batch)
	if reply.Error != nil || reply.Receipt == nil || !reply.Receipt.Accepted {
		t.Fatal(reply)
	}
	await(t, "capture batch completion", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.runningBatches == 0 })
	reply = testAutomationCall(a, token, "batches_get", "", automation.BatchGet{ID: id})
	var page struct {
		Items []struct {
			Receipt operations.Receipt `json:"receipt"`
		} `json:"items"`
	}
	if json.Unmarshal(compactResult(reply.Data), &page) != nil || len(page.Items) != 2 || !page.Items[0].Receipt.Accepted || page.Items[1].Receipt.Code != "conflict" || a.Input.CaptureStatus().Desired.HideChat {
		t.Fatal("batch failed to preserve committed item", reply)
	}
}
