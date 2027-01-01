package app

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type webRoleDetail struct {
	RoleView
	WorkspaceStatus *workspace.Status `json:"workspace_status,omitempty"`
}

func (a *App) enrichRoleView(v RoleView) webRoleDetail {
	detail := webRoleDetail{RoleView: v}
	if a.Chat != nil {
		if ws, err := a.Chat.WorkspaceForRole(v.ID); err == nil && ws != nil {
			st := ws.Status()
			detail.WorkspaceStatus = &st
		}
	}
	return detail
}

func (a *App) sendRoleError(w http.ResponseWriter, r *http.Request, err error) {
	status, payload := roleFailure(a.requestLocale(r), err)
	send(w, status, payload)
}
func roleFailure(locale string, err error) (int, map[string]any) {
	status := http.StatusBadRequest
	var busy *RoleBusyError
	var busyRoles []string
	if errors.As(err, &busy) {
		status = http.StatusConflict
		busyRoles = busy.BusyRoles
		if busy.Err != nil {
			err = busy.Err
		}
	}
	pub := conversation.PublicError(err)
	switch pub.Code {
	case "not_found", "role_deleted":
		status = http.StatusNotFound
	case "forbidden", "human_required":
		status = http.StatusForbidden
	case "busy", "conflict", "revision_conflict", "role_archived", "role_limit_reached", "name_duplicate":
		status = http.StatusConflict
	case "invalid_request", "invalid_target":
		status = http.StatusBadRequest
	default:
		if status == http.StatusBadRequest {
			status = http.StatusConflict
		}
	}
	payload := errorPayload(locale, err)
	payload["code"] = pub.Code
	if len(busyRoles) > 0 {
		payload["busy_roles"] = busyRoles
	}
	return status, payload
}

func (a *App) rolesAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path := strings.TrimPrefix(r.URL.Path, "/api/roles")
	if path == "" || path == "/" {
		switch r.Method {
		case http.MethodGet:
			a.handleRolesList(w, r)
		case http.MethodPost:
			a.handleRolesCreate(w, r)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}
	if !strings.HasPrefix(path, "/") {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(path, "/")
	roleID, sub, hasSub := strings.Cut(rest, "/")
	if !wire.ValidRoleID(roleID) {
		a.sendRoleError(w, r, conversation.FailKey("invalid_target", "err.conv.wire.invalid_target"))
		return
	}
	if !hasSub || sub == "" {
		switch r.Method {
		case http.MethodGet:
			checkSync := r.URL.Query().Get("check_sync") == "1"
			view, err := a.GetRole(r.Context(), roleID, checkSync)
			if err != nil {
				a.sendRoleError(w, r, err)
				return
			}
			send(w, http.StatusOK, a.enrichRoleView(view))
		case http.MethodPatch:
			a.handleRolesPatch(w, r, roleID)
		case http.MethodDelete:
			a.handleRolesDelete(w, r, roleID)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}
	switch sub {
	case "archive":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		a.handleRolesArchive(w, r, roleID, true)
	case "unarchive":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		a.handleRolesArchive(w, r, roleID, false)
	case "workspace/permission":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		a.handleRoleWorkspacePermission(w, r, roleID)
	case "metadata-sync/resolve":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		a.handleRoleMetadataSyncResolve(w, r, roleID)
	default:
		http.NotFound(w, r)
	}
}

func (a *App) handleRolesList(w http.ResponseWriter, r *http.Request) {
	send(w, http.StatusOK, a.rolesSnapshot(r.URL.Query().Get("include_archived") == "1"))
}

func (a *App) rolesSnapshot(includeArchived bool) any {
	roles := a.ListRoles(includeArchived)
	items := make([]webRoleDetail, 0, len(roles))
	for _, role := range roles {
		items = append(items, a.enrichRoleView(role))
	}
	c := a.Config.Get()
	var models []string
	if p, err := llm.Resolve(c.LLM.Provider); err == nil {
		models = append([]string(nil), p.Describe().Models...)
	}
	hasKey := false
	if a.Config != nil {
		if _, err := a.Config.Key(); err == nil {
			hasKey = true
		}
	}
	toolsSupported := false
	if a.Chat != nil {
		if ws, err := a.Chat.Workspace(); err == nil && ws != nil {
			toolsSupported = ws.Status().Supported
		}
	}
	return map[string]any{
		"items":           items,
		"provider":        c.LLM.Provider,
		"default_model":   c.LLM.Model,
		"models":          models,
		"has_key":         hasKey,
		"tools_supported": toolsSupported,
		"max_active":      config.MaxActiveRoles,
		"max_total":       config.MaxTotalRoles,
	}
}

func (a *App) handleRolesCreate(w http.ResponseWriter, r *http.Request) {
	var input humanRolesCreateInput
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := a.humanRolesCreate(r.Context(), input)
	if err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, result)
}

type humanRolesCreateInput struct {
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	Persona       string `json:"persona,omitempty"`
	ModelOverride string `json:"model_override,omitempty"`
	ToolsEnabled  *bool  `json:"tools_enabled,omitempty"`
}

func (a *App) humanRolesCreate(ctx context.Context, input humanRolesCreateInput) (any, error) {
	view, err := a.CreateRole(ctx, CreateRoleInput{
		Name:           input.Name,
		Description:    input.Description,
		Persona:        input.Persona,
		ModelOverride:  input.ModelOverride,
		ToolsEnabled:   input.ToolsEnabled,
		FromAutomation: false,
	})
	if err != nil {
		return nil, err
	}
	return a.enrichRoleView(view), nil
}

func (a *App) handleRolesPatch(w http.ResponseWriter, r *http.Request, roleID string) {
	var input humanRolesPatchInput
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := a.humanRolesPatch(r.Context(), roleID, input)
	if err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, result)
}

type humanRolesPatchInput struct {
	ExpectedRevision string  `json:"expected_revision"`
	Name             *string `json:"name,omitempty"`
	Description      *string `json:"description,omitempty"`
	Persona          *string `json:"persona,omitempty"`
	ModelOverride    *string `json:"model_override,omitempty"`
}

func (a *App) humanRolesPatch(ctx context.Context, roleID string, input humanRolesPatchInput) (any, error) {
	view, err := a.PatchRole(ctx, PatchRoleInput{
		RoleID:           roleID,
		ExpectedRevision: input.ExpectedRevision,
		Name:             input.Name,
		Description:      input.Description,
		Persona:          input.Persona,
		ModelOverride:    input.ModelOverride,
		FromAutomation:   false,
		HasExecuteGrant:  true,
	})
	if err != nil {
		return nil, err
	}
	return a.enrichRoleView(view), nil
}

func (a *App) handleRolesArchive(w http.ResponseWriter, r *http.Request, roleID string, archived bool) {
	var input humanRolesArchiveInput
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := a.humanRolesArchive(r.Context(), roleID, archived, input)
	if err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, result)
}

type humanRolesArchiveInput struct {
	ExpectedRevision string `json:"expected_revision"`
}

func (a *App) humanRolesArchive(ctx context.Context, roleID string, archived bool, input humanRolesArchiveInput) (any, error) {
	view, err := a.SetRoleArchived(ctx, roleID, archived, input.ExpectedRevision, false)
	if err != nil {
		return nil, err
	}
	return a.enrichRoleView(view), nil
}

func (a *App) handleRolesDelete(w http.ResponseWriter, r *http.Request, roleID string) {
	var input humanRolesDeleteInput
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := a.humanRolesDelete(r.Context(), roleID, a.requestLocale(r), input)
	if err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, result)
}

type humanRolesDeleteInput struct {
	ExpectedRevision string `json:"expected_revision"`
	ConfirmName      string `json:"confirm_name"`
}

func (a *App) humanRolesDelete(ctx context.Context, roleID string, locale string, input humanRolesDeleteInput) (any, error) {
	role, ok := a.Config.Get().Role(roleID)
	if !ok {
		return nil, conversation.FailKey("not_found", "err.conv.wrong_node_target")
	}
	expectedName := strings.TrimSpace(config.EffectiveRoleDisplayName(role, locale))
	if strings.TrimSpace(input.ConfirmName) == "" || strings.TrimSpace(input.ConfirmName) != expectedName {
		return nil, conversation.FailKey("invalid_request", "err.role.delete_confirm_mismatch")
	}
	if err := a.DeleteRole(ctx, roleID, input.ExpectedRevision); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true, "role_id": roleID}, nil
}

func (a *App) handleRoleWorkspacePermission(w http.ResponseWriter, r *http.Request, roleID string) {
	var input humanRoleWorkspacePermissionInput
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := a.humanRoleWorkspacePermission(r.Context(), roleID, input)
	if err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, result)
}

type humanRoleWorkspacePermissionInput struct {
	Enabled       *bool  `json:"enabled,omitempty"`
	Revision      string `json:"expected_revision,omitempty"`
	ExecutionMode string `json:"execution_mode,omitempty"`
	RemoveRuleID  string `json:"remove_rule_id,omitempty"`
}

func (a *App) humanRoleWorkspacePermission(ctx context.Context, roleID string, input humanRoleWorkspacePermissionInput) (any, error) {
	if a.chatRuntime == nil {
		return nil, conversation.FailKey("unsupported", "err.workspace.unsupported")
	}
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	if del, ok := a.getRoleDeleteRecord(roleID); ok && del.State != "" {
		return nil, conversation.FailKey("role_deleted", "err.conv.wrong_node_target")
	}
	if input.Enabled == nil && (input.ExecutionMode != "" || input.RemoveRuleID != "") {
		st, err := a.chatRuntime.SetRoleWorkspaceTrustPolicy(ctx, roleID, input.ExecutionMode, input.RemoveRuleID)
		if err != nil {
			return nil, err
		}
		a.notifyRefresh("roles", "settings")
		view, _ := a.GetRole(ctx, roleID, false)
		return map[string]any{"workspace_status": st, "role": a.enrichRoleView(view)}, nil
	}
	if input.Enabled == nil {
		return nil, conversation.FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	releaseChat, busyRoles, err := a.Chat.BeginConfigurationWithBusyRoles()
	if err != nil {
		return nil, &RoleBusyError{BusyRoles: busyRoles, Err: err}
	}
	defer releaseChat()
	st, err := a.chatRuntime.SetRoleWorkspacePolicy(ctx, roleID, *input.Enabled, input.Revision)
	if err != nil {
		return nil, err
	}
	if a.Input != nil {
		a.Input.ChatChanged("")
	}
	a.notifyRefresh("roles", "settings")
	view, _ := a.GetRole(ctx, roleID, false)
	return map[string]any{"workspace_status": st, "role": a.enrichRoleView(view)}, nil
}

func (a *App) handleRoleMetadataSyncResolve(w http.ResponseWriter, r *http.Request, roleID string) {
	var input humanRoleMetadataSyncResolveInput
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := a.humanRoleMetadataSyncResolve(r.Context(), roleID, input)
	if err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, result)
}

type humanRoleMetadataSyncResolveInput struct {
	Action               string `json:"action"`
	ExpectedRoleRevision string `json:"expected_role_revision"`
	ExpectedSourceHash   string `json:"expected_source_hash"`
	ExpectedSyncRevision string `json:"expected_sync_revision"`
}

func (a *App) humanRoleMetadataSyncResolve(ctx context.Context, roleID string, input humanRoleMetadataSyncResolveInput) (any, error) {
	var op executor.ReconcileOp
	switch input.Action {
	case "adopt_backend":
		op = executor.ReconcileAdoptBackend
	case "keep_host":
		op = executor.ReconcileKeepHost
	default:
		return nil, conversation.FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	rec, view, err := a.ResolveRoleMetadataDrift(ctx, executor.ReconcileRequest{
		RoleID:               roleID,
		Op:                   op,
		ExpectedRoleRevision: input.ExpectedRoleRevision,
		ExpectedSourceHash:   input.ExpectedSourceHash,
		ExpectedSyncRevision: input.ExpectedSyncRevision,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"metadata_sync": rec, "role": a.enrichRoleView(view)}, nil
}

func (a *App) uiPrefLastLocalRoleAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		send(w, http.StatusOK, map[string]string{"role_id": a.LastLocalRoleID()})
	case http.MethodPost:
		var input struct {
			RoleID string `json:"role_id"`
		}
		if err := read(w, r, &input); err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		if err := a.SetLastLocalRoleID(input.RoleID); err != nil {
			a.sendRoleError(w, r, err)
			return
		}
		send(w, http.StatusOK, map[string]string{"role_id": a.LastLocalRoleID()})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
