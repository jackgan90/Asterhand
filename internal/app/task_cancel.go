package app

import (
	"context"
	"errors"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
)

func (a *App) cancelLocalJobWithOutbox(ctx context.Context, id, actor string, allowOutbox func(targetNodeID, projectID string) error) (model.Job, error) {
	ref, err := a.cancelTaskWithOutbox(ctx, "job", id, actor, allowOutbox)
	if err != nil {
		return model.Job{}, err
	}
	j := *ref.route
	if ref.outbox == nil && model.Terminal(j.State) && j.State != "cancelled" {
		return j, i18n.Err("err.tasks.already_finished")
	}
	return j, nil
}

func (a *App) cancelTaskWithOutbox(ctx context.Context, kind, id, actor string, allowOutbox func(targetNodeID, projectID string) error) (chatTaskReference, error) {
	a.outboxMu.Lock()
	defer a.outboxMu.Unlock()
	if err := ctx.Err(); err != nil {
		return chatTaskReference{}, err
	}
	ref, err := a.chatTaskLoad(kind, id)
	if err != nil {
		return ref, err
	}
	// Resolve the first outbox under the same lock as its publication.
	if ref.outbox == nil && ref.route != nil && ref.route.Request.Mode == "route" {
		ref, err = a.chatTaskLoad("auto", ref.route.ID)
		if err != nil {
			return ref, err
		}
	}
	var cancelErr error
	if o := ref.outbox; o != nil {
		if allowOutbox != nil {
			if err := allowOutbox(o.PeerID, o.Request.ProjectID); err != nil {
				return ref, err
			}
		}
		if err := a.cancelOutbox(o.ID, actor); err != nil {
			cancelErr = err
		} else {
			o.Cancel = true
		}
	}
	if ref.route != nil && !model.Terminal(ref.route.State) {
		j, err := a.cancelPersistedJob(ref.route.ID, actor)
		if err == nil {
			ref.route = &j
		}
		cancelErr = errors.Join(cancelErr, err)
	}
	if o := ref.outbox; o != nil && o.PeerID == a.Config.Get().NodeID && o.Job != nil && !model.Terminal(o.Job.State) {
		j, err := a.cancelPersistedJob(o.Job.ID, actor)
		if err == nil {
			o.Job = &j
		}
		cancelErr = errors.Join(cancelErr, err)
	}
	return ref, cancelErr
}

func (a *App) cancelPersistedJob(id, actor string) (model.Job, error) {
	j, err := a.Engine.CancelAs(id, actor)
	if err == nil {
		return j, nil
	}
	// A failed transaction may return its tentative cancelled state. Read the
	// durable job to recognize a concurrent finish without masking a rollback.
	var persisted model.Job
	if readErr := a.Store.Get("job", id, &persisted); readErr == nil && model.Terminal(persisted.State) {
		return persisted, nil
	}
	return model.Job{}, err
}
