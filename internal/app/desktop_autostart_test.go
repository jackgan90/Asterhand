package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/jackgan90/Asterhand/internal/operations"
)

type stubAppAutoStartBackend struct {
	status   launch.AutoStartStatus
	applyFn  func(ctx context.Context, enabled bool, authorize func() error) (launch.AutoStartStatus, error)
	mutated  int
}

func (b *stubAppAutoStartBackend) Supported() bool   { return b.status.Supported }
func (b *stubAppAutoStartBackend) Mechanism() string { return b.status.Mechanism }
func (b *stubAppAutoStartBackend) Inspect() launch.AutoStartStatus {
	return b.status
}
func (b *stubAppAutoStartBackend) Apply(ctx context.Context, enabled bool, authorize func() error) (launch.AutoStartStatus, error) {
	if b.applyFn != nil {
		return b.applyFn(ctx, enabled, authorize)
	}
	if authorize != nil {
		if err := authorize(); err != nil {
			return b.status, err
		}
	}
	if !b.status.Available {
		return b.status, launch.NewAutoStartError(503, "not_installed", "status.desktop.autostart_not_installed", nil)
	}
	if enabled && b.status.Conflict {
		return b.status, launch.NewAutoStartError(409, "conflict", "err.launch.autostart_conflict", nil)
	}
	b.mutated++
	if enabled {
		b.status.Enabled = true
		b.status.DisabledByOS = false
		b.status.Reason = ""
		b.status.MessageKey = ""
	} else if !b.status.Conflict {
		b.status.Enabled = false
		b.status.DisabledByOS = false
		b.status.Reason = ""
		b.status.MessageKey = ""
	}
	return b.status, nil
}

func TestDesktopAutoStartHTTPAndAutomationEquivalence(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	backend := &stubAppAutoStartBackend{
		status: launch.AutoStartStatus{
			Supported: true,
			Available: true,
			Mechanism: "stub_autostart",
		},
	}
	a.AutoStart = launch.NewAutoStartManagerWithBackend(backend)
	cookie, csrf := loginTestSession(t, a)

	anon := httptest.NewRequest(http.MethodGet, "/api/desktop/autostart", nil)
	anon.Host = a.Address()
	anonRec := httptest.NewRecorder()
	a.local(anonRec, anon)
	if anonRec.Code != 401 {
		t.Fatalf("expected 401 for anonymous GET, got %d", anonRec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/desktop/autostart", nil)
	req.Host = a.Address()
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	a.local(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/desktop/autostart failed: %d %s", rec.Code, rec.Body.String())
	}

	body, _ := json.Marshal(launch.AutoStartChange{Operation: "web-auto-enable-1", Enabled: true})
	noCSRF := httptest.NewRequest(http.MethodPost, "/api/desktop/autostart", bytes.NewReader(body))
	noCSRF.Host = a.Address()
	noCSRF.AddCookie(cookie)
	noCSRFRec := httptest.NewRecorder()
	a.local(noCSRFRec, noCSRF)
	if noCSRFRec.Code != 403 {
		t.Fatalf("expected 403 without CSRF, got %d", noCSRFRec.Code)
	}

	postReq := httptest.NewRequest(http.MethodPost, "/api/desktop/autostart", bytes.NewReader(body))
	postReq.Host = a.Address()
	postReq.AddCookie(cookie)
	postReq.Header.Set("Origin", "http://"+a.Address())
	postReq.Header.Set("X-Asterhand-CSRF", csrf)
	postRec := httptest.NewRecorder()
	a.local(postRec, postReq)
	if postRec.Code != 200 {
		t.Fatalf("POST /api/desktop/autostart failed: %d %s", postRec.Code, postRec.Body.String())
	}

	// Missing or null enabled returns 400 with autostart payload and does not mutate enabled auto-start state.
	for _, rawBody := range []string{`{"operation_id":"web-auto-missing-enabled"}`, `{"operation_id":"web-auto-null-enabled","enabled":null}`} {
		badReq := httptest.NewRequest(http.MethodPost, "/api/desktop/autostart", bytes.NewBufferString(rawBody))
		badReq.Host = a.Address()
		badReq.AddCookie(cookie)
		badReq.Header.Set("Origin", "http://"+a.Address())
		badReq.Header.Set("X-Asterhand-CSRF", csrf)
		badRec := httptest.NewRecorder()
		a.local(badRec, badReq)
		if badRec.Code != 400 || !backend.status.Enabled {
			t.Fatalf("expected 400 keeping enabled=true for %s, got %d %s", rawBody, badRec.Code, badRec.Body.String())
		}
		var rawMap map[string]json.RawMessage
		_ = json.Unmarshal(badRec.Body.Bytes(), &rawMap)
		if _, hasAutoStart := rawMap["autostart"]; !hasAutoStart {
			t.Fatalf("expected autostart payload field for %s: %s", rawBody, badRec.Body.String())
		}
		if _, hasShortcut := rawMap["shortcut"]; hasShortcut {
			t.Fatalf("unexpected shortcut payload field for %s: %s", rawBody, badRec.Body.String())
		}
		var badPayload struct {
			MessageKey string                 `json:"message_key"`
			AutoStart  launch.AutoStartStatus `json:"autostart"`
		}
		_ = json.Unmarshal(badRec.Body.Bytes(), &badPayload)
		if badPayload.MessageKey != "err.launch.autostart_invalid_enabled" || !badPayload.AutoStart.Enabled {
			t.Fatalf("unexpected 400 autostart payload for %s: %+v", rawBody, badPayload)
		}
	}

	// Explicit enabled=false via HTTP disables auto-start cleanly, then re-enable for automation checks.
	offHTTPReq := httptest.NewRequest(http.MethodPost, "/api/desktop/autostart", bytes.NewBufferString(`{"operation_id":"web-auto-disable-1","enabled":false}`))
	offHTTPReq.Host = a.Address()
	offHTTPReq.AddCookie(cookie)
	offHTTPReq.Header.Set("Origin", "http://"+a.Address())
	offHTTPReq.Header.Set("X-Asterhand-CSRF", csrf)
	offHTTPRec := httptest.NewRecorder()
	a.local(offHTTPRec, offHTTPReq)
	if offHTTPRec.Code != 200 || backend.status.Enabled {
		t.Fatalf("expected explicit false HTTP disable to succeed, got %d %s", offHTTPRec.Code, offHTTPRec.Body.String())
	}
	reEnableReq := httptest.NewRequest(http.MethodPost, "/api/desktop/autostart", bytes.NewBufferString(`{"operation_id":"web-auto-enable-2","enabled":true}`))
	reEnableReq.Host = a.Address()
	reEnableReq.AddCookie(cookie)
	reEnableReq.Header.Set("Origin", "http://"+a.Address())
	reEnableReq.Header.Set("X-Asterhand-CSRF", csrf)
	reEnableRec := httptest.NewRecorder()
	a.local(reEnableRec, reEnableReq)
	if reEnableRec.Code != 200 || !backend.status.Enabled {
		t.Fatalf("expected re-enable HTTP POST to succeed, got %d %s", reEnableRec.Code, reEnableRec.Body.String())
	}

	_, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {"*"}})
	getReply := testAutomationCall(a, token, "settings_get", "", automation.Empty{})
	if getReply.Error != nil {
		t.Fatalf("settings_get failed: %+v", getReply.Error)
	}
	var settingsData struct {
		AutoStart launch.AutoStartStatus `json:"auto_start"`
	}
	_ = json.Unmarshal(compactResult(getReply.Data), &settingsData)
	if !settingsData.AutoStart.Enabled || settingsData.AutoStart.LastOperation != "web-auto-enable-2" {
		t.Fatalf("settings_get mismatch: %+v", settingsData.AutoStart)
	}

	offID := operations.NewID(time.Now())
	offReply := testAutomationCall(a, token, "settings_auto_start", offID, automation.AutoStart{Enabled: false})
	if offReply.Error != nil || offReply.Receipt == nil || offReply.Receipt.State != "completed" || !offReply.Receipt.Accepted {
		t.Fatalf("settings_auto_start disable failed: %+v", offReply)
	}
	replayReply := testAutomationCall(a, token, "settings_auto_start", offID, automation.AutoStart{Enabled: false})
	if replayReply.Error != nil || replayReply.Receipt == nil || replayReply.Receipt.State != "completed" {
		t.Fatalf("idempotent replay failed: %+v", replayReply)
	}
}

func TestDesktopAutoStartConflictsStoppingAndRecovery(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	backend := &stubAppAutoStartBackend{
		status: launch.AutoStartStatus{
			Supported:  true,
			Available:  true,
			Conflict:   true,
			Mechanism:  "stub_autostart",
			Reason:     "conflict",
			MessageKey: "err.launch.autostart_conflict",
		},
	}
	a.AutoStart = launch.NewAutoStartManagerWithBackend(backend)
	cookie, csrf := loginTestSession(t, a)
	p, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {"*"}})

	conflictBody, _ := json.Marshal(launch.AutoStartChange{Operation: "web-auto-conflict", Enabled: true})
	cReq := httptest.NewRequest(http.MethodPost, "/api/desktop/autostart", bytes.NewReader(conflictBody))
	cReq.Host = a.Address()
	cReq.AddCookie(cookie)
	cReq.Header.Set("Origin", "http://"+a.Address())
	cReq.Header.Set("X-Asterhand-CSRF", csrf)
	cReq.Header.Set("X-Asterhand-Locale", "en-US")
	cRec := httptest.NewRecorder()
	a.local(cRec, cReq)
	if cRec.Code != 409 {
		t.Fatalf("expected 409 conflict, got %d %s", cRec.Code, cRec.Body.String())
	}

	cReply := testAutomationCall(a, token, "settings_auto_start", operations.NewID(time.Now()), automation.AutoStart{Enabled: true})
	if cReply.Error == nil || cReply.Error.Code != "conflict" || cReply.Receipt == nil || cReply.Receipt.State != "rejected" {
		t.Fatalf("expected automation conflict rejection, got: %+v", cReply)
	}

	// Interrupted receipt for disable stays pending when OS still has DisabledByOS=true, and completes cleanly afterwards.
	backend.status = launch.AutoStartStatus{Supported: true, Available: true, DisabledByOS: true, Mechanism: "stub_autostart", Reason: "disabled_by_os", MessageKey: "status.desktop.autostart_disabled_by_os"}
	nodeID := a.Config.Get().NodeID
	opID := operations.NewID(time.Now())
	identity := operations.Identity{
		Actor:  p.ID,
		Node:   nodeID,
		ID:     opID,
		Name:   "settings_auto_start",
		Digest: operations.Hash(automation.AutoStart{Enabled: false}),
		Target: nodeID,
	}
	if _, _, err := a.Store.Begin(identity, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.SaveAutomationState(operations.State{
		Identity: identity,
		Instance: "prior-instance",
		Updated:  time.Now().UnixMilli(),
		Data:     compactResult(map[string]any{"enabled": false, "phase": "started"}),
	}); err != nil {
		t.Fatal(err)
	}
	pendingReply := testAutomationCall(a, token, "operations_get", "", struct {
		ID string `json:"operation_id"`
	}{ID: opID})
	var pendingReceipt operations.Receipt
	_ = json.Unmarshal(compactResult(pendingReply.Data), &pendingReceipt)
	if pendingReceipt.State != "prepared" {
		t.Fatalf("expected interrupted disable with disabled_by_os to remain prepared, got: %+v", pendingReceipt)
	}

	backend.status.DisabledByOS = false
	backend.status.Reason = ""
	backend.status.MessageKey = ""
	doneReply := testAutomationCall(a, token, "operations_get", "", struct {
		ID string `json:"operation_id"`
	}{ID: opID})
	var doneReceipt operations.Receipt
	_ = json.Unmarshal(compactResult(doneReply.Data), &doneReceipt)
	if doneReceipt.State != "completed" || !doneReceipt.Accepted {
		t.Fatalf("expected reconciled completed receipt, got: %+v", doneReceipt)
	}
	stRecord, err := a.Store.AutomationState(identity)
	if err != nil || !stRecord.Complete {
		t.Fatalf("expected AutomationState marked Complete after recovery, err=%v state=%+v", err, stRecord)
	}

	if !a.RequestStop(true) {
		t.Fatal("failed to transition node to stopping")
	}
	stopBody, _ := json.Marshal(launch.AutoStartChange{Operation: "web-auto-stopping", Enabled: false})
	sReq := httptest.NewRequest(http.MethodPost, "/api/desktop/autostart", bytes.NewReader(stopBody))
	sReq.Host = a.Address()
	sReq.AddCookie(cookie)
	sReq.Header.Set("Origin", "http://"+a.Address())
	sReq.Header.Set("X-Asterhand-CSRF", csrf)
	sRec := httptest.NewRecorder()
	a.local(sRec, sReq)
	if sRec.Code != 503 {
		t.Fatalf("expected 503 while stopping, got %d %s", sRec.Code, sRec.Body.String())
	}
}

func TestDesktopAutoStartHTTPPostLockStopRejectsWrite(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	cookie, csrf := loginTestSession(t, a)
	backend := &stubAppAutoStartBackend{
		status: launch.AutoStartStatus{
			Supported: true,
			Available: true,
			Mechanism: "stub_autostart",
		},
	}
	backend.applyFn = func(_ context.Context, _ bool, authorize func() error) (launch.AutoStartStatus, error) {
		a.RequestStop(true)
		if authorize != nil {
			if err := authorize(); err != nil {
				return backend.status, err
			}
		}
		backend.mutated++
		backend.status.Enabled = true
		return backend.status, nil
	}
	a.AutoStart = launch.NewAutoStartManagerWithBackend(backend)

	req := httptest.NewRequest(http.MethodPost, "/api/desktop/autostart", bytes.NewBufferString(`{"operation_id":"web-auto-mid-stop","enabled":true}`))
	req.Host = a.Address()
	req.AddCookie(cookie)
	req.Header.Set("Origin", "http://"+a.Address())
	req.Header.Set("X-Asterhand-CSRF", csrf)
	req.Header.Set("X-Asterhand-Locale", "en-US")
	rec := httptest.NewRecorder()
	a.local(rec, req)
	if rec.Code != 503 {
		t.Fatalf("expected 503 when stopping after entering operation, got %d %s", rec.Code, rec.Body.String())
	}
	if backend.mutated != 0 || backend.status.Enabled {
		t.Fatalf("expected zero mutations when post-lock Authorize rejected, mutated=%d status=%+v", backend.mutated, backend.status)
	}
	var rawMap map[string]json.RawMessage
	_ = json.Unmarshal(rec.Body.Bytes(), &rawMap)
	if _, hasAutoStart := rawMap["autostart"]; !hasAutoStart {
		t.Fatalf("expected autostart payload field in %s", rec.Body.String())
	}
	if _, hasShortcut := rawMap["shortcut"]; hasShortcut {
		t.Fatalf("unexpected shortcut payload field in %s", rec.Body.String())
	}
	var payload struct {
		MessageKey string                 `json:"message_key"`
		AutoStart  launch.AutoStartStatus `json:"autostart"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	if payload.MessageKey != "err.app.node_stopping" || payload.AutoStart.Enabled {
		t.Fatalf("unexpected mid-stop autostart payload: %+v", payload)
	}
}

func TestDesktopAutoStartPartialWriteAndAuthRevocation(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	p, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {"*"}})

	// 1. Partial write returns non-terminal receipt ("unknown") that reconciles once OS state converges.
	backend := &stubAppAutoStartBackend{
		status: launch.AutoStartStatus{Supported: true, Available: true, Mechanism: "stub_autostart"},
	}
	backend.applyFn = func(_ context.Context, enabled bool, authorize func() error) (launch.AutoStartStatus, error) {
		backend.status.Enabled = enabled
		backend.status.DisabledByOS = true
		ae := launch.NewAutoStartError(503, "io_error", "err.launch.autostart_update_failed", map[string]string{"err": "clear denied"})
		ae.Partial = true
		return backend.status, ae
	}
	a.AutoStart = launch.NewAutoStartManagerWithBackend(backend)

	partialID := operations.NewID(time.Now())
	partialReply := testAutomationCall(a, token, "settings_auto_start", partialID, automation.AutoStart{Enabled: true})
	if partialReply.Receipt == nil || partialReply.Receipt.State != "unknown" {
		t.Fatalf("expected partial commit to preserve non-terminal unknown receipt, got: %+v", partialReply)
	}
	backend.status.DisabledByOS = false
	reconciledReply := testAutomationCall(a, token, "operations_get", "", struct {
		ID string `json:"operation_id"`
	}{ID: partialID})
	var reconciledReceipt operations.Receipt
	_ = json.Unmarshal(compactResult(reconciledReply.Data), &reconciledReceipt)
	if reconciledReceipt.State != "completed" || !reconciledReceipt.Accepted {
		t.Fatalf("expected partial commit receipt reconciled to completed, got: %+v", reconciledReceipt)
	}

	// 2. Rolled-back io_error (Partial=false) marks terminal rejected and Complete=true.
	rollbackBackend := &stubAppAutoStartBackend{
		status: launch.AutoStartStatus{Supported: true, Available: true, Mechanism: "stub_autostart"},
	}
	rollbackBackend.applyFn = func(_ context.Context, _ bool, _ func() error) (launch.AutoStartStatus, error) {
		ae := launch.NewAutoStartError(503, "io_error", "err.launch.autostart_update_failed", map[string]string{"err": "rolled back"})
		ae.Partial = false
		return rollbackBackend.status, ae
	}
	a.AutoStart = launch.NewAutoStartManagerWithBackend(rollbackBackend)
	rbID := operations.NewID(time.Now())
	rbReply := testAutomationCall(a, token, "settings_auto_start", rbID, automation.AutoStart{Enabled: true})
	if rbReply.Receipt == nil || rbReply.Receipt.State != "rejected" {
		t.Fatalf("expected rolled-back io_error to record terminal rejected, got: %+v", rbReply)
	}

	// 3. Authorization revoked after lock entry aborts before mutation.
	revokedBackend := &stubAppAutoStartBackend{
		status: launch.AutoStartStatus{Supported: true, Available: true, Mechanism: "stub_autostart"},
	}
	revokedBackend.applyFn = func(_ context.Context, _ bool, authorize func() error) (launch.AutoStartStatus, error) {
		prevAuth := a.Automation.Registry.Authorize
		a.Automation.Registry.Authorize = func(candidate string) (automation.Principal, error) {
			if candidate == token {
				revoked := p
				revoked.Roles = []string{"read"}
				return revoked, nil
			}
			return prevAuth(candidate)
		}
		if authorize != nil {
			if err := authorize(); err != nil {
				return revokedBackend.status, err
			}
		}
		revokedBackend.mutated++
		return revokedBackend.status, nil
	}
	a.AutoStart = launch.NewAutoStartManagerWithBackend(revokedBackend)
	revokedReply := testAutomationCall(a, token, "settings_auto_start", operations.NewID(time.Now()), automation.AutoStart{Enabled: true})
	if revokedReply.Error == nil || revokedReply.Error.Code != "forbidden" {
		t.Fatalf("expected forbidden after role revocation during lock wait, got: %+v", revokedReply)
	}
	if revokedBackend.mutated != 0 {
		t.Fatalf("expected zero mutations after post-lock authorization revocation, got %d", revokedBackend.mutated)
	}

	// 4. In-flight prepared call is never prematurely reconciled as completed even when OS state already matches.
	p2, inFlightToken := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {"*"}})
	entered := make(chan struct{})
	release := make(chan struct{})
	inFlightBackend := &stubAppAutoStartBackend{
		status: launch.AutoStartStatus{Supported: true, Available: true, Enabled: true, Mechanism: "stub_autostart"},
	}
	inFlightBackend.applyFn = func(_ context.Context, _ bool, _ func() error) (launch.AutoStartStatus, error) {
		close(entered)
		<-release
		return inFlightBackend.status, launch.NewAutoStartError(503, "busy", "err.launch.mutex_busy", nil)
	}
	a.AutoStart = launch.NewAutoStartManagerWithBackend(inFlightBackend)
	inFlightID := operations.NewID(time.Now())
	doneCh := make(chan automation.Response, 1)
	go func() {
		doneCh <- testAutomationCall(a, inFlightToken, "settings_auto_start", inFlightID, automation.AutoStart{Enabled: true})
	}()
	<-entered
	midReply := testAutomationCall(a, inFlightToken, "operations_get", "", struct {
		ID string `json:"operation_id"`
	}{ID: inFlightID})
	var midReceipt operations.Receipt
	_ = json.Unmarshal(compactResult(midReply.Data), &midReceipt)
	if midReceipt.State != "prepared" {
		close(release)
		t.Fatalf("expected in-flight receipt to stay prepared rather than prematurely completing, got: %+v", midReceipt)
	}
	close(release)
	finalResp := <-doneCh
	if finalResp.Receipt == nil || finalResp.Receipt.State != "rejected" || finalResp.Error == nil || finalResp.Error.Code != "busy" {
		t.Fatalf("expected original busy rejection preserved after lock failure, got: %+v", finalResp)
	}

	// 5. Interrupted receipt whose AutomationState already recorded phase=rejected repairs to terminal rejected receipt.
	rejID := operations.NewID(time.Now())
	rejIdentity := operations.Identity{
		Actor:  p2.ID,
		Node:   a.Config.Get().NodeID,
		ID:     rejID,
		Name:   "settings_auto_start",
		Digest: operations.Hash(automation.AutoStart{Enabled: true}),
		Target: a.Config.Get().NodeID,
	}
	if _, _, err := a.Store.Begin(rejIdentity, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.SaveAutomationState(operations.State{
		Identity: rejIdentity,
		Instance: "prior-instance",
		Complete: true,
		Updated:  time.Now().UnixMilli(),
		Data:     compactResult(map[string]any{"enabled": true, "phase": "rejected", "code": "conflict"}),
	}); err != nil {
		t.Fatal(err)
	}
	rejRepair := testAutomationCall(a, inFlightToken, "operations_get", "", struct {
		ID string `json:"operation_id"`
	}{ID: rejID})
	var repairedReceipt operations.Receipt
	_ = json.Unmarshal(compactResult(rejRepair.Data), &repairedReceipt)
	if repairedReceipt.State != "rejected" || repairedReceipt.Accepted || repairedReceipt.Code != "conflict" {
		t.Fatalf("expected interrupted phase=rejected repaired to terminal rejected(conflict), got: %+v", repairedReceipt)
	}
}
