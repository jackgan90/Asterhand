package app

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func (a *App) chatWorker(ctx context.Context, req workspace.PlatformRequest) (any, error) {
	if a.Workers == nil || a.Harnesses == nil {
		return nil, platformError("platform_unavailable")
	}
	switch req.Tool {
	case "coding_harnesses_list":
		return a.chatHarnessList(ctx, req.Args)
	case "coding_workers_list":
		return a.chatWorkerList(req.Args)
	case "coding_worker_create":
		return a.chatWorkerCreate(ctx, req)
	case "coding_worker_send":
		return a.chatWorkerSend(ctx, req)
	default:
		return a.chatWorkerWait(ctx, req)
	}
}

func chatWorkerView(w workers.Worker) map[string]any {
	return map[string]any{
		"worker_id": w.ID, "workspace_id": w.WorkspaceID, "workspace_root": w.WorkspaceRoot,
		"alias": w.Alias, "harness_id": w.HarnessID, "access_mode": w.AccessMode, "approval_mode": w.ApprovalMode,
		"effective_approval_mode": w.EffectiveApprovalMode, "protection_level": w.ProtectionLevel,
		"state": w.State, "active_turn_id": w.ActiveTurnID, "last_turn_seq": w.LastTurnSeq,
		"model": platformPreview(w.Model, 512), "reasoning_effort": w.ReasoningEffort,
		"created_at": w.CreatedAt, "updated_at": w.UpdatedAt,
	}
}

func (a *App) chatWorkerList(args workspace.PlatformArgs) (any, error) {
	wsID := args.String("workspace_id")
	if id := args.String("worker_id"); id != "" {
		worker, turns, err := a.Workers.Get(id, wsID)
		if err != nil {
			return nil, err
		}
		summary, err := a.Workers.TurnSummary(worker)
		if err != nil {
			return nil, err
		}
		out := chatWorkerView(worker)
		out["turn_summary"] = summary
		recent := make([]map[string]any, 0, len(turns))
		for _, t := range turns {
			recent = append(recent, chatTurnView(t))
		}
		out["recent_turns"] = recent
		return out, nil
	}
	root, closed := args.String("workspace_root"), args.Bool("include_closed")
	binding := []any{"chat-workers", root, wsID, closed}
	cursor, err := automation.ParseCursor(args.String("cursor"), binding)
	if err != nil {
		return nil, err
	}
	items, more, revision, err := a.Workers.ListPage(root, wsID, closed, cursor.Revision, cursor.After, args.Int("limit"))
	if err != nil {
		return nil, err
	}
	rows := make([]platformRow, 0, len(items))
	for _, w := range items {
		rows = append(rows, platformRow{chatWorkerView(w), workers.EncodeWorkerListAfter(w)})
	}
	return platformPage(map[string]any{"revision": revision}, "items", "next_cursor", "truncated", rows, more, func(after string) string {
		return automation.EncodeCursor(binding, revision, after)
	})
}

func (a *App) chatWorkerCreate(ctx context.Context, req workspace.PlatformRequest) (any, error) {
	v := req.Args
	root := v.String("workspace_root")
	if !workspace.PlatformLocalPath(root) {
		return nil, platformError("invalid_request")
	}
	w, err := a.Workers.Create(ctx, workers.CreateInput{
		OperationID: req.OperationID, OperationKey: req.OperationID, ActorID: chatPlatformActor,
		HarnessID: v.String("harness_id"), WorkspaceRoot: root, Alias: v.String("alias"),
		AccessMode: v.String("access_mode"), ApprovalMode: v.String("approval_mode"),
		RoleHint: v.String("role_hint"), Model: v.String("model"), ReasoningEffort: v.String("reasoning_effort"),
	})
	if err != nil {
		return nil, err
	}
	a.notifyWorkers()
	return chatWorkerView(w), nil
}

func (a *App) chatWorkerSend(ctx context.Context, req workspace.PlatformRequest) (any, error) {
	v := req.Args
	var turn workers.Turn
	var err error
	switch req.Action {
	case "send":
		// Leave workspace ID matching to Send. Legacy ID matching can resolve
		// the stored path, so check its syntax first.
		workerID := v.String("worker_id")
		worker, lookupErr := a.Workers.GetWorker(workerID, "")
		if lookupErr != nil {
			return nil, lookupErr
		}
		if !workspace.PlatformLocalPath(worker.WorkspaceRoot) {
			return nil, platformError("invalid_request")
		}
		watch, reserveErr := a.reserveChatWork(req, "worker", workerID, worker.Alias)
		if reserveErr != nil {
			return nil, reserveErr
		}
		turn, err = a.Workers.Send(ctx, workers.SendInput{
			OperationID: req.OperationID, OperationKey: req.OperationID, ActorID: chatPlatformActor,
			WorkerID: workerID, ExpectedWorkspaceID: v.String("workspace_id"), Prompt: v.String("prompt"),
			Model: v.String("model"), ReasoningEffort: v.String("reasoning_effort"), ArtifactPaths: v.Strings("artifact_paths"),
			GitRef: v.String("git_ref"), DiffBase: v.String("diff_base"), OutputContract: v.String("output_contract"),
			WallClockSeconds: v.Int("wall_clock_seconds"),
		})
		if turn.ID != "" {
			a.linkChatWork(watch, turn.ID)
		} else if watch != nil {
			a.finishWorkerAdmission(watch)
		}
	case "steer":
		turn, err = a.Workers.SteerTurn(ctx, workers.SteerInput{
			TurnID: v.String("turn_id"), WorkspaceID: v.String("workspace_id"), Text: v.String("text"), CheckCaller: ctx.Err,
		})
	case "reply":
		res, err := a.Workers.ReplyTurnWithReceipt(workers.ReplyInput{
			OperationID: req.OperationID, Actor: chatPlatformActor, CheckCaller: ctx.Err, RejectWaitingApproval: true,
			TurnID: v.String("turn_id"), RequestID: v.String("request_id"), WorkspaceID: v.String("workspace_id"),
			Text: v.String("text"), Answers: v.Answers(), EscalateToHuman: v.Bool("escalate_to_human"),
			DeferSeconds: v.Int("defer_seconds"), Note: v.String("note"),
		})
		if err != nil {
			return nil, err
		}
		out := chatTurnView(res.Turn)
		out["request_id"], out["escalated"], out["deferred"], out["escalate_at"] = res.RequestID, res.Escalated, res.Deferred, res.EscalateAt
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	a.notifyWorkers()
	out := chatTurnView(turn)
	if req.Action == "send" && req.Conversation != "" {
		out["next_step"] = "A result will be sent to this conversation. Acknowledge long work promptly. Use coding_worker_wait only when an explicit status check is needed."
	}
	return out, nil
}

func chatTurnView(t workers.Turn) map[string]any {
	return map[string]any{"turn_id": t.ID, "worker_id": t.WorkerID, "workspace_id": t.WorkspaceID, "state": t.State,
		"answer_available": t.AnswerAvailable, "started_at": t.StartedAt, "error_code": t.ErrorCode,
		"next_step": "Use coding_worker_wait with the turn ID to observe the turn."}
}

func (a *App) chatWorkerWait(ctx context.Context, req workspace.PlatformRequest) (any, error) {
	v := req.Args
	id, ws := v.String("turn_id"), v.String("workspace_id")
	switch req.Action {
	case "wait":
		wait, err := a.Workers.WaitSnapshot(ctx, id, ws, workers.WaitOptions{
			WaitDuration:       time.Duration(v.Int("wait_seconds")) * time.Second,
			AfterCommentarySeq: int64(v.Int("after_commentary_seq")), HasAfterCommentarySeq: v.Has("after_commentary_seq"),
			WakeOnCommentary: v.Bool("wake_on_commentary"), WakeOnApproval: true, ReturnOnCancel: true,
		})
		if err != nil {
			return nil, err
		}
		view := buildWorkerWaitViewBudgeted(wait.Turn, wait.Preview, wait.Truncated, wait.Expired,
			wait.Commentaries, false, v.Has("after_commentary_seq"), int64(v.Int("after_commentary_seq")), workspace.PlatformResultBytes-1024)
		view.NextStep = chatWorkerHint(view.NextStep)
		if view.PendingInteraction != nil {
			view.PendingInteraction.InspectHint = chatWorkerHint(view.PendingInteraction.InspectHint)
		}
		return view, nil
	case "result":
		return a.chatWorkerResult(v)
	case "logs":
		return a.chatWorkerLogs(v)
	case "cancel":
		turn, err := a.Workers.Cancel(ctx, id, ws, workers.CancelOptions{RejectWaitingApproval: true})
		if err != nil {
			return nil, err
		}
		return chatTurnView(turn), nil
	case "close":
		worker, err := a.Workers.CloseWorker(ctx, v.String("worker_id"), ws)
		if err != nil {
			return nil, err
		}
		a.notifyWorkers()
		return chatWorkerView(worker), nil
	}
	return nil, platformError("invalid_request")
}

var platformWorkerHints = strings.NewReplacer(
	"workers_result(", "coding_worker_wait(action=\"result\", ",
	"workers_logs(", "coding_worker_wait(action=\"logs\", ",
	"tail=true, ", "",
	"workers_wait", "coding_worker_wait",
	"workers_reply(", "coding_worker_send(action=\"reply\", ",
	"workers_send", "coding_worker_send",
	"workers_steer(", "coding_worker_send(action=\"steer\", ",
	"workers_get", "coding_workers_list",
	"workers_interactions", "the desktop or Web interaction view",
)

var quotedWorkerCursor = regexp.MustCompile(`cursor="([0-9]+)"`)

func chatWorkerHint(hint string) string {
	return quotedWorkerCursor.ReplaceAllString(platformWorkerHints.Replace(hint), "cursor=$1")
}
