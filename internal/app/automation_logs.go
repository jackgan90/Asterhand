package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/localcommands"
)

type logPosition = localcommands.LogCursorPosition
type publicLogChunk = localcommands.DecodedLogChunk

type publicLogPage struct {
	Run      localcommands.RunSummary `json:"run"`
	Chunks   []publicLogChunk         `json:"chunks"`
	Next     string                   `json:"next"`
	Previous string                   `json:"previous,omitempty"`
	AtEnd    bool                     `json:"at_end"`
	Finished bool                     `json:"finished"`
	Encoding string                   `json:"encoding"`
}

func (a *App) registerAutomationLogs(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:        "runs_list",
		Description: "Page retained run summaries, including expired logs and deleted commands",
		Role:        "read",
		ScopeFamily: automation.ScopeCommands,
		DataSchema:  resultObject("next", "", "", map[string]any{"items": arrayOf(automation.Schema[localcommands.RunSummary]())}),
	}, func(v automation.RunList) string { return v.CommandID }, func(p automation.Principal, v automation.RunList) error { return p.Require("commands", v.CommandID) }, a.automationRunList)
	logPageSchema := automation.Schema[publicLogPage]()
	for _, name := range []string{"logs_read", "logs_tail", "logs_wait"} {
		op := name
		automation.Register(r, automation.Definition{
			Name:        name,
			Description: "Read bounded raw or decoded graph logs with independent cursors; waits never stop execution",
			Role:        "read",
			Wait:        name == "logs_wait",
			ScopeFamily: automation.ScopeCommands,
			DataSchema:  logPageSchema,
		}, func(v automation.LogRead) string { return v.CommandID }, func(p automation.Principal, v automation.LogRead) error { return p.Require("commands", v.CommandID) }, func(ctx context.Context, call automation.Call, v automation.LogRead) (automation.Outcome, error) {
			return a.automationLogs(ctx, call, v, op)
		})
	}
}

func (a *App) automationRunList(ctx context.Context, call automation.Call, v automation.RunList) (automation.Outcome, error) {
	limit, err := automation.PageLimit(v.Limit)
	if err != nil {
		return automation.Outcome{}, err
	}
	binding := []any{"runs", call.Principal.ID, call.Principal.Scopes["commands"], v.CommandID}
	cursor, err := automation.ParseCursor(v.Cursor, binding)
	if err != nil {
		return automation.Outcome{}, err
	}
	items, next, err := a.Commands.RunHistory(v.CommandID, cursor.After, min(limit, 25))
	return automation.Outcome{Data: map[string]any{"items": items, "next": automation.EncodeCursor(binding, "", next)}}, commandError(err)
}

func (a *App) logCursor(binding any, p logPosition) string {
	b, _ := json.Marshal(p)
	return a.Automation.Registry.SealCursor(binding, string(b))
}

func (a *App) automationLogs(ctx context.Context, call automation.Call, v automation.LogRead, op string) (automation.Outcome, error) {
	encoding, err := localcommands.NormalizeLogEncoding(v.Encoding)
	if err != nil {
		return automation.Outcome{}, commandError(err)
	}
	if v.Format == "" {
		v.Format = "text"
	}
	if v.Format != "raw" && v.Format != "text" || v.Stream != "" && v.Stream != "stdout" && v.Stream != "stderr" {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "Unknown log format or stream")
	}
	if op == "logs_tail" && v.Cursor != "" {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "Tail starts from the latest retained page")
	}
	binding := []any{"logs", call.Principal.ID, call.Principal.Scopes["commands"], v.CommandID, v.RunID, v.StepID, v.Stream, v.Format, encoding}
	cursor, err := a.Automation.Registry.OpenCursor(v.Cursor, binding)
	if err != nil {
		return automation.Outcome{}, err
	}
	p := logPosition{Offset: "0", Pending: map[string]localcommands.DecoderState{}}
	if cursor.After != "" {
		if err = json.Unmarshal([]byte(cursor.After), &p); err != nil {
			return automation.Outcome{}, automation.Fail("invalid_cursor", "Malformed log position")
		}
	}
	if op == "logs_tail" {
		p.Offset = "-1"
	}
	if p.Pending == nil {
		p.Pending = map[string]localcommands.DecoderState{}
	}
	if _, _, err := localcommands.ValidateLogPosition(p, false); err != nil {
		return automation.Outcome{}, commandError(err)
	}
	duration, err := boundedWait(v.Seconds)
	if err != nil {
		return automation.Outcome{}, err
	}
	deadline := time.Now().Add(duration)
	for {
		if err = call.Check(); err != nil {
			return automation.Outcome{}, err
		}
		page, err := a.readAutomationLog(v, encoding, binding, p)
		if err != nil {
			return automation.Outcome{}, commandError(err)
		}
		if op != "logs_wait" || len(page.Chunks) > 0 || page.Finished || time.Now().After(deadline) {
			return automation.Outcome{Data: page}, nil
		}
		// Sparse empty pages still advance, but return immediately for the caller
		// to decide how much historical scanning it wants to perform.
		if !page.AtEnd {
			return automation.Outcome{Data: page}, nil
		}
		select {
		case <-ctx.Done():
			return automation.Outcome{}, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (a *App) readAutomationLog(v automation.LogRead, encoding string, binding any, p logPosition) (publicLogPage, error) {
	meta, err := a.Commands.RunDetails(v.CommandID, v.RunID)
	if err != nil {
		return publicLogPage{}, err
	}
	if meta.Details != "retained" {
		return publicLogPage{}, automation.Fail("record_expired", "Detailed logs are no longer retained: "+meta.Details)
	}
	decoded, err := a.Commands.ReadDecodedLogPage(localcommands.MergedLogPageRequest{
		CommandID:         v.CommandID,
		RunID:             v.RunID,
		StepID:            v.StepID,
		Stream:            v.Stream,
		Format:            v.Format,
		Encoding:          encoding,
		Position:          p,
		MaxChunks:         1,
		MaxChunkTextBytes: 16 * 1024,
		MaxChunkJSONBytes: 24 * 1024,
	})
	if err != nil {
		return publicLogPage{}, err
	}
	result := publicLogPage{
		Run:      meta,
		Chunks:   decoded.Chunks,
		AtEnd:    decoded.AtEnd,
		Finished: decoded.Finished,
		Encoding: decoded.Encoding,
	}
	if result.Chunks == nil {
		result.Chunks = []publicLogChunk{}
	}
	if decoded.Run != nil {
		result.Run.Phase = decoded.Run.Phase
		result.Run.Result = decoded.Run.Result
		result.Run.LogComplete = decoded.Run.LogComplete
		result.Run.Ended = decoded.Run.Ended
	}
	if decoded.Previous != nil {
		result.Previous = a.logCursor(binding, *decoded.Previous)
	}
	result.Next = a.logCursor(binding, decoded.Next)
	return result, nil
}
