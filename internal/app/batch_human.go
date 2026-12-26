package app

import (
	"net/http"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/operations"
)

// runHumanItemBatch validates a bounded 1..32 distinct-item human Web batch
// request and dispatches each item sequentially through DispatchHuman so every
// item retains its own durable journal receipt and per-item response.
func runHumanItemBatch[T any](
	a *App,
	w http.ResponseWriter,
	r *http.Request,
	operation string,
	invalidMessage string,
	extract func(T) (itemID, operationID string, args any, ok bool),
) {
	var input struct {
		Items []T `json:"items"`
	}
	if err := readCommand(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	if len(input.Items) == 0 || len(input.Items) > 32 {
		a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", invalidMessage))
		return
	}
	ids := make(map[string]bool, len(input.Items))
	ops := make(map[string]bool, len(input.Items))
	type preparedItem struct {
		opID string
		args any
	}
	prepared := make([]preparedItem, 0, len(input.Items))
	for _, item := range input.Items {
		id, opID, args, ok := extract(item)
		if !ok || operations.CheckName(opID, operation) != nil || ids[id] || ops[opID] {
			a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", invalidMessage))
			return
		}
		ids[id], ops[opID] = true, true
		prepared = append(prepared, preparedItem{opID: opID, args: args})
	}
	nodeID := a.Config.Get().NodeID
	results := make([]automation.Response, 0, len(prepared))
	for _, item := range prepared {
		results = append(results, a.Automation.Registry.DispatchHuman(r.Context(), automation.Request{
			Version:   automation.APIVersion,
			Node:      nodeID,
			Operation: operation,
			ID:        item.opID,
			Arguments: compactResult(item.args),
		}))
	}
	send(w, http.StatusOK, map[string]any{"results": results})
}
