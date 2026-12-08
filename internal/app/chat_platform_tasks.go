package app

import (
	"context"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type chatTaskReference struct {
	route  *model.Job
	outbox *model.Outbox
}

func (r chatTaskReference) executed() *model.Job {
	if r.outbox != nil {
		return r.outbox.Job
	}
	return r.route
}

func (a *App) chatTask(ctx context.Context, req workspace.PlatformRequest) (any, error) {
	if a.Store == nil || a.Config == nil || a.Peers == nil || a.Engine == nil {
		return nil, platformError("platform_unavailable")
	}
	if req.Tool == "nodes_list" {
		return a.chatNodesList(ctx, req.Args)
	}
	if req.Tool == "node_task_submit" {
		return a.chatTaskSubmit(ctx, req)
	}
	args := req.Args
	if req.Action == "list" {
		return a.chatTaskList(args)
	}
	if req.Action == "cancel" {
		return a.chatTaskCancel(ctx, args)
	}
	ref, err := a.chatTaskLoad(args.String("kind"), args.String("task_id"))
	if err != nil {
		return nil, err
	}
	switch req.Action {
	case "get":
		return a.chatTaskGet(ref, args)
	case "reconcile":
		if ref.outbox != nil {
			current, err := a.reconcileOutboxState(ctx, ref.outbox.ID)
			if err != nil {
				return nil, err
			}
			ref.outbox = &current
		}
		return a.chatTaskGet(ref, args)
	case "answer":
		return a.chatTaskAnswer(ctx, req, ref)
	}
	return nil, platformError("invalid_request")
}

func (a *App) chatTaskSubmit(ctx context.Context, req workspace.PlatformRequest) (any, error) {
	v := req.Args
	node, project, deadline := v.String("target_node_id"), v.String("project_id"), v.String("start_before")
	c := a.Config.Get()
	if node == c.NodeID {
		found := false
		for _, p := range c.Projects {
			if p.ID == project {
				found = true
				break
			}
		}
		if !found {
			return nil, platformError("not_found")
		}
	} else {
		p, err := a.Peers.Get(node)
		if errors.Is(err, store.ErrNotFound) || err == nil && p.Revoked {
			return nil, platformError("authorization_revoked")
		}
		if err != nil {
			return nil, err
		}
	}
	if deadline == "" {
		deadline = req.Started.Add(2 * time.Hour).UTC().Format(time.RFC3339Nano)
	}
	j, err := a.submitTaskContext(ctx, model.Request{
		RequestID: req.OperationID, Target: node, ProjectID: project, Goal: v.String("goal"),
		StartBefore: deadline, TargetExplicit: true, Mode: "route",
	}, chatPlatformActor)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"task_id": j.ID, "route_job_id": j.ID, "outbox_id": j.ID, "request_id": j.Request.RequestID,
		"target_node_id": node, "project_id": project, "route_state": j.State, "effective_state": j.State, "created": j.Created,
	}, nil
}

func (a *App) chatTaskLoad(kind, id string) (chatTaskReference, error) {
	ref := chatTaskReference{}
	var job model.Job
	jobErr := a.Store.Get("job", id, &job)
	if jobErr != nil && !errors.Is(jobErr, store.ErrNotFound) {
		return ref, jobErr
	}
	if jobErr == nil && (kind != "outbox" || job.Request.Mode == "route") {
		ref.route = &job
	}
	outboxID := id
	if kind == "auto" && jobErr == nil && job.RemoteID != "" {
		outboxID = job.RemoteID
	}
	if kind != "job" {
		var o model.Outbox
		err := a.Store.Get("outbox", outboxID, &o)
		switch {
		case err == nil:
			ref.outbox = &o
		case !errors.Is(err, store.ErrNotFound):
			return ref, err
		case kind == "outbox":
			return ref, err
		}
	}
	if ref.route == nil && ref.outbox == nil {
		return ref, store.ErrNotFound
	}
	return ref, nil
}

func (a *App) chatTaskCancel(ctx context.Context, args workspace.PlatformArgs) (any, error) {
	ref, err := a.cancelTaskWithOutbox(ctx, args.String("kind"), args.String("task_id"), chatPlatformActor, nil)
	if err != nil {
		return nil, err
	}
	out := chatTaskSummary(ref)
	out["cancel_requested"] = ref.outbox != nil || ref.route != nil && (ref.route.State == "cancel_requested" || ref.route.State == "cancelled")
	return out, nil
}

func (a *App) chatTaskAnswer(ctx context.Context, req workspace.PlatformRequest, ref chatTaskReference) (any, error) {
	j := ref.executed()
	if j == nil || j.Interaction == nil {
		return nil, platformError("conflict")
	}
	i, v := j.Interaction, req.Args
	if i.Kind != "question" {
		return nil, platformError("human_required")
	}
	if v.String("interaction_id") != i.ID || v.String("attempt") != j.Attempt || j.Attempt != i.Attempt {
		return nil, platformError("conflict")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	input := remoteAnswerInput{InteractionID: i.ID, Attempt: j.Attempt, AnswerID: req.OperationID, Answer: v.String("answer")}
	out := map[string]any{"execution_job_id": j.ID, "interaction_id": i.ID, "answer_id": input.AnswerID, "delivery_status": "saved"}
	if o := ref.outbox; o != nil && o.PeerID != a.Config.Get().NodeID {
		p, err := a.Peers.Get(o.PeerID)
		if err != nil {
			return nil, err
		}
		if p.Revoked {
			return nil, platformError("authorization_revoked")
		}
		pending, err := a.queueRemoteAnswerContext(ctx, *o, input, chatPlatformActor)
		if err != nil {
			return nil, err
		}
		out["outbox_id"], out["delivery_status"], out["answer_delivery"] = o.ID, "queued", pending.State
		return out, nil
	}
	_, err := a.Engine.AnswerContext(ctx, j.ID, i.ID, j.Attempt, input.AnswerID, input.Answer, chatPlatformActor)
	return out, err
}
