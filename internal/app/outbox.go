package app

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/tasks"
)

func (a *App) submit(j model.Job, input tasks.Submission) (model.Outbox, error) {
	if input.Target == "" {
		input.Target = j.Request.Target
	}
	if input.Project == "" {
		input.Project = j.Request.ProjectID
	}
	if j.Request.TargetExplicit && input.Target != j.Request.Target {
		return model.Outbox{}, i18n.Err("err.app.target_selector_conflict")
	}
	if (strings.HasPrefix(j.SubmittedBy, "automation:") || strings.HasPrefix(j.SubmittedBy, "assistant:")) && input.Project != j.Request.ProjectID {
		return model.Outbox{}, i18n.Err("err.tasks.project_unauthorized")
	}
	a.outboxMu.Lock()
	defer a.outboxMu.Unlock()
	id := j.ID
	var old model.Outbox
	err := a.Store.Get("outbox", id, &old)
	if err == nil {
		if old.Request.Goal != input.Goal || old.PeerID != input.Target || old.Request.ProjectID != input.Project {
			return old, store.ErrConflict
		}
		return old, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return old, err
	}
	var latest model.Job
	if err := a.Store.Get("job", id, &latest); err != nil {
		return old, err
	}
	if latest.State != "running" || latest.Attempt != j.Attempt {
		return old, i18n.Err("err.tasks.attempt_state_changed")
	}
	if input.Target != a.Config.Get().NodeID {
		p, err := a.Peers.Get(input.Target)
		if err != nil || p.Revoked {
			return old, i18n.Err("err.app.target_unpaired_or_revoked")
		}
	}
	r := model.Request{RequestID: model.ID(), ProjectID: input.Project, Goal: input.Goal, Mode: "execute", StartBefore: j.Request.StartBefore}
	o := model.Outbox{ID: id, PeerID: input.Target, Request: r, State: "pending", Updated: model.Now()}
	return o, a.Store.Put("outbox", id, o)
}
func (a *App) outboxLoop(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		var out []model.Outbox
		if a.Store.List("outbox", &out) != nil {
			continue
		}
		for _, o := range out {
			if ctx.Err() != nil {
				return
			}
			if o.State == "rejected" || o.State == "cancelled" {
				continue
			}
			if o.Job != nil && model.Terminal(o.Job.State) {
				continue
			}
			a.refreshOutbox(ctx, o)
		}
		a.deliverAnswers(ctx)
	}
}
func (a *App) deliverAnswers(ctx context.Context) {
	var answers []pendingAnswer
	if a.Store.List("answer-outbox", &answers) != nil {
		return
	}
	for _, answer := range answers {
		if answer.State != "saved" {
			continue
		}
		var o model.Outbox
		if a.Store.Get("outbox", answer.OutboxID, &o) != nil || o.Job == nil {
			continue
		}
		p, peerErr := a.Peers.Get(o.PeerID)
		if peerErr != nil || p.Revoked {
			continue
		}
		var result model.Job
		err := peer.Call(ctx, p, "POST", "/v1/jobs/"+url.PathEscape(o.Job.ID)+"/answer", answer.Body, &result)
		if err != nil {
			answer.Error = err.Error()
			var rejection *peer.AnswerRejection
			if errors.As(err, &rejection) {
				answer.State = "rejected"
			}
		} else {
			answer.State = "delivered"
			answer.Error = ""
		}
		a.Store.Put("answer-outbox", answer.ID, answer)
	}
}
func (a *App) refreshOutbox(ctx context.Context, o model.Outbox) {
	var j model.Job
	var err error
	rejected := false
	if o.PeerID == a.Config.Get().NodeID {
		if o.Job == nil {
			if o.Cancel {
				err = a.Store.Cancel(a.Config.Get().NodeID, o.Request.RequestID)
			}
			if err == nil {
				j, err = a.acceptLocal(o.Request)
				var rejection *model.TaskRejection
				rejected = errors.As(err, &rejection) && rejection.Matches(o.Request)
			}
		} else {
			err = a.Store.Get("job", o.Job.ID, &j)
			if err == nil && o.Cancel && !model.Terminal(j.State) {
				j, err = a.Engine.CancelAs(j.ID, o.CancelledBy)
			}
		}
	} else {
		var p model.Peer
		p, err = a.Peers.Get(o.PeerID)
		if err == nil && p.Revoked {
			err = i18n.Err("err.app.peer_revoked")
		}
		if err == nil && o.Cancel {
			err = peer.Call(ctx, p, "POST", "/v1/cancel-request", map[string]string{"request_id": o.Request.RequestID}, nil)
		}
		if err == nil && o.Job == nil {
			err = peer.Call(ctx, p, "POST", "/v1/jobs", o.Request, &j)
			var rejection *model.TaskRejection
			rejected = errors.As(err, &rejection) && rejection.Matches(o.Request)
		} else if err == nil {
			err = peer.Call(ctx, p, "GET", "/v1/jobs/"+url.PathEscape(o.Job.ID), nil, &j)
		}
	}
	o.Updated = model.Now()
	if err != nil {
		msg, key, args := i18n.LocalizeError(i18n.Effective(), err)
		o.Error = msg
		o.ErrorKey = key
		o.ErrorArgs = args
		o.State = "delivery_unknown"
		if rejected {
			o.State = "rejected"
		}
	} else {
		o.Job = &j
		o.Error = ""
		o.ErrorKey = ""
		o.ErrorArgs = nil
		o.State = "delivered"
	}
	_, _ = a.mergeOutboxState(o)
}
