package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/operations"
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
