package app

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
)

// The caller is authenticated by the existing managed channel. Keep the
// conversation as a scope, never an authorization grant or part of a receipt.
func panelThread(call automation.Call) string {
	p, h := call.Principal, call.SourceHint
	if !p.DesktopPanelEnabled || p.CallerID == "" || h == nil ||
		h.Origin != automation.SourceHintOriginMCPMeta || h.SessionID == "" {
		return ""
	}
	return operations.Hash([]string{p.ID, p.CallerID, h.SessionID})
}

func (a *App) registerDesktopPanel(r *automation.Registry) {
	automation.RegisterPanel(r, func(ctx context.Context, call automation.Call, in automation.PanelRequest) (automation.Outcome, error) {
		if a.Workers == nil {
			return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
		}
		thread := panelThread(call)
		if thread == "" {
			return automation.Outcome{}, &automation.Error{
				Code:       "thread_required",
				MessageKey: "err.desktop_panel.thread_required",
				Message:    "Reopen the panel in the original conversation",
			}
		}
		data, err := a.panelData(ctx, call, thread, in)
		return automation.Outcome{Data: data}, err
	})
}

func (a *App) panelData(ctx context.Context, call automation.Call, thread string, in automation.PanelRequest) (any, error) {
	switch in.Action {
	case "open":
		page, err := a.panelWorkers(thread, "")
		if err != nil {
			return nil, err
		}
		return page, a.Workers.RecordPanelOpen(thread)
	case "workers":
		return a.panelWorkers(thread, in.Cursor)
	case "turns":
		turns, more, err := a.Workers.PanelTurns(thread, in.WorkerID, in.BeforeTurnID, in.AttentionOnly, 20)
		if err != nil {
			return nil, err
		}
		return map[string]any{"turns": turns, "has_more": more}, nil
	}
	t, err := a.Workers.PanelTurn(thread, in.TurnID)
	if err != nil {
		return nil, err
	}
	switch in.Action {
	case "detail":
		return a.panelDetail(t, in.AfterCommentarySeq, in.PreviewMode, in.PreviewCursor, in.VisibleRequests)
	case "review":
		return a.panelReview(ctx, call, t, in)
	case "logs", "result":
		args := map[string]any{"turn_id": t.ID, "workspace_id": t.WorkspaceID}
		if in.Action == "logs" {
			args["after_seq"], args["before_seq"], args["tail"] = in.AfterSeq, in.BeforeSeq, in.Tail
			if in.Limit != 0 {
				args["limit"] = in.Limit
			}
		} else {
			args["part"], args["cursor"] = in.Part, in.Cursor
			if in.MaxBytes != 0 {
				args["max_bytes"] = in.MaxBytes
			}
		}
		res := panelCall(ctx, call, "workers_"+in.Action, "", args)
		if res.Error != nil {
			return nil, res.Error
		}
		return res.Data, nil
	case "receipt":
		res := panelCall(ctx, call, "operations_get", "", map[string]any{"operation_id": in.OperationID})
		if res.Error != nil {
			return nil, res.Error
		}
		receipt, ok := res.Data.(operations.Receipt)
		if !ok {
			return nil, automation.Fail("invalid_response", "Invalid operation receipt")
		}
		return a.panelReceipt(thread, t, receipt)
	case "send", "cancel", "steer", "reply":
		return a.panelAction(ctx, call, thread, t, in)
	default:
		return nil, automation.Fail("invalid_parameters", "Unsupported panel operation")
	}
}

// Reuse the registry's own operation validation, revocation guard, journal
// and worker admission. Never forward arbitrary operation names or arguments.
func panelCall(ctx context.Context, call automation.Call, name, id string, args map[string]any) automation.Response {
	b, err := json.Marshal(args)
	if err != nil {
		return automation.Response{Error: automation.PublicError(err)}
	}
	return call.Run(ctx, automation.Request{
		Version: automation.APIVersion, Node: call.Identity.Node, Operation: name,
		ID: id, Arguments: b, SourceHint: call.SourceHint,
	}, nil)
}

func (a *App) panelAction(ctx context.Context, call automation.Call, thread string, t workers.Turn, in automation.PanelRequest) (any, error) {
	args := map[string]any{"workspace_id": t.WorkspaceID, "turn_id": t.ID}
	switch in.Action {
	case "send":
		args = map[string]any{"workspace_id": t.WorkspaceID, "worker_id": t.WorkerID, "prompt": in.Text}
	case "steer":
		args["text"] = in.Text
	case "reply":
		if in.RequestID == "" {
			return nil, automation.Fail("invalid_parameters", "A pending request is required")
		}
		args["request_id"] = in.RequestID
		if in.Text != "" {
			args["text"] = in.Text
		}
		if in.Answers != nil {
			args["answers"] = in.Answers
		}
	}
	res := panelCall(ctx, call, "workers_"+in.Action, in.OperationID, args)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.Receipt == nil {
		return nil, automation.Fail("result_unknown", "Check the original operation")
	}
	return a.panelReceipt(thread, t, *res.Receipt)
}

func (a *App) panelReceipt(thread string, t workers.Turn, r operations.Receipt) (any, error) {
	var result struct {
		TurnID       string `json:"turn_id"`
		State        string `json:"state"`
		DeliveryMode string `json:"delivery_mode"`
	}
	if len(r.Result) > 0 {
		if err := json.Unmarshal(r.Result, &result); err != nil {
			return nil, automation.Fail("invalid_response", "Invalid operation summary")
		}
	}
	allowed := r.Target == t.ID && slices.Contains([]string{"workers_steer", "workers_reply", "workers_cancel"}, r.Name)
	if r.Name == "workers_send" && r.Target == t.WorkerID {
		allowed = true
		if result.TurnID != "" {
			next, err := a.Workers.PanelTurn(thread, result.TurnID)
			if err != nil {
				return nil, err
			}
			allowed = next.WorkerID == t.WorkerID
		}
	}
	if !allowed {
		return nil, automation.Fail("not_found", "Operation does not belong to this panel")
	}
	if result.TurnID == "" && r.Name != "workers_send" {
		result.TurnID = t.ID
	}
	out := map[string]any{"status": r.State, "code": r.Code, "turn_id": result.TurnID, "state": result.State}
	if result.DeliveryMode != "" {
		out["delivery_mode"] = result.DeliveryMode
	}
	return out, nil
}
