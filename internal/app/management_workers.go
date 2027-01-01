package app

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
)

type workerPageQuery struct {
	Cursor string `json:"cursor"`
	Limit  int    `json:"limit"`
}

type workerDirectoryQuery struct {
	workerPageQuery
	IncludeClosed bool `json:"include_closed"`
}

type workerPage[T any] struct {
	Items      []T    `json:"items"`
	HasMore    bool   `json:"has_more"`
	NextCursor string `json:"next_cursor"`
}

func (a *App) managementWorkers(ctx context.Context, m ipc.Message) (any, error) {
	if a.Workers == nil {
		return nil, i18n.Err("err.management.worker_unavailable")
	}
	switch m.Op {
	case "workers.list":
		var in workerDirectoryQuery
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.workersListPage(in)
	case "workers.interactions_list":
		var in workerPageQuery
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.workersInteractions(in)
	case "workers.get":
		var in workerDetailQuery
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.workersQueryGet(in)
	case "workers.turns":
		in := workerTimelineQuery{Limit: webTurnsPageSize}
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.workersQueryTurns(in)
	case "workers.result":
		in := workerTextQuery{MaxBytes: 32 << 10}
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.workersQueryResult(in)
	case "workers.logs":
		var in workerLogQuery
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.workersQueryLogs(in)
	case "workers.action":
		var in workerActionRequest
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.workersAction(ctx, in, automation.ManagementActor)
	case "workers.close_batch":
		var in humanItemBatch[workerCloseItem]
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.workersCloseBatch(ctx, a.Automation.Registry.DispatchManagement, in.Items)
	case "workers.interaction_decide":
		var in workerDecisionRequest
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.decideInteractionHuman(in)
	case "workers.session_auto_approve":
		var in workerAutoApproveRequest
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.sessionAutoApprove(in)
	}
	return nil, i18n.Err("err.management.protocol")
}

func validWorkerReference(id string) bool {
	return id != "" && len(id) <= 128 && strings.TrimSpace(id) == id
}

// The row budget is independent of the per-worker detail budget. Reserve
// envelope space and resume at the last delivered worker, not the DB page end.
const workerDirectoryBytes = 32 << 10

func (a *App) workersListPage(in workerDirectoryQuery) (workerPage[workers.Worker], error) {
	out := workerPage[workers.Worker]{Items: []workers.Worker{}}
	limit, err := automation.PageLimit(in.Limit)
	if err != nil {
		return out, err
	}
	binding := []any{"workers.list", in.IncludeClosed}
	cursor, err := automation.ParseCursor(in.Cursor, binding)
	if err != nil {
		return out, err
	}
	items, more, rev, err := a.Workers.ListPage("", "", in.IncludeClosed, cursor.Revision, cursor.After, limit)
	if err != nil {
		return out, err
	}
	size := 1024
	for _, item := range items {
		if item.RoleHint != "" {
			item.DetailsOmitted = appendUniqueField(item.DetailsOmitted, "role_hint")
			item.RoleHint = ""
		}
		item.Warnings = nil
		item.ContextSnapshot = nil
		bytes := serializedJSONBytes(item)
		if bytes > workerDirectoryBytes-1024 {
			item = minimalWorkerSummary(item)
			bytes = serializedJSONBytes(item)
		}
		size += bytes + 1
		if size > workerDirectoryBytes {
			more = true
			break
		}
		out.Items = append(out.Items, item)
	}
	if more && len(out.Items) > 0 {
		out.HasMore = true
		out.NextCursor = automation.EncodeCursor(binding, rev, workers.EncodeWorkerListAfter(out.Items[len(out.Items)-1]))
	}
	return out, nil
}

// Approval details must stay inspectable. Page the ordered queue without
// truncating a command or hiding write paths to squeeze in another request.
func (a *App) workersInteractions(in workerPageQuery) (workerPage[webInteractionView], error) {
	items := projectWebInteractions(a.Workers.ListAllPendingInteractionDetails())
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.RequestID
	}
	return interactionPage(items, operations.Hash(ids), in)
}

func interactionPage(items []webInteractionView, rev string, in workerPageQuery) (workerPage[webInteractionView], error) {
	const binding = "workers.interactions_list"
	out := workerPage[webInteractionView]{Items: []webInteractionView{}}
	limit, err := automation.PageLimit(in.Limit)
	if err != nil {
		return out, err
	}
	start := 0
	if in.Cursor != "" {
		cursor, err := automation.ParseCursor(in.Cursor, binding)
		if err != nil {
			return out, err
		}
		if cursor.Revision != rev {
			return out, &automation.Error{Code: "conflict", MessageKey: "err.management.worker_invalid"}
		}
		start, err = strconv.Atoi(cursor.After)
		if err != nil || start < 1 || start >= len(items) {
			return out, i18n.Err("err.management.worker_invalid")
		}
	}
	size := 1024
	for _, item := range items[start:min(len(items), start+limit)] {
		size += serializedJSONBytes(item) + 1
		if size > ipc.MaxMessageBytes-(64<<10) {
			if len(out.Items) == 0 {
				return out, i18n.Err("web.management.too_large")
			}
			break
		}
		out.Items = append(out.Items, item)
	}
	if next := start + len(out.Items); next < len(items) {
		out.HasMore = true
		out.NextCursor = automation.EncodeCursor(binding, rev, strconv.Itoa(next))
	}
	return out, nil
}
