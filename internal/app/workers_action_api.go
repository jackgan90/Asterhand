package app

import (
	"net/http"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
)

func (a *App) workersActionAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action   string `json:"action"` // cancel | reconcile | resolve | close
		TurnID   string `json:"turn_id,omitempty"`
		WorkerID string `json:"worker_id,omitempty"`
		Reason   string `json:"reason,omitempty"`
	}
	if err := read(w, r, &in); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	switch in.Action {
	case "cancel":
		turn, err := a.Workers.Cancel(r.Context(), in.TurnID, "")
		if err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		a.notifyWorkers()
		send(w, http.StatusOK, map[string]any{"turn": turn, "active_turns": a.Workers.ActiveTurnsSnapshot()})
	case "reconcile":
		turn, err := a.Workers.ReconcileTurn(r.Context(), in.TurnID)
		if err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		a.notifyWorkers()
		send(w, http.StatusOK, map[string]any{"turn": turn, "active_turns": a.Workers.ActiveTurnsSnapshot()})
	case "resolve":
		if strings.TrimSpace(in.Reason) == "" {
			in.Reason = "Closed by local human operator"
		}
		turn, err := a.Workers.ResolveTurn(in.TurnID, "human:web", in.Reason)
		if err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		a.notifyWorkers()
		send(w, http.StatusOK, map[string]any{"turn": turn, "active_turns": a.Workers.ActiveTurnsSnapshot()})
	case "close":
		wk, err := a.Workers.CloseWorker(r.Context(), in.WorkerID, "")
		if err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		a.notifyWorkers()
		send(w, http.StatusOK, map[string]any{"worker": wk, "active_turns": a.Workers.ActiveTurnsSnapshot()})
	default:
		a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", "action must be cancel, reconcile, resolve, or close"))
	}
}
