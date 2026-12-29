package app

import (
	"context"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/workers"
)

// The prompt and the submission both arrive through the managed panel
// transport after authorization and the thread's PanelTurn lookup.
func (a *App) panelReview(ctx context.Context, call automation.Call, turn workers.Turn, in automation.PanelRequest) (any, error) {
	if !call.Principal.Role("execute") || !i18n.ValidLocale(in.ReviewLocale) || in.RequestID == "" {
		return nil, automation.Fail("forbidden", "Approval unavailable")
	}
	if in.ReviewDecision == "" {
		v, err := a.Workers.PanelApproval(turn, in.RequestID)
		if err != nil {
			return nil, err
		}
		return map[string]string{
			"message":  panelApprovalMessage(in.ReviewLocale, v),
			"revision": call.Principal.PolicyRevision,
		}, nil
	}
	if in.ReviewRevision == "" || in.ReviewRevision != call.Principal.PolicyRevision {
		return nil, automation.Fail("conflict", "The policy changed while the approval form was open")
	}
	err := a.Workers.DecidePanelApproval(turn, in.RequestID, in.ReviewDecision, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return call.Check()
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"status": in.ReviewDecision}, nil
}

func panelHarnessDisplayName(harnessID string) string {
	switch harnessID {
	case harnesses.HarnessAntigravity:
		return "AGY"
	case harnesses.HarnessCodex:
		return "Codex"
	case harnesses.HarnessClaudeCode:
		return "Claude Code"
	case harnesses.HarnessDeepSeek:
		return "DeepSeek"
	default:
		return harnessID
	}
}

func panelApprovalMessage(locale string, v workers.PanelApprovalDetails) string {
	scope := i18n.T(locale, "common.worker_action.risk_workspace")
	if v.OutsideWorkspace {
		scope = i18n.T(locale, "common.worker_action.risk_outside")
	} else if v.ScopeIncomplete {
		scope = i18n.T(locale, "common.worker_action.risk_unknown_scope")
	}
	worker := v.WorkerAlias
	if worker == "" {
		worker = v.WorkerID
	}
	title := i18n.T(locale, "web.desktop_panel.review_title", map[string]string{
		"harness": panelHarnessDisplayName(v.HarnessID),
		"worker":  worker, "workspace": v.WorkspaceRoot, "scope": scope, "risk": v.RiskLevel,
	})
	lines := []string{title}
	for _, field := range []struct{ key, value string }{
		{"web.desktop_panel.review_tool", v.ToolName},
		{"web.desktop_panel.review_workdir", v.Workdir},
		{"web.desktop_panel.review_command", v.Command},
	} {
		if field.value != "" {
			lines = append(lines, i18n.T(locale, field.key, map[string]string{"value": field.value}))
		}
	}
	if len(v.WritePaths) > 0 {
		lines = append(lines, i18n.T(locale, "common.worker_action.write_paths", map[string]string{"paths": strings.Join(v.WritePaths, ", ")}))
	}
	if len(v.ReadPaths) > 0 {
		lines = append(lines, i18n.T(locale, "common.worker_action.read_paths", map[string]string{"paths": strings.Join(v.ReadPaths, ", ")}))
	}
	if len(v.WritePaths) == 0 && len(v.ReadPaths) == 0 && len(v.Paths) > 0 {
		lines = append(lines, i18n.T(locale, "web.desktop_panel.review_paths", map[string]string{"value": strings.Join(v.Paths, "\n")}))
	}
	if v.NetworkTarget != "" {
		lines = append(lines, i18n.T(locale, "common.worker_action.network_requested_target", map[string]string{"target": v.NetworkTarget}))
	} else if v.NetworkRequested {
		lines = append(lines, i18n.T(locale, "common.worker_action.network_requested"))
	}
	if v.ScopeIncomplete {
		lines = append(lines, i18n.T(locale, "common.worker_action.scope_incomplete"))
	}
	for _, field := range []struct{ key, value string }{
		{"web.desktop_panel.review_summary", v.Summary},
		{"web.desktop_panel.review_reason", v.Reason},
	} {
		if field.value != "" {
			lines = append(lines, i18n.T(locale, field.key, map[string]string{"value": field.value}))
		}
	}
	return strings.Join(lines, "\n")
}
