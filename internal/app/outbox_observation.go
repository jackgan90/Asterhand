package app

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/store"
)

func (a *App) jobAnswer(w http.ResponseWriter, r *http.Request, id, actor, locale string, local bool) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input remoteAnswerInput
	if err := read(w, r, &input); err != nil {
		if local {
			a.fail(w, r, http.StatusBadRequest, err)
		} else {
			send(w, http.StatusBadRequest, peer.AnswerRejection{JobID: id, Code: "invalid_request"})
		}
		return
	}
	job, err := a.Engine.Answer(id, input.InteractionID, input.Attempt, input.AnswerID, input.Answer, actor)
	if err != nil {
		if local {
			a.fail(w, r, http.StatusConflict, err)
		} else {
			a.failPeerAnswer(w, r, id, err)
		}
		return
	}
	send(w, http.StatusOK, localizeJob(locale, job))
}

func (a *App) failPeerAnswer(w http.ResponseWriter, r *http.Request, id string, err error) {
	code, status := "", http.StatusConflict
	var keyed interface {
		I18nKey() (string, map[string]string)
	}
	if errors.Is(err, store.ErrNotFound) {
		code = "not_found"
	} else if errors.As(err, &keyed) {
		key, _ := keyed.I18nKey()
		switch key {
		case "err.tasks.answer_invalid":
			code, status = "invalid_request", http.StatusBadRequest
		case "err.tasks.answer_attempt_mismatch", "err.tasks.answer_already_answered":
			code = "conflict"
		case "err.tasks.approval_local_only":
			code = "human_required"
		case "err.tasks.question_expired":
			code = "question_expired"
		}
	}
	if code == "" {
		a.fail(w, r, http.StatusInternalServerError, err)
		return
	}
	send(w, status, peer.AnswerRejection{JobID: id, Code: code})
}

func (a *App) reconcileOutboxState(ctx context.Context, id string) (model.Outbox, error) {
	var o model.Outbox
	if err := a.Store.Get("outbox", id, &o); err != nil || o.Job == nil {
		return o, err
	}
	var job model.Job
	var err error
	if o.PeerID == a.Config.Get().NodeID {
		err = a.Store.Get("job", o.Job.ID, &job)
	} else {
		var paired model.Peer
		paired, err = a.Peers.Get(o.PeerID)
		if err == nil && paired.Revoked {
			err = i18n.Err("err.app.peer_revoked")
		}
		if err == nil {
			err = peer.Call(ctx, paired, "GET", "/v1/jobs/"+url.PathEscape(o.Job.ID), nil, &job)
		}
	}
	if err != nil {
		return o, err
	}
	if job.ID != o.Job.ID {
		return o, store.ErrConflict
	}
	o.Job, o.State, o.Updated = &job, "delivered", model.Now()
	o.Error, o.ErrorKey, o.ErrorArgs = "", "", nil
	return a.mergeOutboxState(o)
}

func (a *App) mergeOutboxState(observed model.Outbox) (model.Outbox, error) {
	var merged model.Outbox
	err := a.Store.Modify("outbox", observed.ID, func(raw []byte) (any, error) {
		var current model.Outbox
		if err := decode(raw, &current); err != nil {
			return nil, err
		}
		merged = current
		if current.State == "rejected" || current.State == "cancelled" {
			return current, nil
		}
		if current.Job != nil && observed.State == "delivery_unknown" {
			merged.Error, merged.ErrorKey, merged.ErrorArgs = observed.Error, observed.ErrorKey, observed.ErrorArgs
			merged.Updated = observed.Updated
			return merged, nil
		}
		if current.Job != nil && (observed.Job == nil || observed.State != "delivered" ||
			observed.Job.ID != current.Job.ID || observed.Job.Seq < current.Job.Seq) {
			return current, nil
		}
		observed.Cancel, observed.CancelledBy = current.Cancel, current.CancelledBy
		merged = observed
		return merged, nil
	})
	return merged, err
}
