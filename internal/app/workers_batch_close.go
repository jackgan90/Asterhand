package app

import (
	"context"
	"net/http"
	"strings"
)

type workerCloseItem struct {
	WorkerID  string `json:"worker_id"`
	Operation string `json:"operation_id"`
}

// A bounded human adapter, not a second worker-close implementation. Each
// item's durable identity survives a lost HTTP reply; replay goes through the journal.
func (a *App) closeWorkerBatch(w http.ResponseWriter, r *http.Request) {
	webHumanBatch(w, r, a, a.workersCloseBatch)
}

func (a *App) workersCloseBatch(ctx context.Context, dispatch humanDispatch, items []workerCloseItem) (any, error) {
	return runHumanItemBatch(ctx, a, dispatch, items, "workers_close",
		func(item workerCloseItem) (string, string, any, bool) {
			id := item.WorkerID
			ok := id != "" && strings.TrimSpace(id) == id && len(id) <= 128
			return id, item.Operation, workerCloseInput{WorkerID: id}, ok
		},
	)
}
