package app

import (
	"net/http"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/operations"
)

type workerCloseItem struct {
	WorkerID  string `json:"worker_id"`
	Operation string `json:"operation_id"`
}

// A bounded human adapter, not a second worker-close implementation. Each
// item's durable identity survives a lost HTTP reply; replay goes through the journal.
func (a *App) closeWorkerBatch(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Items []workerCloseItem `json:"items"`
	}
	if err := readCommand(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	ids, operationsSeen := map[string]bool{}, map[string]bool{}
	valid := len(input.Items) > 0 && len(input.Items) <= 32
	for _, item := range input.Items {
		id := item.WorkerID
		valid = valid && id != "" && strings.TrimSpace(id) == id && len(id) <= 128 &&
			operations.CheckName(item.Operation, "workers_close") == nil && !ids[id] && !operationsSeen[item.Operation]
		ids[id], operationsSeen[item.Operation] = true, true
	}
	if !valid {
		a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", "Expected 1-32 distinct workers and operation identities"))
		return
	}
	results := make([]automation.Response, 0, len(input.Items))
	for _, item := range input.Items {
		response := a.Automation.Registry.DispatchHuman(r.Context(), automation.Request{
			Version:   automation.APIVersion,
			Node:      a.Config.Get().NodeID,
			Operation: "workers_close",
			ID:        item.Operation,
			Arguments: compactResult(workerCloseInput{WorkerID: item.WorkerID}),
		})
		results = append(results, response)
	}
	send(w, http.StatusOK, map[string]any{"results": results})
}
