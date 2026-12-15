package app

import (
	"context"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func (a *App) chatCommand(ctx context.Context, req workspace.PlatformRequest) (any, error) {
	if a.Commands == nil {
		return nil, platformError("commands_unavailable")
	}
	switch req.Tool {
	case "local_commands_list":
		return a.chatCommandList(req.Args)
	case "local_command_run":
		return a.chatCommandLaunch(ctx, req)
	default:
		return a.chatCommandStatus(ctx, req.Action, req.Args)
	}
}

func (a *App) chatCommandList(args workspace.PlatformArgs) (any, error) {
	if !a.Commands.CatalogRunsAvailable() {
		return nil, platformError("commands_unavailable")
	}
	query := args.String("query")
	binding := []string{"chat-commands", query}
	cursor, err := automation.ParseCursor(args.String("cursor"), binding)
	if err != nil {
		return nil, err
	}
	page, err := a.Commands.Page(query, cursor.Revision, cursor.After, args.Int("limit"), func(string) bool { return true })
	if err != nil {
		return nil, err
	}
	items := make([]platformRow, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, platformRow{item, item.ID})
	}
	return platformPage(map[string]any{"revision": page.Revision}, "items", "next_cursor", "truncated", items, page.Next != "", func(after string) string {
		return automation.EncodeCursor(binding, page.Revision, after)
	})
}

func (a *App) chatCommandLaunch(ctx context.Context, req workspace.PlatformRequest) (any, error) {
	args := req.Args
	if !a.Commands.ManagedAvailable() {
		return nil, platformError("commands_unavailable")
	}
	id, revision := args.String("command_id"), args.String("expected_revision")
	command, err := a.Commands.Get(id)
	if err != nil {
		return nil, err
	}
	if revision != "" && revision != command.Revision {
		return nil, platformError("conflict")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	watch, err := a.reserveChatWork(req, "command", id, command.Name)
	if err != nil {
		return nil, err
	}
	run, err := a.Commands.LaunchOperation(ctx, id, command.Revision, watch.commandIdentity(), nil)
	if run == nil {
		a.rejectChatWork(watch)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil {
			err = platformError("platform_failure")
		}
		return nil, err
	}
	a.linkChatWork(watch, run.ID)
	out := chatRunView(run)
	if err != nil {
		out["warning"] = "history_save_failed"
	}
	return out, nil
}

func chatRunView(run *localcommands.RunRecord) map[string]any {
	steps := make([]map[string]any, 0, len(run.Nodes))
	for _, node := range run.Nodes {
		steps = append(steps, map[string]any{"step_id": node.NodeID, "name": platformPreview(node.Name, 48), "phase": node.Phase, "result": node.Result})
	}
	return map[string]any{
		"command_id": run.Command.ID, "command_name": run.Command.Name, "revision": run.Command.Revision,
		"run_id": run.ID, "phase": run.Phase, "result": run.Result, "started_at": run.Started, "steps": steps,
	}
}

func (a *App) chatCommandHistory(args workspace.PlatformArgs) (any, error) {
	if !a.Commands.HistoryAvailable() {
		return nil, platformError("commands_unavailable")
	}
	id := args.String("command_id")
	binding := []string{"chat-runs", id}
	cursor, err := automation.ParseCursor(args.String("cursor"), binding)
	if err != nil {
		return nil, err
	}
	history, next, err := a.Commands.RunHistory(id, cursor.After, args.Int("limit"))
	if err != nil {
		return nil, err
	}
	items := make([]platformRow, 0, len(history))
	for _, item := range history {
		items = append(items, platformRow{item, item.HistoryCursor})
	}
	return platformPage(map[string]any{"command_id": id}, "items", "next_cursor", "truncated", items, next != "", func(after string) string {
		return automation.EncodeCursor(binding, "", after)
	})
}

func (a *App) chatCommandStatus(ctx context.Context, action string, args workspace.PlatformArgs) (any, error) {
	id, runID := args.String("command_id"), args.String("run_id")
	if action == "list" {
		return a.chatCommandHistory(args)
	}
	deadline := time.Now().Add(time.Duration(args.Int("wait_seconds")) * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		live := a.Commands.LiveRun(id, runID)
		if action == "stop" && live != nil {
			err := a.Commands.StopRuns(id, []string{runID})
			return map[string]any{"command_id": id, "run_id": runID, "stop_requested": true}, err
		}
		if live == nil || action != "wait" || !time.Now().Before(deadline) {
			return a.chatRunSnapshot(action, args, live)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (a *App) chatRunSnapshot(action string, args workspace.PlatformArgs, live *localcommands.RunRecord) (any, error) {
	id, runID := args.String("command_id"), args.String("run_id")
	var out map[string]any
	if live != nil {
		out = chatRunView(live)
	} else {
		if !a.Commands.HistoryAvailable() {
			return nil, platformError("commands_unavailable")
		}
		meta, err := a.Commands.RunDetails(id, runID)
		if err != nil {
			return nil, err
		}
		if action == "stop" {
			return map[string]any{"command_id": id, "run_id": runID, "phase": "finished", "result": meta.Result, "stop_requested": false, "already_finished": true}, nil
		}
		out = map[string]any{
			"command_id": id, "run_id": runID, "command_name": meta.Name, "revision": meta.CommandRevision,
			"phase": meta.Phase, "result": meta.Result, "started_at": meta.Started, "ended_at": meta.Ended,
		}
		if meta.Details != "retained" {
			if action == "logs" {
				return nil, platformError("record_expired")
			}
			out["logs_expired"] = true
			return out, nil
		}
		if record := a.Commands.Run(id, runID); record != nil {
			out["steps"] = chatRunView(record)["steps"]
		}
	}
	if action == "logs" || args.Bool("include_logs") {
		if action == "logs" {
			out = map[string]any{"command_id": id, "run_id": runID}
		}
		result, err := a.chatCommandLogs(args, out)
		if err == nil || action == "logs" {
			return result, err
		}
		var domain *workspace.Error
		if errors.As(err, &domain) && domain.Code == "invalid_request" {
			return nil, err
		}
		out["logs_unavailable"] = true
	}
	return out, nil
}
