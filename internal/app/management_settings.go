package app

import (
	"context"
	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func (a *App) managementSettings(ctx context.Context, m ipc.Message) (any, error) {
	switch m.Op {
	case "settings.get":
		return a.settingsSnapshot(), nil
	case "settings.save_credential":
		var input credentialInput
		if err := decodeManagement(m.Payload, &input); err != nil {
			return nil, err
		}
		result, _, err := a.saveCredential(ctx, a.requestLocale(nil), input)
		return result, err
	case "diagnostics.get":
		return a.probeSnapshot(a.requestLocale(nil)), nil
	case "diagnostics.run":
		if err := decodeManagement(m.Payload, &struct{}{}); err != nil {
			return nil, err
		}
		if err := a.startProbe(nil, nil); err != nil {
			return nil, err
		}
		return map[string]string{"state": "running"}, nil
	case "workspace.permission_get":
		files, err := a.Chat.Workspace()
		if err != nil {
			return nil, err
		}
		return files.Status(), nil
	case "workspace.permission_save":
		var input humanRoleWorkspacePermissionInput
		if err := decodeManagement(m.Payload, &input); err != nil {
			return nil, err
		}
		out, _, err := a.setWorkspacePermission(ctx, input)
		return out, err
	case "workspace.web_search_get":
		return workspace.WebSearchConfig(a.Config.Get().EffectiveWebSearch()).Status(), nil
	case "workspace.web_search_save":
		var input webSearchSettingsInput
		if err := decodeManagement(m.Payload, &input); err != nil {
			return nil, err
		}
		return a.updateWebSearch(ctx, input)
	}
	if a.Harnesses == nil || a.Workers == nil {
		return nil, i18n.Err("err.management.worker_unavailable")
	}
	switch m.Op {
	case "harnesses.status":
		return a.harnessStatus(a.Harnesses.Status()), nil
	case "harnesses.policy_save":
		var input harnesses.UpdatePolicyInput
		if err := decodeManagement(m.Payload, &input); err != nil {
			return nil, err
		}
		st, err := a.Harnesses.UpdatePolicy(input)
		if err != nil {
			return nil, err
		}
		return a.harnessStatus(st), nil
	case "harnesses.turn_action":
		var input harnessTurnInput
		if err := decodeManagement(m.Payload, &input); err != nil {
			return nil, err
		}
		return a.harnessTurnAction(ctx, input, automation.ManagementActor)
	}
	return nil, i18n.Err("err.management.protocol")
}
