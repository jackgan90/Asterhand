package app

import (
	"net/http"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/workers"
)

// webInteractionView exposes complete human-inspection details on authenticated
// Web-only endpoints without modifying the public CLI/MCP InteractionView schema.
type webInteractionView struct {
	workers.InteractionView
	Workdir          string   `json:"workdir,omitempty"`
	ReadPaths        []string `json:"read_paths,omitempty"`
	WritePaths       []string `json:"write_paths,omitempty"`
	NetworkRequested bool     `json:"network_requested,omitempty"`
	NetworkTarget    string   `json:"network_target,omitempty"`
	ScopeIncomplete  bool     `json:"scope_incomplete,omitempty"`
}

func projectWebInteractions(items []workers.InteractionDetails) []webInteractionView {
	out := make([]webInteractionView, len(items))
	for i, d := range items {
		out[i] = webInteractionView{
			InteractionView:  d.InteractionView,
			Workdir:          d.Workdir,
			ReadPaths:        d.ReadPaths,
			WritePaths:       d.WritePaths,
			NetworkRequested: d.NetworkRequested,
			NetworkTarget:    d.NetworkTarget,
			ScopeIncomplete:  d.ScopeIncomplete,
		}
	}
	return out
}

func (a *App) workersInteractionsAPI(w http.ResponseWriter, r *http.Request) {
	send(w, http.StatusOK, map[string]any{
		"items": projectWebInteractions(a.Workers.ListHumanInteractionDetails()),
	})
}

type workerDecisionRequest struct {
	RequestID string              `json:"request_id"`
	Decision  string              `json:"decision"`
	Message   string              `json:"message,omitempty"`
	Text      string              `json:"text,omitempty"`
	Answers   map[string][]string `json:"answers,omitempty"`
}

func (a *App) workersDecideAPI(w http.ResponseWriter, r *http.Request) {
	var in workerDecisionRequest
	if err := readCommand(w, r, &in); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := a.decideInteractionHuman(in)
	if err == nil && r.URL.Query().Get("compact") != "1" {
		result["interactions"] = projectWebInteractions(a.Workers.ListAllPendingInteractionDetails())
	}
	a.workersReply(w, r, result, err)
}

// The service atomically claims the pending request. All human surfaces share
// that claim, including delayed responses from an already visible popup.
func (a *App) decideInteractionHuman(in workerDecisionRequest) (map[string]any, error) {
	if !validWorkerReference(in.RequestID) {
		return nil, i18n.Err("err.management.worker_invalid")
	}
	view, err := a.Workers.DecideInteractionHuman(in.RequestID, workers.InteractionDecision{
		Decision: in.Decision, Message: in.Message, Text: in.Text, Answers: in.Answers,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"resolved": view}, nil
}

type workerAutoApproveRequest struct {
	WorkerID string `json:"worker_id"`
	Enabled  *bool  `json:"enabled"`
}

func (a *App) workersAutoApproveAPI(w http.ResponseWriter, r *http.Request) {
	var in workerAutoApproveRequest
	if err := readCommand(w, r, &in); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	out, err := a.sessionAutoApprove(in)
	a.workersReply(w, r, out, err)
}

func (a *App) sessionAutoApprove(in workerAutoApproveRequest) (any, error) {
	if !validWorkerReference(in.WorkerID) || in.Enabled == nil {
		return nil, i18n.Err("err.management.worker_invalid")
	}
	wk, err := a.Workers.SetSessionAutoApproveHuman(in.WorkerID, *in.Enabled)
	if err != nil {
		return nil, err
	}
	a.notifyWorkers()
	return map[string]any{"worker": wk}, nil
}
