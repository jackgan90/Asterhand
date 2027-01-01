package app

import (
	"context"
	"net/http"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/localcommands/wire"
)

type commandDeleteItem struct {
	ID        string `json:"command_id"`
	Revision  string `json:"expected_revision"`
	Operation string `json:"operation_id"`
}

// A bounded human adapter, not a second deletion implementation. Each item's
// durable identity survives a lost HTTP reply; replay goes through the journal.
func (a *App) deleteCommandBatch(w http.ResponseWriter, r *http.Request) {
	webHumanBatch(w, r, a, a.deleteCommandBatchCore)
}

func (a *App) deleteCommandBatchCore(ctx context.Context, dispatch humanDispatch, items []commandDeleteItem) (any, error) {
	return runHumanItemBatch(ctx, a, dispatch, items, "commands_delete",
		func(item commandDeleteItem) (string, string, any, bool) {
			ok := wire.ValidID(item.ID) && item.Revision != "" && len(item.Revision) <= 128
			return item.ID, item.Operation, automation.CommandVersion{ID: item.ID, Revision: item.Revision}, ok
		},
	)
}
