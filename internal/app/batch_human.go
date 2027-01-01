package app

import (
	"context"
	"net/http"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/operations"
)

type humanItemBatch[T any] struct {
	Items []T `json:"items"`
}

type humanDispatch func(context.Context, automation.Request) automation.Response

func webHumanBatch[T any](w http.ResponseWriter, r *http.Request, a *App, run func(context.Context, humanDispatch, []T) (any, error)) {
	var input humanItemBatch[T]
	if err := readCommand(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := run(r.Context(), a.Automation.Registry.DispatchHuman, input.Items)
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	send(w, http.StatusOK, result)
}

// Validate the complete batch before the first write. The calling transport
// fixes the human subject, and each item retains its own durable receipt.
func runHumanItemBatch[T any](
	ctx context.Context, a *App, dispatch humanDispatch, items []T, operation string,
	extract func(T) (itemID, operationID string, args any, ok bool),
) (any, error) {
	if len(items) == 0 || len(items) > 32 {
		return nil, i18n.Err("err.management.batch_invalid")
	}
	ids := make(map[string]bool, len(items))
	ops := make(map[string]bool, len(items))
	prepared := make([]automation.Request, 0, len(items))
	node := a.Config.Get().NodeID
	for _, item := range items {
		id, opID, args, ok := extract(item)
		if !ok || operations.CheckName(opID, operation) != nil || ids[id] || ops[opID] {
			return nil, i18n.Err("err.management.batch_invalid")
		}
		ids[id], ops[opID] = true, true
		prepared = append(prepared, automation.Request{
			Version: automation.APIVersion, Node: node,
			Operation: operation, ID: opID, Arguments: compactResult(args),
		})
	}
	results := make([]automation.Response, 0, len(prepared))
	for _, request := range prepared {
		results = append(results, dispatch(ctx, request))
	}
	return map[string]any{"results": results}, nil
}
