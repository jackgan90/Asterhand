package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
)

type humanCallInput struct {
	Name      string          `json:"operation"`
	ID        string          `json:"operation_id,omitempty"`
	Node      string          `json:"node_id,omitempty"`
	Arguments json.RawMessage `json:"arguments"`
}

// The browser adapter has already checked the cookie, origin and CSRF token.
// Charge the complete encoded envelope, including whitespace and operation ID.
func (a *App) automationHumanCall(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ipc.MaxCommandBytes))
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, i18n.Err("web.management.too_large"))
		return
	}
	result, err := a.automationHumanCallCore(r.Context(), raw, automation.WebActor)
	if err != nil {
		status := http.StatusBadRequest
		if key, _, _ := i18n.ErrorDetails(err); key == "err.management.forbidden" {
			status = http.StatusForbidden
		}
		a.fail(w, r, status, err)
		return
	}
	send(w, http.StatusOK, result)
}

// Only ordinary editor actions enter this facade. The caller selects the
// trusted local adapter. No field in the request can select the principal.
func (a *App) automationHumanCallCore(ctx context.Context, raw json.RawMessage, actor string) (automation.Response, error) {
	var input humanCallInput
	if err := decodeManagement(raw, &input); err != nil {
		return automation.Response{}, err
	}
	if len(raw) > ipc.HumanCallLimit(input.Name) {
		return automation.Response{}, i18n.Err("web.management.too_large")
	}
	node := a.Config.Get().NodeID
	if input.Node != "" && input.Node != node {
		return automation.Response{Version: automation.APIVersion, Node: node, Instance: a.Automation.Registry.Instance,
			Error: automation.Fail("wrong_node", i18n.T(a.requestLocale(nil), "err.management.wrong_node"))}, nil
	}
	switch input.Name {
	case "commands_create", "commands_patch", "settings_patch":
	case "workspaces_get", "workspace_files_list", "workspace_files_search", "workspace_files_read",
		"workspace_versions_list", "workspace_versions_get", "workspace_versions_restore", "turn_activities_list", "turn_activities_get",
		"workspace_operations_get", "workspace_operations_resolve", "artifacts_list", "artifacts_get", "artifacts_read":
	default:
		return automation.Response{}, i18n.Err("err.management.forbidden")
	}
	req := automation.Request{Version: automation.APIVersion, Node: node, Operation: input.Name, ID: input.ID, Arguments: input.Arguments}
	// Domain rejections are structured results, distinct from a lost response.
	if actor == automation.ManagementActor {
		return a.Automation.Registry.DispatchManagement(ctx, req), nil
	}
	return a.Automation.Registry.DispatchHuman(ctx, req), nil
}
