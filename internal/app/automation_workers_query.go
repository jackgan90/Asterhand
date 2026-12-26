package app

import (
	"context"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/workers"
)

type workerListInput struct {
	WorkspaceRoot string                 `json:"workspace_root,omitempty" description:"Optional absolute project directory path to filter workers"`
	WorkspaceID   string                 `json:"workspace_id,omitempty" description:"Optional derived workspace_id to filter workers"`
	IncludeClosed bool                   `json:"include_closed,omitempty" description:"Include closed workers in results (default false)"`
	Cursor        string                 `json:"cursor,omitempty" description:"Optional pagination cursor returned as next_cursor by a previous workers_list call"`
	Limit         automation.OptionalInt `json:"limit,omitempty,omitzero" description:"Maximum number of workers to return (1..200, default 50)"`
}

type workerGetInput struct {
	WorkerID    string `json:"worker_id" description:"Worker identifier returned by workers_create or workers_list"`
	WorkspaceID string `json:"workspace_id,omitempty" description:"Optional expected workspace_id to guard against cross-project mismatch"`
}

type workerTurnsInput struct {
	WorkerID    string                 `json:"worker_id" description:"Worker identifier returned by workers_create or workers_list"`
	WorkspaceID string                 `json:"workspace_id,omitempty" description:"Optional expected workspace_id to guard against cross-project mismatch (must be passed unchanged across cursor pages when specified on the first page)"`
	Filter      string                 `json:"filter,omitempty" enum:"all,attention" description:"\"all\" (default) or \"attention\" to return only failed, cancelled, interrupted, reconciliation_required, blocked, or waiting turns"`
	Cursor      string                 `json:"cursor,omitempty" description:"Opaque cursor returned as next_cursor by a previous workers_turns call; pass with the same worker_id, workspace_id (if specified), and filter to read older turns"`
	Limit       automation.OptionalInt `json:"limit,omitempty,omitzero" description:"Maximum number of turns to return (1..50, default 20)"`
}

type workerTurnsView struct {
	WorkerID    string                 `json:"worker_id"`
	WorkspaceID string                 `json:"workspace_id,omitempty"`
	Filter      string                 `json:"filter,omitempty"`
	Cursor      string                 `json:"cursor,omitempty" description:"Echoes the request cursor passed for this page when paging older turns"`
	Items       []workers.TurnListItem `json:"items"`
	HasMore     bool                   `json:"has_more,omitempty" description:"True when older turns exist after this page"`
	NextCursor  string                 `json:"next_cursor,omitempty" description:"Opaque cursor bound to worker_id, workspace_id, and filter; pass with the same worker_id, workspace_id (if specified), and filter to read older turns"`
	Truncated   bool                   `json:"truncated,omitempty" description:"True when the page was shortened or an oversized item field was compacted to fit the response budget"`
	NextStep    string                 `json:"next_step,omitempty"`
}

type workerGetView struct {
	Worker           workers.Worker       `json:"worker"`
	Turns            []workers.Turn       `json:"turns"`
	Summary          *workers.TurnSummary `json:"summary,omitempty" description:"Counts and durations aggregated over all retained turns of this worker"`
	TurnsHasMore     bool                 `json:"turns_has_more,omitempty" description:"True when the worker has more retained turns than the recent turns listed here; page through them with workers_turns"`
	HistoryTruncated bool                 `json:"history_truncated,omitempty" description:"True when turn history fields were compacted to fit the response budget"`
	NextStep         string               `json:"next_step,omitempty"`
}

type workerListView struct {
	Items      []workers.Worker `json:"items"`
	HasMore    bool             `json:"has_more,omitempty" description:"True when more matching workers exist after this page"`
	NextCursor string           `json:"next_cursor,omitempty" description:"Opaque pagination cursor; pass as cursor to workers_list to read the next page"`
	Truncated  bool             `json:"truncated,omitempty" description:"True when worker metadata was compacted or entries were split to fit the response budget"`
	NextStep   string           `json:"next_step,omitempty"`
}

func (a *App) registerWorkerList(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_list",
		Description:   "List coding harness workers, optionally filtered by project workspace_root or workspace_id, with cursor pagination",
		Role:          "read",
		Toolset:       automation.ToolsetCollab,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workerListView](),
		TextProjector: automation.RichMCPText,
	}, nil,
		func(p automation.Principal, _ workerListInput) error { return scopeWorkers(p, "*") },
		func(ctx context.Context, call automation.Call, v workerListInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			limit, err := optionalIntRange(v.Limit, "limit", 50, 1, 200)
			if err != nil {
				return automation.Outcome{}, err
			}
			binding := []any{"workers_list", call.Principal.ID, v.WorkspaceRoot, v.WorkspaceID, v.IncludeClosed}
			cursor, err := automation.ParseCursor(v.Cursor, binding)
			if err != nil {
				return automation.Outcome{}, err
			}
			items, hasMore, rev, err := a.Workers.ListPage(v.WorkspaceRoot, v.WorkspaceID, v.IncludeClosed, cursor.Revision, cursor.After, limit)
			if err != nil {
				return automation.Outcome{}, err
			}
			return automation.Outcome{Data: buildWorkerListView(items, hasMore, binding, rev)}, nil
		})
}

func (a *App) registerWorkerGet(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_get",
		Description:   "Read a worker's metadata, persistent session binding, and recent turns",
		Role:          "read",
		Toolset:       automation.ToolsetCollab,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workerGetView](),
		TextProjector: automation.RichMCPText,
	}, func(v workerGetInput) string { return v.WorkerID },
		func(p automation.Principal, v workerGetInput) error { return scopeWorkers(p, v.WorkerID) },
		func(ctx context.Context, call automation.Call, v workerGetInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			w, turns, err := a.Workers.Get(v.WorkerID, v.WorkspaceID)
			if err != nil {
				return automation.Outcome{}, err
			}
			summary, err := a.Workers.TurnSummary(w)
			if err != nil {
				return automation.Outcome{}, err
			}
			return automation.Outcome{Data: withWorkerGetSummary(buildWorkerGetView(w, turns), w.ID, v.WorkspaceID, summary)}, nil
		})
}

func (a *App) registerWorkerTurns(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_turns",
		Description:   "Page through all retained turns of a worker, newest first, with turn number, state, prompt preview, timing, and result size; filter=attention lists only turns that failed, were cancelled or interrupted, need reconciliation, are blocked, or are waiting",
		Role:          "read",
		Toolset:       automation.ToolsetCollab,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workerTurnsView](),
		TextProjector: automation.RichMCPText,
	}, func(v workerTurnsInput) string { return v.WorkerID },
		func(p automation.Principal, v workerTurnsInput) error { return scopeWorkers(p, v.WorkerID) },
		func(ctx context.Context, call automation.Call, v workerTurnsInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			limit, err := optionalIntRange(v.Limit, "limit", 20, 1, 50)
			if err != nil {
				return automation.Outcome{}, err
			}
			filter := strings.TrimSpace(v.Filter)
			if filter == "" {
				filter = workers.TurnFilterAll
			}
			binding := []any{"workers_turns", call.Principal.ID, v.WorkerID, v.WorkspaceID, filter}
			cursor, err := automation.ParseCursor(v.Cursor, binding)
			if err != nil {
				return automation.Outcome{}, err
			}
			items, hasMore, _, err := a.Workers.ListTurns(v.WorkerID, v.WorkspaceID, cursor.After, limit, filter)
			if err != nil {
				return automation.Outcome{}, err
			}
			return automation.Outcome{Data: buildWorkerTurnsView(v.WorkerID, v.WorkspaceID, filter, v.Cursor, items, hasMore, binding)}, nil
		})
}
