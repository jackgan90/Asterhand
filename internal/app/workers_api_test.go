package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func TestWorkersAPIRouting(t *testing.T) {
	app := &App{Workers: &workers.Service{}}
	check := func(a *App, method, path string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		a.api(rec, httptest.NewRequest(method, "/api/workers/"+path, nil))
		if rec.Code != want {
			t.Errorf("%s %s returned %d, want %d", method, path, rec.Code, want)
		}
	}
	for _, path := range []string{"list", "get", "turns", "result", "logs", "interactions"} {
		check(app, http.MethodPost, path, http.StatusMethodNotAllowed)
	}
	for _, path := range []string{"action", "close-batch", "interactions/decide", "session-auto-approve"} {
		check(app, http.MethodGet, path, http.StatusMethodNotAllowed)
	}
	check(app, http.MethodGet, "unknown", http.StatusNotFound)
	check(&App{}, http.MethodGet, "list", http.StatusServiceUnavailable)
}

func TestWorkersAPIAndAutomationSharePromptCursorAndArchiveState(t *testing.T) {
	n, ws, token := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	created := testAutomationCall(a, token, "workers_create", operations.NewID(time.Now()), workerCreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "web-reviewer", AccessMode: harnesses.AccessReadOnly,
	})
	if created.Error != nil {
		t.Fatal(created.Error)
	}
	id := created.Data.(workers.Worker).ID
	const prompt = "首轮 review"
	sent := testAutomationCall(a, token, "workers_send", operations.NewID(time.Now()), workerSendInput{
		WorkerID: id, WorkspaceID: ws.ID, Prompt: prompt,
	})
	if sent.Error != nil {
		t.Fatal(sent.Error)
	}
	turnID := sent.Data.(workers.Turn).ID
	waited := testAutomationCall(a, token, "workers_wait", "", workerWaitInput{
		TurnID: turnID, WorkspaceID: ws.ID, WaitSeconds: automation.Int(5),
	})
	if waited.Error != nil || waited.Data.(workerWaitView).State != workers.TurnCompleted {
		t.Fatalf("turn did not complete: %+v", waited)
	}

	// Four bytes would split the second character. Both APIs use byte offsets.
	rec := httptest.NewRecorder()
	a.api(rec, httptest.NewRequest(http.MethodGet, "/api/workers/result?part=prompt&max_bytes=4&turn_id="+turnID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("read prompt: %d %s", rec.Code, rec.Body)
	}
	var first workers.ResultPage
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.Part != "prompt" || first.Text != "首" || first.NextCursor != "3" || first.Complete {
		t.Fatalf("unexpected first page: %+v", first)
	}
	result := testAutomationCall(a, token, "workers_result", "", workerResultInput{
		TurnID: turnID, WorkspaceID: ws.ID, Part: first.Part, Cursor: first.NextCursor,
	})
	if result.Error != nil {
		t.Fatal(result.Error)
	}
	if rest := result.Data.(workers.ResultPage); !rest.Complete || first.Text+rest.Text != prompt {
		t.Fatalf("unexpected continuation: %+v", rest)
	}

	rec = httptest.NewRecorder()
	body := strings.NewReader(`{"action":"close","worker_id":"` + id + `"}`)
	a.api(rec, httptest.NewRequest(http.MethodPost, "/api/workers/action", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("archive worker: %d %s", rec.Code, rec.Body)
	}
	got := testAutomationCall(a, token, "workers_get", "", workerGetInput{WorkerID: id, WorkspaceID: ws.ID})
	if got.Error != nil || got.Data.(workerGetView).Worker.State != workers.WorkerClosed {
		t.Fatalf("archive not visible through workers_get: %+v", got)
	}
}

func TestWorkersWebInteractionsAPIExposesFullApprovalDetails(t *testing.T) {
	doneCh := make(chan workers.TurnOutcome, 1)
	adapter := &stubWorkerAdapter{
		startFn: func(_ context.Context, _ workers.ThreadHandle, spec workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
			go func() {
				_, _ = spec.OnInteraction(t.Context(), workers.InteractionRequest{
					Kind:             workers.InteractionApproval,
					ToolName:         "permissions",
					Summary:          "Grant permissions",
					Command:          "go test ./...",
					Workdir:          `F:\Asterhand\pkg`,
					Paths:            []string{`F:\out`, `F:\docs`},
					WritePaths:       []string{`F:\out`},
					ReadPaths:        []string{`F:\docs`},
					NetworkRequested: true,
					NetworkTarget:    "https://api.github.com",
					ScopeIncomplete:  true,
					Reason:           "Need out write, docs read, and registry access",
				})
				doneCh <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "nt-web-perm"}
			}()
			return "nt-web-perm", doneCh, nil
		},
	}
	n, ws, token := setupM1WorkerNode(t, adapter)
	a := n.app
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: harnesses.HarnessCodex, AllowWorkspaceWrite: new(true),
	}); err != nil {
		t.Fatal(err)
	}
	created := testAutomationCall(a, token, "workers_create", operations.NewID(time.Now()), workerCreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "web-perm", AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: workers.ApprovalModeAskHuman,
	})
	if created.Error != nil {
		t.Fatal(created.Error)
	}
	wID := created.Data.(workers.Worker).ID
	sent := testAutomationCall(a, token, "workers_send", operations.NewID(time.Now()), workerSendInput{
		WorkerID: wID, WorkspaceID: ws.ID, Prompt: "Run build",
	})
	if sent.Error != nil {
		t.Fatal(sent.Error)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(a.Workers.ListHumanInteractions()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(a.Workers.ListHumanInteractions()) != 1 {
		t.Fatalf("expected 1 pending human approval, got %d", len(a.Workers.ListHumanInteractions()))
	}

	assertFullItem := func(item map[string]any, source string) {
		t.Helper()
		if item["workdir"] != `F:\Asterhand\pkg` || item["network_requested"] != true ||
			item["network_target"] != "https://api.github.com" || item["scope_incomplete"] != true {
			t.Fatalf("%s missing workdir/network/scope fields: %+v", source, item)
		}
		wp, _ := item["write_paths"].([]any)
		rp, _ := item["read_paths"].([]any)
		if len(wp) != 1 || wp[0] != `F:\out` || len(rp) != 1 || rp[0] != `F:\docs` {
			t.Fatalf("%s missing split read/write paths: %+v", source, item)
		}
	}

	// /api/workers/interactions
	recInt := httptest.NewRecorder()
	a.api(recInt, httptest.NewRequest(http.MethodGet, "/api/workers/interactions", nil))
	if recInt.Code != http.StatusOK {
		t.Fatalf("/api/workers/interactions failed: %d %s", recInt.Code, recInt.Body)
	}
	var intResp map[string]any
	_ = json.Unmarshal(recInt.Body.Bytes(), &intResp)
	items := intResp["items"].([]any)
	assertFullItem(items[0].(map[string]any), "/api/workers/interactions")
	reqID := items[0].(map[string]any)["request_id"].(string)

	// /api/workers/list
	recList := httptest.NewRecorder()
	a.api(recList, httptest.NewRequest(http.MethodGet, "/api/workers/list", nil))
	if recList.Code != http.StatusOK {
		t.Fatalf("/api/workers/list failed: %d %s", recList.Code, recList.Body)
	}
	var listResp map[string]any
	_ = json.Unmarshal(recList.Body.Bytes(), &listResp)
	listInts := listResp["interactions"].([]any)
	assertFullItem(listInts[0].(map[string]any), "/api/workers/list")

	// Resolve via /api/workers/interactions/decide
	recDec := httptest.NewRecorder()
	a.api(recDec, httptest.NewRequest(http.MethodPost, "/api/workers/interactions/decide",
		strings.NewReader(`{"request_id":"`+reqID+`","decision":"allow_once"}`)))
	if recDec.Code != http.StatusOK {
		t.Fatalf("/api/workers/interactions/decide failed: %d %s", recDec.Code, recDec.Body)
	}
}

func TestBuildNotificationWorkerInteractionsPreservesLongCommandAndMarksTruncation(t *testing.T) {
	roundTrip := func(t *testing.T, items []notifwire.WorkerInteraction) []notifwire.WorkerInteraction {
		t.Helper()
		var buf bytes.Buffer
		msg := hostipc.Message{
			Version: hostipc.Version,
			Session: "session-popup-test-01",
			Kind:    hostipc.NotificationFrame,
			Notifications: &notifwire.Snapshot{
				Revision:     1,
				Theme:        "star",
				Locale:       "zh-CN",
				Interactions: items,
			},
		}
		if err := hostipc.Write(&buf, msg, false); err != nil {
			t.Fatalf("hostipc.Write rejected notification frame: %v", err)
		}
		got, err := hostipc.Read(&buf, false)
		if err != nil {
			t.Fatalf("hostipc.Read rejected notification frame: %v", err)
		}
		if got.Notifications == nil {
			t.Fatal("decoded frame missing Notifications payload")
		}
		return got.Notifications.Interactions
	}

	longCmd := strings.Repeat("Write-Output 'ok'; ", 900) // 17,100 bytes (> old 16 KiB validator, < 32 KiB budget)
	items := buildNotificationWorkerInteractions([]workers.InteractionDetails{{
		InteractionView: workers.InteractionView{
			RequestID:      "wir_long_ok",
			Kind:           workers.InteractionApproval,
			WorkerID:       "w1",
			HarnessID:      harnesses.HarnessCodex,
			TurnID:         "t1",
			ToolName:       "commandExecution",
			Summary:        "Run PowerShell script",
			Command:        longCmd,
			Paths:          []string{`F:\out`},
			AllowSessionOK: true,
		},
		Workdir:    `F:\Asterhand`,
		WritePaths: []string{`F:\out`},
	}})
	decoded := roundTrip(t, items)
	if len(decoded) != 1 || decoded[0].DetailsTruncated || decoded[0].Command != longCmd || len(decoded[0].Paths) != 0 {
		t.Fatalf("17 KiB command should pass untruncated through hostipc without duplicating paths: truncated=%v cmdLen=%d paths=%v",
			decoded[0].DetailsTruncated, len(decoded[0].Command), decoded[0].Paths)
	}

	hugeCmd := strings.Repeat("中文命令\\", 10000) // >120 KiB UTF-8 + escaped backslashes
	truncated := buildNotificationWorkerInteractions([]workers.InteractionDetails{{
		InteractionView: workers.InteractionView{
			RequestID: "wir_huge_cmd",
			Kind:      workers.InteractionApproval,
			WorkerID:  "w1",
			HarnessID: harnesses.HarnessCodex,
			TurnID:    "t1",
			ToolName:  "commandExecution",
			Summary:   strings.Repeat("摘要", 600), // >1024 bytes summary
			Command:   hugeCmd,
		},
		WritePaths: []string{`F:\out`},
	}})
	decodedTrunc := roundTrip(t, truncated)
	if len(decodedTrunc) != 1 || !decodedTrunc[0].DetailsTruncated ||
		!utf8.ValidString(decodedTrunc[0].Command) || !utf8.ValidString(decodedTrunc[0].Summary) ||
		serializedJSONBytes(decodedTrunc[0]) > popupItemBudgetBytes {
		t.Fatalf("oversized command must set DetailsTruncated, stay valid UTF-8, and pass hostipc: truncated=%v bytes=%d",
			decodedTrunc[0].DetailsTruncated, serializedJSONBytes(decodedTrunc[0]))
	}
}
