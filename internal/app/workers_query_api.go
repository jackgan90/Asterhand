package app

import (
	"net/http"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/workers"
)

const webTurnsPageSize = 20

type workerDetailQuery struct {
	WorkerID string `json:"worker_id"`
	Filter   string `json:"filter"`
}

type workerTimelineQuery struct {
	workerDetailQuery
	Cursor string `json:"cursor"`
	Limit  int    `json:"limit"`
}

type workerTextQuery struct {
	TurnID   string `json:"turn_id"`
	Part     string `json:"part"`
	Cursor   int    `json:"cursor"`
	MaxBytes int    `json:"max_bytes"`
}

type workerLogQuery struct {
	TurnID   string `json:"turn_id"`
	AfterSeq int64  `json:"after_seq"`
}

func (a *App) workersReply(w http.ResponseWriter, r *http.Request, data any, err error) {
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	send(w, http.StatusOK, data)
}

func (a *App) workersListAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	includeClosed := q.Get("include_closed") == "true" || q.Get("include_closed") == "1"
	if q.Has("page") || q.Has("interactions") || q.Has("cursor") || q.Has("limit") {
		limit, err := queryNumber(q, "limit", 0)
		if err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		in := workerPageQuery{Limit: limit, Cursor: q.Get("cursor")}
		if q.Get("interactions") == "1" {
			out, err := a.workersInteractions(in)
			a.workersReply(w, r, out, err)
		} else {
			out, err := a.workersListPage(workerDirectoryQuery{workerPageQuery: in, IncludeClosed: includeClosed})
			a.workersReply(w, r, out, err)
		}
		return
	}
	// Existing browser clients still request the combined legacy snapshot.
	items, err := a.Workers.List("", "", includeClosed, 100)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"items": items, "active_turns": a.Workers.ActiveTurnsSnapshot(),
		"interactions": projectWebInteractions(a.Workers.ListAllPendingInteractionDetails()),
	})
}

func (a *App) workersGetAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out, err := a.workersQueryGet(workerDetailQuery{WorkerID: q.Get("worker_id"), Filter: q.Get("filter")})
	a.workersReply(w, r, out, err)
}

func (a *App) workersQueryGet(in workerDetailQuery) (any, error) {
	if !validWorkerReference(in.WorkerID) {
		return nil, i18n.Err("err.management.worker_invalid")
	}
	wk, err := a.Workers.GetWorker(in.WorkerID, "")
	if err != nil {
		return nil, err
	}
	summary, err := a.Workers.TurnSummary(wk)
	if err != nil {
		return nil, err
	}
	items, hasMore, next, err := a.Workers.ListTurns(in.WorkerID, "", "", webTurnsPageSize, in.Filter)
	if err != nil {
		return nil, err
	}
	return map[string]any{"worker": wk, "summary": summary, "turns": items, "turns_has_more": hasMore, "turns_next_cursor": next}, nil
}

func (a *App) workersTurnsAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := queryNumber(q, "limit", webTurnsPageSize)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	out, err := a.workersQueryTurns(workerTimelineQuery{
		workerDetailQuery: workerDetailQuery{WorkerID: q.Get("worker_id"), Filter: q.Get("filter")},
		Cursor:            q.Get("cursor"), Limit: limit,
	})
	a.workersReply(w, r, out, err)
}

func (a *App) workersQueryTurns(in workerTimelineQuery) (any, error) {
	if !validWorkerReference(in.WorkerID) || in.Limit < 1 || in.Limit > 50 {
		return nil, i18n.Err("err.management.worker_invalid")
	}
	items, hasMore, next, err := a.Workers.ListTurns(in.WorkerID, "", in.Cursor, in.Limit, in.Filter)
	if err != nil {
		return nil, err
	}
	return workerPage[workers.TurnListItem]{Items: items, HasMore: hasMore, NextCursor: next}, nil
}

func (a *App) workersResultAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	offset, err := queryNumber(q, "cursor", 0)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	maxBytes, err := queryNumber(q, "max_bytes", 32<<10)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	out, err := a.workersQueryResult(workerTextQuery{
		TurnID: q.Get("turn_id"), Part: q.Get("part"), Cursor: offset, MaxBytes: maxBytes,
	})
	a.workersReply(w, r, out, err)
}

func (a *App) workersQueryResult(in workerTextQuery) (any, error) {
	if !validWorkerReference(in.TurnID) || in.Cursor < 0 || in.MaxBytes < 1 || in.MaxBytes > 32<<10 {
		return nil, i18n.Err("err.management.worker_invalid")
	}
	switch in.Part {
	case "", "answer":
		return a.Workers.ReadResult(in.TurnID, "", in.Cursor, in.MaxBytes)
	case "prompt":
		return a.Workers.ReadPrompt(in.TurnID, "", in.Cursor, in.MaxBytes)
	default:
		return nil, i18n.Err("err.management.worker_invalid")
	}
}

func (a *App) workersLogsAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	after, err := queryNumber(q, "after_seq", 0)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	out, err := a.workersQueryLogs(workerLogQuery{TurnID: q.Get("turn_id"), AfterSeq: int64(after)})
	a.workersReply(w, r, out, err)
}

func (a *App) workersQueryLogs(in workerLogQuery) (any, error) {
	if !validWorkerReference(in.TurnID) || in.AfterSeq < 0 {
		return nil, i18n.Err("err.management.worker_invalid")
	}
	turn, entries, hasMore, err := a.Workers.ReadLogs(in.TurnID, "", in.AfterSeq, 100)
	if err != nil {
		return nil, err
	}
	resp := map[string]any{"turn": turn, "entries": entries, "has_more": hasMore}
	if readable, _ := workers.CanReadStoredResult(turn); readable {
		if page, err := a.Workers.ReadResult(in.TurnID, "", 0, 16<<10); err == nil {
			resp["result"] = page
		}
	}
	return resp, nil
}
