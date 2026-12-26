package app

import (
	"encoding/json"
	"errors"
	"maps"
	"strconv"

	"github.com/jackgan90/Asterhand/internal/localcommands"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func (a *App) chatCommandLogs(args workspace.PlatformArgs, out map[string]any) (any, error) {
	id, run, step, stream := args.String("command_id"), args.String("run_id"), args.String("step_id"), args.String("stream")
	displayEncoding := args.String("encoding")
	if displayEncoding == "auto" {
		displayEncoding = ""
	}
	encoding, err := localcommands.NormalizeLogEncoding(displayEncoding)
	if err != nil {
		return nil, platformError("invalid_request")
	}
	binding := []string{"chat-command-log", id, run, step, stream, encoding}
	cursor, err := a.Automation.Registry.OpenCursor(args.String("cursor"), binding)
	if err != nil {
		return nil, err
	}
	p := logPosition{Offset: "-1"}
	if cursor.After != "" && json.Unmarshal([]byte(cursor.After), &p) != nil {
		return nil, platformError("invalid_cursor")
	}
	if p.Pending == nil {
		p.Pending = make(map[string]localcommands.DecoderState)
	}
	offset, _, err := localcommands.ValidateLogPosition(p, true)
	if err != nil {
		return nil, platformError("invalid_cursor")
	}
	page, err := a.Commands.LogPage(id, run, step, offset, p.Before)
	if err != nil {
		return nil, err
	}
	out = maps.Clone(out)
	out["encoding"] = encoding
	if page.Start > 0 {
		out["prev_cursor"] = a.logCursor(binding, logPosition{Offset: strconv.FormatInt(page.Start, 10), Before: true})
	}
	return a.chatLogFrames(out, binding, page, p, encoding, stream)
}

func (a *App) chatLogFrames(out map[string]any, binding any, page localcommands.LogPage, p logPosition, encoding, stream string) (any, error) {
	// All-false flags reserve the longest JSON representation for outer budget sizing.
	setChatLogOutput(out, []publicLogChunk{}, "", false, false, false)
	envelope, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	hook := &localcommands.LogBudgetHook{
		BaseBytes: len(envelope),
		CursorBytes: func(pos localcommands.LogCursorPosition) (int, bool) {
			encoded := a.logCursor(binding, pos)
			return len(encoded), len(encoded) <= workspace.PlatformCommandLogCursorLimit()
		},
		FitsResult: func(chunks []localcommands.DecodedLogChunk, next localcommands.LogCursorPosition, atEnd, finished, truncated bool) bool {
			encoded := a.logCursor(binding, next)
			if len(encoded) > workspace.PlatformCommandLogCursorLimit() {
				return false
			}
			candidate := maps.Clone(out)
			setChatLogOutput(candidate, chunks, encoded, atEnd, finished, truncated)
			return workspace.PlatformJSONFits(candidate)
		},
	}
	decoded, err := localcommands.PaginateDecodedLogPage(page, localcommands.MergedLogPageRequest{
		Stream:         stream,
		Format:         "text",
		Encoding:       encoding,
		Position:       p,
		BoundBackward:  true,
		CoalesceFrames: true,
		MaxBytes:       workspace.PlatformResultBytes,
		Budget:         hook,
	})
	if err != nil {
		return nil, mapChatLogError(err)
	}
	return a.chatLogResult(out, binding, decoded.Chunks, decoded.Next, decoded.AtEnd, decoded.Finished, decoded.Truncated)
}

func mapChatLogError(err error) error {
	var wireErr *commandswire.Error
	if errors.As(err, &wireErr) {
		switch wireErr.Code {
		case "invalid_cursor":
			return platformError("invalid_cursor")
		case "response_limit":
			return platformError("response_limit")
		case "invalid_parameters":
			return platformError("invalid_request")
		}
	}
	return err
}

func setChatLogOutput(out map[string]any, chunks []publicLogChunk, cursor string, atEnd, finished, truncated bool) {
	out["chunks"], out["next_cursor"] = chunks, cursor
	out["at_end"], out["finished"], out["truncated"] = atEnd, finished, truncated
}

func (a *App) chatLogResult(out map[string]any, binding any, chunks []publicLogChunk, p logPosition, atEnd, finished, truncated bool) (any, error) {
	cursor := a.logCursor(binding, p)
	setChatLogOutput(out, chunks, cursor, atEnd, finished, truncated)
	if len(cursor) > workspace.PlatformCommandLogCursorLimit() || !workspace.PlatformJSONFits(out) {
		return nil, platformError("response_limit")
	}
	return out, nil
}
