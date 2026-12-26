package app

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/workers"
)

type workerResultInput struct {
	TurnID      string                 `json:"turn_id" description:"Turn identifier returned by workers_send"`
	WorkspaceID string                 `json:"workspace_id,omitempty" description:"Optional expected workspace_id to guard against cross-project mismatch"`
	Part        string                 `json:"part,omitempty" enum:"answer,prompt" description:"Which text to read: \"answer\" (default, the worker's final or partial output) or \"prompt\" (the caller's original prompt for this turn)"`
	Cursor      string                 `json:"cursor,omitempty" description:"Byte offset cursor returned by a previous truncated workers_wait or workers_result call (must align to a UTF-8 character boundary)"`
	MaxBytes    automation.OptionalInt `json:"max_bytes,omitempty,omitzero" description:"Maximum UTF-8 bytes to return per page (1..32768, default 24576)"`
}

type workerLogsInput struct {
	TurnID      string                 `json:"turn_id" description:"Turn identifier returned by workers_send"`
	WorkspaceID string                 `json:"workspace_id,omitempty" description:"Optional expected workspace_id to guard against cross-project mismatch"`
	AfterSeq    int64                  `json:"after_seq,omitempty" description:"Return log entries with seq greater than this value (cannot be combined with tail=true or before_seq)"`
	BeforeSeq   int64                  `json:"before_seq,omitempty" description:"Return up to limit log entries with seq less than this value in oldest-to-newest order (for paging backward from a tail window; cannot be combined with after_seq)"`
	Limit       automation.OptionalInt `json:"limit,omitempty,omitzero" description:"Maximum log entries to return (1..200, default 50)"`
	Tail        bool                   `json:"tail,omitempty" description:"When true, return the latest limit log entries (or entries before before_seq when specified, ordered oldest-to-newest); cannot be combined with after_seq"`
}

type workerLogsView struct {
	TurnID           string             `json:"turn_id"`
	WorkerID         string             `json:"worker_id"`
	State            string             `json:"state"`
	Entries          []workers.LogEntry `json:"entries"`
	HasMore          bool               `json:"has_more"`
	NextAfterSeq     int64              `json:"next_after_seq,omitempty" description:"Pass as after_seq to workers_logs (without tail=true) to read the next forward log page"`
	EarlierBeforeSeq int64              `json:"earlier_before_seq,omitempty" description:"When tail/before_seq omitted earlier entries, pass as before_seq (with tail=true) to page backward or use after_seq=0 to read forward from the start"`
	Truncated        bool               `json:"truncated,omitempty" description:"True when the page was shortened or a log entry summary was truncated to fit the response budget"`
	NextStep         string             `json:"next_step,omitempty"`
}

func (a *App) registerWorkerResult(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_result",
		Description:   "Read paginated final review/output text for a completed worker turn, or retained partial output (marked partial=true, answer_available=false) for an incomplete/non-success turn; pass part=\"prompt\" to read the caller's original prompt for the turn instead",
		Role:          "read",
		Toolset:       automation.ToolsetCollab,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workers.ResultPage](),
		TextProjector: automation.RichMCPText,
	}, func(v workerResultInput) string { return v.TurnID },
		func(p automation.Principal, v workerResultInput) error { return scopeWorkers(p, v.TurnID) },
		func(ctx context.Context, call automation.Call, v workerResultInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			offset := 0
			if v.Cursor != "" {
				n, err := strconv.Atoi(v.Cursor)
				if err != nil || n < 0 {
					return automation.Outcome{}, automation.Fail("invalid_cursor", "Cursor must be a non-negative byte offset")
				}
				offset = n
			}
			maxBytes, err := optionalIntRange(v.MaxBytes, "max_bytes", 24<<10, 1, 32<<10)
			if err != nil {
				return automation.Outcome{}, err
			}
			var page workers.ResultPage
			switch strings.TrimSpace(v.Part) {
			case "", "answer":
				page, err = a.Workers.ReadResult(v.TurnID, v.WorkspaceID, offset, maxBytes)
			case "prompt":
				page, err = a.Workers.ReadPrompt(v.TurnID, v.WorkspaceID, offset, maxBytes)
			default:
				return automation.Outcome{}, automation.Fail("invalid_parameters", "part must be \"answer\" or \"prompt\"")
			}
			if err != nil {
				return automation.Outcome{}, err
			}
			return automation.Outcome{Data: page}, nil
		})
}

func (a *App) registerWorkerLogs(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_logs",
		Description:   "Read bounded structured progress and tool activity logs for a worker turn",
		Role:          "read",
		Toolset:       automation.ToolsetCollab,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workerLogsView](),
		TextProjector: automation.RichMCPText,
	}, func(v workerLogsInput) string { return v.TurnID },
		func(p automation.Principal, v workerLogsInput) error { return scopeWorkers(p, v.TurnID) },
		func(ctx context.Context, call automation.Call, v workerLogsInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			limit, err := optionalIntRange(v.Limit, "limit", 50, 1, 200)
			if err != nil {
				return automation.Outcome{}, err
			}
			if v.BeforeSeq < 0 {
				return automation.Outcome{}, automation.Fail("invalid_parameters", "before_seq must be non-negative")
			}
			if (v.Tail || v.BeforeSeq > 0) && v.AfterSeq > 0 {
				return automation.Outcome{}, automation.Fail("invalid_parameters", "tail and before_seq cannot be combined with after_seq")
			}
			var (
				t        workers.Turn
				entries  []workers.LogEntry
				hasMore  bool
				backward = v.Tail || v.BeforeSeq > 0
			)
			if backward {
				t, entries, hasMore, err = a.Workers.ReadLogsBefore(v.TurnID, v.WorkspaceID, v.BeforeSeq, limit)
			} else {
				t, entries, hasMore, err = a.Workers.ReadLogs(v.TurnID, v.WorkspaceID, v.AfterSeq, limit)
			}
			if err != nil {
				return automation.Outcome{}, err
			}
			return automation.Outcome{Data: buildWorkerLogsView(t, entries, hasMore, backward)}, nil
		})
}
