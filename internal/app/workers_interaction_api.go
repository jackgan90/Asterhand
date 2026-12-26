package app

import (
	"net/http"

	"github.com/jackgan90/Asterhand/internal/workers"
)

func (a *App) workersInteractionsAPI(w http.ResponseWriter, r *http.Request) {
	send(w, http.StatusOK, map[string]any{
		"items": a.Workers.ListHumanInteractions(),
	})
}

func (a *App) workersDecideAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RequestID string              `json:"request_id"`
		Decision  string              `json:"decision"`
		Message   string              `json:"message,omitempty"`
		Text      string              `json:"text,omitempty"`
		Answers   map[string][]string `json:"answers,omitempty"`
	}
	if err := read(w, r, &in); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	view, err := a.Workers.DecideInteractionHuman(in.RequestID, workers.InteractionDecision{
		Decision: in.Decision,
		Message:  in.Message,
		Text:     in.Text,
		Answers:  in.Answers,
	})
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"resolved":     view,
		"interactions": a.Workers.ListAllPendingInteractions(),
	})
}

func (a *App) workersAutoApproveAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkerID string `json:"worker_id"`
		Enabled  bool   `json:"enabled"`
	}
	if err := read(w, r, &in); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	wk, err := a.Workers.SetSessionAutoApproveHuman(in.WorkerID, in.Enabled)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	a.notifyWorkers()
	send(w, http.StatusOK, map[string]any{"worker": wk})
}
