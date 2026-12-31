package app

import (
	"context"
	"errors"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/workers"
)

type harnessesListInput struct {
	DetectedOnly bool `json:"detected_only,omitempty" description:"When true, only return harnesses currently detected on this machine"`
}

type harnessesGetInput struct {
	HarnessID string `json:"harness_id" description:"Target harness identifier (antigravity, codex, claude-code, or deepseek-harness)"`
}

type harnessesModelsInput struct {
	HarnessID     string `json:"harness_id" description:"Target harness identifier (codex, claude-code, deepseek-harness, or antigravity)"`
	Refresh       bool   `json:"refresh,omitempty" description:"When true, bypass the short in-memory cache and probe the harness CLI directly"`
	IncludeHidden bool   `json:"include_hidden,omitempty" description:"When true, include hidden models on harnesses that distinguish hidden catalog entries (e.g. codex)"`
}

type harnessesListView struct {
	Revision string                  `json:"revision"`
	Items    []harnesses.HarnessView `json:"items"`
}

func (a *App) registerAutomationHarnesses(r *automation.Registry) {
	scopeHarnesses := func(p automation.Principal, target string) error {
		return p.Require("workers", target)
	}

	automation.Register(r, automation.Definition{
		Name:          "harnesses_list",
		Description:   "List known local coding harnesses, detection status, versions, capabilities, and collaboration readiness (non-secret view)",
		Role:          "read",
		Toolset:       automation.ToolsetCollab,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    resultObject("revision", "", "", map[string]any{"items": arrayOf(automation.Schema[harnesses.HarnessView]())}),
		TextProjector: automation.RichMCPText,
	}, func(v harnessesListInput) string { return "*" },
		func(p automation.Principal, v harnessesListInput) error { return scopeHarnesses(p, "*") },
		func(ctx context.Context, call automation.Call, v harnessesListInput) (automation.Outcome, error) {
			if a.Harnesses == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Harnesses service is unavailable")
			}
			st := a.Harnesses.Status()
			items := make([]harnesses.HarnessView, 0, len(st.Harnesses))
			for _, h := range st.Harnesses {
				if v.DetectedOnly && !h.Detected {
					continue
				}
				items = append(items, h)
			}
			return automation.Outcome{Data: harnessesListView{
				Revision: st.Revision,
				Items:    items,
			}}, nil
		})

	automation.Register(r, automation.Definition{
		Name:          "harnesses_get",
		Description:   "Inspect non-secret discovery status, version, capabilities, and policy state for a single local coding harness",
		Role:          "read",
		Toolset:       automation.ToolsetCollab,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[harnesses.HarnessView](),
		TextProjector: automation.RichMCPText,
	}, func(v harnessesGetInput) string { return strings.TrimSpace(v.HarnessID) },
		func(p automation.Principal, v harnessesGetInput) error {
			return scopeHarnesses(p, strings.TrimSpace(v.HarnessID))
		},
		func(ctx context.Context, call automation.Call, v harnessesGetInput) (automation.Outcome, error) {
			if a.Harnesses == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Harnesses service is unavailable")
			}
			id := strings.TrimSpace(v.HarnessID)
			if id == "" {
				return automation.Outcome{}, automation.Fail("invalid_parameters", "harness_id is required")
			}
			h, ok := a.Harnesses.Get(id)
			if !ok {
				return automation.Outcome{}, automation.Fail("not_found", "Unknown harness_id")
			}
			return automation.Outcome{Data: h}, nil
		})

	automation.Register(r, automation.Definition{
		Name:          "harnesses_models",
		Description:   "Discover native models, defaults, reasoning efforts, and supported_service_tiers for a supported worker harness using read-only, non-credential probing",
		Role:          "read",
		Toolset:       automation.ToolsetCollab,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workers.HarnessModelCatalog](),
		TextProjector: automation.RichMCPText,
	}, func(v harnessesModelsInput) string { return strings.TrimSpace(v.HarnessID) },
		func(p automation.Principal, v harnessesModelsInput) error {
			return scopeHarnesses(p, strings.TrimSpace(v.HarnessID))
		},
		func(ctx context.Context, call automation.Call, v harnessesModelsInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			cat, err := a.Workers.ListHarnessModels(ctx, workers.HarnessModelsQuery{
				HarnessID:     v.HarnessID,
				Refresh:       v.Refresh,
				IncludeHidden: v.IncludeHidden,
			})
			if err != nil {
				var probeErr *automation.Error
				if errors.As(err, &probeErr) && probeErr.Code == "probe_timeout" {
					return automation.Outcome{}, automation.Fail("probe_failed", probeErr.Message)
				}
				return automation.Outcome{}, err
			}
			return automation.Outcome{Data: cat}, nil
		})
}
