package app

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/workers"
)

// webTurnsPageSize is the timeline page size used by the Web Coding Workers panel.
const webTurnsPageSize = 20

func (a *App) workersListAPI(w http.ResponseWriter, r *http.Request) {
	includeClosed := r.URL.Query().Get("include_closed") == "true" || r.URL.Query().Get("include_closed") == "1"
	items, err := a.Workers.List("", "", includeClosed, 100)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"items":        items,
		"active_turns": a.Workers.ActiveTurnsSnapshot(),
		"interactions": projectWebInteractions(a.Workers.ListAllPendingInteractionDetails()),
	})
}

func (a *App) workersGetAPI(w http.ResponseWriter, r *http.Request) {
	workerID := strings.TrimSpace(r.URL.Query().Get("worker_id"))
	if workerID == "" {
		a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", "worker_id is required"))
		return
	}
	wk, err := a.Workers.GetWorker(workerID, "")
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	summary, err := a.Workers.TurnSummary(wk)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	filter := r.URL.Query().Get("filter")
	items, hasMore, next, err := a.Workers.ListTurns(workerID, "", "", webTurnsPageSize, filter)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	send(w, http.StatusOK, map[string]any{"worker": wk, "summary": summary, "turns": items, "turns_has_more": hasMore, "turns_next_cursor": next})
}

func (a *App) workersTurnsAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	workerID := strings.TrimSpace(q.Get("worker_id"))
	if workerID == "" {
		a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", "worker_id is required"))
		return
	}
	limit := webTurnsPageSize
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 50 {
			a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", "limit must be between 1 and 50"))
			return
		}
		limit = n
	}
	items, hasMore, next, err := a.Workers.ListTurns(workerID, "", q.Get("cursor"), limit, q.Get("filter"))
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	send(w, http.StatusOK, map[string]any{"items": items, "has_more": hasMore, "next_cursor": next})
}

// workersResultAPI pages the worker answer or the caller's original prompt for
// one turn, sharing workers_result semantics (part, byte cursor, max_bytes).
func (a *App) workersResultAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	turnID := strings.TrimSpace(q.Get("turn_id"))
	if turnID == "" {
		a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", "turn_id is required"))
		return
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("cursor")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_cursor", "Cursor must be a non-negative byte offset"))
			return
		}
		offset = n
	}
	maxBytes := 32 << 10
	if raw := strings.TrimSpace(q.Get("max_bytes")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 32<<10 {
			a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", "max_bytes must be between 1 and 32768"))
			return
		}
		maxBytes = n
	}
	var (
		page workers.ResultPage
		err  error
	)
	switch strings.TrimSpace(q.Get("part")) {
	case "", "answer":
		page, err = a.Workers.ReadResult(turnID, "", offset, maxBytes)
	case "prompt":
		page, err = a.Workers.ReadPrompt(turnID, "", offset, maxBytes)
	default:
		err = automation.Fail("invalid_parameters", "part must be \"answer\" or \"prompt\"")
	}
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	send(w, http.StatusOK, page)
}

func (a *App) workersLogsAPI(w http.ResponseWriter, r *http.Request) {
	turnID := strings.TrimSpace(r.URL.Query().Get("turn_id"))
	if turnID == "" {
		a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", "turn_id is required"))
		return
	}
	var afterSeq int64
	if raw := strings.TrimSpace(r.URL.Query().Get("after_seq")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", "after_seq must be a non-negative integer"))
			return
		}
		afterSeq = n
	}
	turn, entries, hasMore, err := a.Workers.ReadLogs(turnID, "", afterSeq, 100)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	resp := map[string]any{
		"turn":     turn,
		"entries":  entries,
		"has_more": hasMore,
	}
	if readable, _ := workers.CanReadStoredResult(turn); readable {
		if page, err := a.Workers.ReadResult(turnID, "", 0, 16<<10); err == nil {
			resp["result"] = page
		}
	}
	send(w, http.StatusOK, resp)
}
