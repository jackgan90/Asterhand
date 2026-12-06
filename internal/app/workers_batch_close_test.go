package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func workerBatchCloseHTTP(t *testing.T, a *App) func(method string, body any, authenticated, csrf, origin bool) *httptest.ResponseRecorder {
	t.Helper()
	login := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(compactResult(map[string]string{"token": a.loginToken})))
	login.Host = a.Address()
	login.Header.Set("Origin", "http://"+a.Address())
	recorder := httptest.NewRecorder()
	a.local(recorder, login)
	if recorder.Code != http.StatusOK {
		t.Fatalf("login failed: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var auth map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &auth); err != nil {
		t.Fatal(err)
	}
	cookie := recorder.Result().Cookies()[0]
	return func(method string, body any, authenticated, csrf, origin bool) *httptest.ResponseRecorder {
		var reader *bytes.Reader
		if body != nil {
			reader = bytes.NewReader(compactResult(body))
		} else {
			reader = bytes.NewReader(nil)
		}
		r := httptest.NewRequest(method, "/api/workers/close-batch", reader)
		r.Host = a.Address()
		if origin {
			r.Header.Set("Origin", "http://"+a.Address())
		} else {
			r.Header.Set("Origin", "https://untrusted.invalid")
		}
		if authenticated {
			r.AddCookie(cookie)
		}
		if csrf {
			r.Header.Set("X-Asterhand-CSRF", auth["csrf"])
		}
		out := httptest.NewRecorder()
		a.local(out, r)
		return out
	}
}

func TestWorkerBatchClosePartialResultsReplayAndNotify(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var closeNotifyOnce sync.Once
	adapter := &stubWorkerAdapter{
		startFn: func(ctx context.Context, handle workers.ThreadHandle, spec workers.TurnStartSpec, onEvent func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
			closeNotifyOnce.Do(func() { close(entered) })
			ch := make(chan workers.TurnOutcome, 1)
			go func() {
				<-release
				ch <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "nt_busy"}
			}()
			return "nt_busy", ch, nil
		},
	}
	n, ws, _ := setupM1WorkerNode(t, adapter)
	defer close(release)
	a := n.app

	w1, err := a.Workers.Create(context.Background(), workers.CreateInput{
		OperationID: operations.NewID(time.Now()), HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "idle-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	wBusy, err := a.Workers.Create(context.Background(), workers.CreateInput{
		OperationID: operations.NewID(time.Now()), HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "busy-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	w2, err := a.Workers.Create(context.Background(), workers.CreateInput{
		OperationID: operations.NewID(time.Now()), HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "idle-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Workers.Send(context.Background(), workers.SendInput{
		OperationID: operations.NewID(time.Now()), WorkerID: wBusy.ID, Prompt: "keep busy",
	}); err != nil {
		t.Fatal(err)
	}
	<-entered

	call := workerBatchCloseHTTP(t, a)
	doneCh := a.workersDone()
	body := map[string]any{
		"items": []workerCloseItem{
			{WorkerID: w1.ID, Operation: operations.NewIDFor("workers_close", time.Now())},
			{WorkerID: wBusy.ID, Operation: operations.NewIDFor("workers_close", time.Now())},
			{WorkerID: w2.ID, Operation: operations.NewIDFor("workers_close", time.Now())},
		},
	}
	for attempt := range 2 {
		out := call(http.MethodPost, body, true, true, true)
		var resp struct {
			Results []automation.Response `json:"results"`
		}
		if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &resp) != nil || len(resp.Results) != 3 {
			t.Fatalf("attempt %d: code=%d body=%s", attempt, out.Code, out.Body.String())
		}
		if attempt == 0 {
			select {
			case <-doneCh:
			case <-time.After(time.Second):
				t.Fatal("expected close-batch to notify worker observers")
			}
		}
		for _, idx := range []int{0, 2} {
			if resp.Results[idx].Error != nil || resp.Results[idx].Receipt == nil || resp.Results[idx].Receipt.State != "completed" {
				t.Fatalf("expected completed receipt at index %d, got %+v", idx, resp.Results[idx])
			}
		}
		if resp.Results[1].Error == nil || resp.Results[1].Error.Code != "worker_busy" {
			t.Fatalf("expected worker_busy at index 1, got %+v", resp.Results[1])
		}
	}

	active, err := a.Workers.List(ws.RootPath, ws.ID, false, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].ID != wBusy.ID {
		t.Fatalf("expected only busy worker active after batch archive, got %+v", active)
	}
}

func TestWorkerBatchClosePreflightAndAuthentication(t *testing.T) {
	n, ws, _ := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	w, err := a.Workers.Create(context.Background(), workers.CreateInput{
		OperationID: operations.NewID(time.Now()), HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "preserved",
	})
	if err != nil {
		t.Fatal(err)
	}
	call := workerBatchCloseHTTP(t, a)
	validItem := workerCloseItem{WorkerID: w.ID, Operation: operations.NewIDFor("workers_close", time.Now())}
	validBody := map[string]any{"items": []workerCloseItem{validItem}}

	if out := call(http.MethodGet, nil, true, true, true); out.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d", out.Code)
	}
	for _, access := range [][3]bool{{false, true, true}, {true, false, true}, {true, true, false}} {
		out := call(http.MethodPost, validBody, access[0], access[1], access[2])
		if out.Code != http.StatusUnauthorized && out.Code != http.StatusForbidden {
			t.Fatalf("expected 401/403 for access=%v, got %d", access, out.Code)
		}
	}

	dupID := workerCloseItem{WorkerID: w.ID, Operation: operations.NewIDFor("workers_close", time.Now())}
	dupOp := workerCloseItem{WorkerID: "wkr_other", Operation: validItem.Operation}
	badSpace := workerCloseItem{WorkerID: " " + w.ID, Operation: operations.NewIDFor("workers_close", time.Now())}
	badOp := workerCloseItem{WorkerID: w.ID, Operation: "bad_op"}
	tooMany := make([]workerCloseItem, 33)
	for i := range tooMany {
		tooMany[i] = workerCloseItem{WorkerID: "wkr_" + string(rune('a'+i%26)) + "_" + operations.NewID(time.Now()), Operation: operations.NewIDFor("workers_close", time.Now())}
	}
	for _, items := range [][]workerCloseItem{
		{},
		{validItem, dupID},
		{validItem, dupOp},
		{badSpace},
		{badOp},
		tooMany,
	} {
		if out := call(http.MethodPost, map[string]any{"items": items}, true, true, true); out.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid items %+v, got %d body=%s", len(items), out.Code, out.Body.String())
		}
	}
	if out := call(http.MethodPost, map[string]any{"items": []workerCloseItem{validItem}, "all": true}, true, true, true); out.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown field, got %d", out.Code)
	}

	// Trailing JSON after valid object must be rejected.
	r := httptest.NewRequest(http.MethodPost, "/api/workers/close-batch", strings.NewReader(string(compactResult(validBody))+"{}"))
	r.Host = a.Address()
	r.Header.Set("Origin", "http://"+a.Address())
	login := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(compactResult(map[string]string{"token": a.loginToken})))
	login.Host = a.Address()
	login.Header.Set("Origin", "http://"+a.Address())
	recLogin := httptest.NewRecorder()
	a.local(recLogin, login)
	var auth map[string]string
	_ = json.Unmarshal(recLogin.Body.Bytes(), &auth)
	r.AddCookie(recLogin.Result().Cookies()[0])
	r.Header.Set("X-Asterhand-CSRF", auth["csrf"])
	recTrail := httptest.NewRecorder()
	a.local(recTrail, r)
	if recTrail.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for trailing JSON, got %d", recTrail.Code)
	}

	got, err := a.Workers.GetWorker(w.ID, ws.ID)
	if err != nil || got.State != workers.WorkerIdle {
		t.Fatalf("invalid batch must have zero side effects, got %+v err=%v", got, err)
	}
}

func TestWorkerBatchCloseAutomationEquivalence(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	adapter := &stubWorkerAdapter{
		startFn: func(ctx context.Context, handle workers.ThreadHandle, spec workers.TurnStartSpec, onEvent func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
			once.Do(func() { close(entered) })
			ch := make(chan workers.TurnOutcome, 1)
			go func() {
				<-release
				ch <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "nt_eq"}
			}()
			return "nt_eq", ch, nil
		},
	}
	n, ws, callerTok := setupM1WorkerNode(t, adapter)
	defer close(release)
	a := n.app

	wIdle, err := a.Workers.Create(context.Background(), workers.CreateInput{
		OperationID: operations.NewID(time.Now()), HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "eq-idle",
	})
	if err != nil {
		t.Fatal(err)
	}
	wBusy, err := a.Workers.Create(context.Background(), workers.CreateInput{
		OperationID: operations.NewID(time.Now()), HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "eq-busy",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Workers.Send(context.Background(), workers.SendInput{
		OperationID: operations.NewID(time.Now()), WorkerID: wBusy.ID, Prompt: "busy",
	}); err != nil {
		t.Fatal(err)
	}
	<-entered

	// Denied without workers scope for target worker.
	_, scopedTok := grantTestAutomation(t, a, []string{"read", "execute"}, map[string][]string{"workers": {"unrelated"}})
	denied := testAutomationCall(a, scopedTok, "batches_submit", operations.NewID(time.Now()), automation.BatchSubmit{
		Items: []automation.BatchItem{{
			Operation: "workers_close",
			Arguments: compactResult(workerCloseInput{WorkerID: wIdle.ID, WorkspaceID: ws.ID}),
		}},
	})
	if denied.Error == nil || denied.Error.Code != "forbidden" {
		t.Fatalf("expected forbidden for unscoped worker in batches_submit, got %+v", denied)
	}

	// Authorized caller executes batches_submit with workers_close (on_error=continue) and reads batches_get.
	batchID := operations.NewIDFor("batches_submit", time.Now())
	doneCh := a.workersDone()
	sub := testAutomationCall(a, callerTok, "batches_submit", batchID, automation.BatchSubmit{
		OnError: "continue",
		Items: []automation.BatchItem{
			{Operation: "workers_close", Arguments: compactResult(workerCloseInput{WorkerID: wIdle.ID, WorkspaceID: ws.ID})},
			{Operation: "workers_close", Arguments: compactResult(workerCloseInput{WorkerID: wBusy.ID, WorkspaceID: ws.ID})},
		},
	})
	if sub.Error != nil || !sub.Receipt.Accepted {
		t.Fatalf("batches_submit workers_close failed: %+v", sub)
	}
	await(t, "worker batch finished", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.runningBatches == 0 })
	select {
	case <-doneCh:
	case <-time.After(time.Second):
		t.Fatal("expected automation workers_close batch to notify worker observers")
	}

	get := testAutomationCall(a, callerTok, "batches_get", "", automation.BatchGet{ID: batchID})
	if get.Error != nil {
		t.Fatalf("batches_get failed: %+v", get.Error)
	}
	raw, _ := json.Marshal(get.Data)
	var view struct {
		Complete bool `json:"complete"`
		Items    []struct {
			State   string              `json:"state"`
			Receipt *operations.Receipt `json:"receipt"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &view); err != nil || !view.Complete || len(view.Items) != 2 {
		t.Fatalf("unexpected batches_get payload: %s err=%v", raw, err)
	}
	if view.Items[0].State != "completed" {
		t.Fatalf("expected first item completed, got %+v", view.Items[0])
	}
	if view.Items[1].State != "rejected" || view.Items[1].Receipt == nil || view.Items[1].Receipt.Code != "worker_busy" {
		t.Fatalf("expected second item rejected worker_busy, got %+v", view.Items[1])
	}
}
