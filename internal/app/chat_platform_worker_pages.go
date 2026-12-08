package app

import (
	"context"
	"errors"
	"strconv"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func (a *App) chatHarnessList(ctx context.Context, v workspace.PlatformArgs) (any, error) {
	status := a.Harnesses.WorkerViews()
	selected := v.String("harness_id")
	items := make([]any, 0, len(status.Harnesses))
	for _, h := range status.Harnesses {
		if selected != "" && h.ID != selected || v.Bool("detected_only") && !h.Detected {
			continue
		}
		items = append(items, map[string]any{
			"harness_id": h.ID, "detected": h.Detected, "version": h.Version, "worker_enabled": h.CollabWorkerEnabled,
			"allow_workspace_write": h.AllowWorkspaceWrite, "capabilities": h.Capabilities,
		})
	}
	out := map[string]any{"revision": status.Revision, "items": items}
	if !v.Bool("include_models") || len(items) == 0 {
		return out, nil
	}
	out["harness"] = items[0]
	catalog, err := a.Workers.ListHarnessModels(ctx, workers.HarnessModelsQuery{HarnessID: selected, Refresh: v.Bool("refresh_models")})
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || isModelCatalogTimeout(err) || catalog.Status == "timeout" {
		out["models_error"] = "timeout"
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return chatModelPage(out, catalog, v)
}

func isModelCatalogTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var domain *automation.Error
	return errors.As(err, &domain) && (domain.Code == "probe_timeout" || domain.Code == "timeout")
}

func chatModelPage(out map[string]any, catalog workers.HarnessModelCatalog, v workspace.PlatformArgs) (any, error) {
	binding := []string{"chat-models", catalog.HarnessID}
	c, offset, err := platformOffset(v.String("models_cursor"), binding)
	if err != nil {
		return nil, err
	}
	revision := model.Hash([]any{catalog.HarnessID, catalog.Version, catalog.Status, catalog.DefaultModel,
		catalog.DefaultReasoningEffort, catalog.TotalModels, catalog.Truncated, catalog.UpstreamTruncated, catalog.Models})
	if c.Revision != "" && c.Revision != revision {
		return nil, platformError("conflict")
	}
	if offset > int64(len(catalog.Models)) {
		return nil, platformError("invalid_cursor")
	}
	end := min(len(catalog.Models), int(offset)+v.Int("models_limit"))
	rows := make([]platformRow, 0, end-int(offset))
	for i := int(offset); i < end; i++ {
		rows = append(rows, platformRow{catalog.Models[i], strconv.Itoa(i + 1)})
	}
	out["catalog_truncated"] = catalog.Truncated || catalog.UpstreamTruncated
	out["models_revision"], out["models_status"], out["default_model"] = revision, catalog.Status, catalog.DefaultModel
	return platformPage(out, "models", "models_next_cursor", "models_truncated", rows, end < len(catalog.Models), func(after string) string {
		return automation.EncodeCursor(binding, revision, after)
	})
}

func (a *App) chatWorkerResult(v workspace.PlatformArgs) (any, error) {
	id, ws, offset, size := v.String("turn_id"), v.String("workspace_id"), v.Int("cursor"), v.Int("max_bytes")
	var page workers.ResultPage
	var err error
	if v.String("part") == "prompt" {
		page, err = a.Workers.ReadPrompt(id, ws, offset, size)
	} else {
		page, err = a.Workers.ReadResult(id, ws, offset, size)
	}
	if err != nil {
		return nil, err
	}
	page.PartialOutput = platformPreview(page.PartialOutput, 512)
	return fitPlatformText(page.Text, len(page.Text), func(text string) any {
		out := page
		out.Text = text
		if len(text) < len(page.Text) {
			out.Complete = false
			out.NextCursor = strconv.Itoa(out.Offset + len(text))
		}
		var next *int
		if out.NextCursor != "" {
			n, _ := strconv.Atoi(out.NextCursor)
			next = &n
		}
		return struct {
			workers.ResultPage
			Cursor *int `json:"next_cursor,omitempty"`
		}{out, next}
	})
}

func (a *App) chatWorkerLogs(v workspace.PlatformArgs) (any, error) {
	id, ws, limit := v.String("turn_id"), v.String("workspace_id"), v.Int("log_limit")
	backward := !v.Has("after_seq")
	var turn workers.Turn
	var entries []workers.LogEntry
	var more bool
	var err error
	if backward {
		turn, entries, more, err = a.Workers.ReadLogsBefore(id, ws, int64(v.Int("before_seq")), limit)
	} else {
		turn, entries, more, err = a.Workers.ReadLogs(id, ws, int64(v.Int("after_seq")), limit)
	}
	if err != nil {
		return nil, err
	}
	view := buildWorkerLogsViewBudgeted(turn, entries, more, backward, workspace.PlatformResultBytes-1024)
	view.NextStep = chatWorkerHint(view.NextStep)
	return view, nil
}
