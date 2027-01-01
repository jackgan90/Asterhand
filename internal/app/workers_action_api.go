package app

import (
	"context"
	"net/http"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

type workerActionRequest struct {
	Action   string `json:"action"`
	TurnID   string `json:"turn_id,omitempty"`
	WorkerID string `json:"worker_id,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

func (a *App) workersActionAPI(w http.ResponseWriter, r *http.Request) {
	var in workerActionRequest
	if err := readCommand(w, r, &in); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := a.workersAction(r.Context(), in, automation.WebActor)
	if err == nil && r.URL.Query().Get("compact") != "1" {
		result["active_turns"] = a.Workers.ActiveTurnsSnapshot()
	}
	a.workersReply(w, r, result, err)
}

func (a *App) workersAction(ctx context.Context, in workerActionRequest, actor string) (map[string]any, error) {
	if in.Action == "close" {
		if !validWorkerReference(in.WorkerID) {
			return nil, i18n.Err("err.management.worker_invalid")
		}
	} else if !validWorkerReference(in.TurnID) {
		return nil, i18n.Err("err.management.worker_invalid")
	}
	var item any
	var err error
	key := "turn"
	switch in.Action {
	case "cancel":
		item, err = a.Workers.Cancel(ctx, in.TurnID, "")
	case "reconcile":
		item, err = a.Workers.ReconcileTurn(ctx, in.TurnID)
	case "resolve":
		if strings.TrimSpace(in.Reason) == "" {
			in.Reason = i18n.T(a.requestLocale(nil), "err.management.worker_resolved")
		}
		item, err = a.Workers.ResolveTurn(in.TurnID, actor, in.Reason)
	case "close":
		key = "worker"
		item, err = a.Workers.CloseWorker(ctx, in.WorkerID, "")
	default:
		return nil, i18n.Err("err.management.worker_invalid")
	}
	if err != nil {
		return nil, err
	}
	a.notifyWorkers()
	return map[string]any{key: item}, nil
}
