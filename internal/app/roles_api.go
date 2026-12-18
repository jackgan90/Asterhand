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
	payload := errorPayload(a.requestLocale(r), err)
	payload["code"] = pub.Code
	if len(busyRoles) > 0 {
		payload["busy_roles"] = busyRoles
	}
	send(w, status, payload)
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
	includeArchived := r.URL.Query().Get("include_archived") == "1"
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
	send(w, http.StatusOK, map[string]any{
		"items":           items,
		"provider":        c.LLM.Provider,
		"default_model":   c.LLM.Model,
		"models":          models,
		"has_key":         hasKey,
		"tools_supported": toolsSupported,
		"max_active":      config.MaxActiveRoles,
		"max_total":       config.MaxTotalRoles,
	})
}

func (a *App) handleRolesCreate(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name          string `json:"name"`
		Description   string `json:"description,omitempty"`
		Persona       string `json:"persona,omitempty"`
		ModelOverride string `json:"model_override,omitempty"`
		ToolsEnabled  *bool  `json:"tools_enabled,omitempty"`
	}
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	view, err := a.CreateRole(r.Context(), CreateRoleInput{
		Name:           input.Name,
		Description:    input.Description,
		Persona:        input.Persona,
		ModelOverride:  input.ModelOverride,
		ToolsEnabled:   input.ToolsEnabled,
		FromAutomation: false,
	})
	if err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, a.enrichRoleView(view))
}

func (a *App) handleRolesPatch(w http.ResponseWriter, r *http.Request, roleID string) {
	var input struct {
		ExpectedRevision string  `json:"expected_revision"`
		Name             *string `json:"name,omitempty"`
		Description      *string `json:"description,omitempty"`
		Persona          *string `json:"persona,omitempty"`
		ModelOverride    *string `json:"model_override,omitempty"`
	}
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	view, err := a.PatchRole(r.Context(), PatchRoleInput{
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
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, a.enrichRoleView(view))
}

func (a *App) handleRolesArchive(w http.ResponseWriter, r *http.Request, roleID string, archived bool) {
	var input struct {
		ExpectedRevision string `json:"expected_revision"`
	}
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	view, err := a.SetRoleArchived(r.Context(), roleID, archived, input.ExpectedRevision, false)
	if err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, a.enrichRoleView(view))
}

func (a *App) handleRolesDelete(w http.ResponseWriter, r *http.Request, roleID string) {
	var input struct {
		ExpectedRevision string `json:"expected_revision"`
		ConfirmName      string `json:"confirm_name"`
	}
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	role, ok := a.Config.Get().Role(roleID)
	if !ok {
		a.sendRoleError(w, r, conversation.FailKey("not_found", "err.conv.wrong_node_target"))
		return
	}
	expectedName := strings.TrimSpace(config.EffectiveRoleDisplayName(role, a.requestLocale(r)))
	if strings.TrimSpace(input.ConfirmName) == "" || strings.TrimSpace(input.ConfirmName) != expectedName {
		a.sendRoleError(w, r, conversation.FailKey("invalid_request", "err.role.delete_confirm_mismatch"))
		return
	}
	if err := a.DeleteRole(r.Context(), roleID, input.ExpectedRevision); err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, map[string]any{"deleted": true, "role_id": roleID})
}

func (a *App) handleRoleWorkspacePermission(w http.ResponseWriter, r *http.Request, roleID string) {
	var input struct {
		Enabled       *bool  `json:"enabled,omitempty"`
		Revision      string `json:"expected_revision,omitempty"`
		ExecutionMode string `json:"execution_mode,omitempty"`
		RemoveRuleID  string `json:"remove_rule_id,omitempty"`
	}
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	if a.chatRuntime == nil {
		a.sendRoleError(w, r, conversation.FailKey("unsupported", "err.workspace.unsupported"))
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if del, ok := a.getRoleDeleteRecord(roleID); ok && del.State != "" {
		a.sendRoleError(w, r, conversation.FailKey("role_deleted", "err.conv.wrong_node_target"))
		return
	}
	if input.Enabled == nil && (input.ExecutionMode != "" || input.RemoveRuleID != "") {
		st, err := a.chatRuntime.SetRoleWorkspaceTrustPolicy(r.Context(), roleID, input.ExecutionMode, input.RemoveRuleID)
		if err != nil {
			a.sendRoleError(w, r, err)
			return
		}
		view, _ := a.GetRole(r.Context(), roleID, false)
		send(w, http.StatusOK, map[string]any{"workspace_status": st, "role": a.enrichRoleView(view)})
		return
	}
	if input.Enabled == nil {
		a.fail(w, r, http.StatusBadRequest, conversation.FailKey("invalid_request", "err.conv.wire.extra_fields"))
		return
	}
	releaseChat, busyRoles, err := a.Chat.BeginConfigurationWithBusyRoles()
	if err != nil {
		a.sendRoleError(w, r, &RoleBusyError{BusyRoles: busyRoles, Err: err})
		return
	}
	defer releaseChat()
	st, err := a.chatRuntime.SetRoleWorkspacePolicy(r.Context(), roleID, *input.Enabled, input.Revision)
	if err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	if a.Input != nil {
		a.Input.ChatChanged("")
	}
	view, _ := a.GetRole(r.Context(), roleID, false)
	send(w, http.StatusOK, map[string]any{"workspace_status": st, "role": a.enrichRoleView(view)})
}

func (a *App) handleRoleMetadataSyncResolve(w http.ResponseWriter, r *http.Request, roleID string) {
	var input struct {
		Action               string `json:"action"`
		ExpectedRoleRevision string `json:"expected_role_revision"`
		ExpectedSourceHash   string `json:"expected_source_hash"`
		ExpectedSyncRevision string `json:"expected_sync_revision"`
	}
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	var op executor.ReconcileOp
	switch input.Action {
	case "adopt_backend":
		op = executor.ReconcileAdoptBackend
	case "keep_host":
		op = executor.ReconcileKeepHost
	default:
		a.sendRoleError(w, r, conversation.FailKey("invalid_request", "err.conv.wire.extra_fields"))
		return
	}
	rec, view, err := a.ResolveRoleMetadataDrift(r.Context(), executor.ReconcileRequest{
		RoleID:               roleID,
		Op:                   op,
		ExpectedRoleRevision: input.ExpectedRoleRevision,
		ExpectedSourceHash:   input.ExpectedSourceHash,
		ExpectedSyncRevision: input.ExpectedSyncRevision,
	})
	if err != nil {
		a.sendRoleError(w, r, err)
		return
	}
	send(w, http.StatusOK, map[string]any{"metadata_sync": rec, "role": a.enrichRoleView(view)})
}

func (a *App) ResolveRoleMetadataDrift(ctx context.Context, req executor.ReconcileRequest) (executor.RoleSyncRecord, RoleView, error) {
	if a.roleSync == nil {
		return executor.RoleSyncRecord{}, RoleView{}, conversation.FailKey("unsupported", "err.conv.capability_unsupported")
	}
	rec, err := a.roleSync.ReconcileRoleMetadata(ctx, req)
	if err != nil {
		return rec, RoleView{}, err
	}
	if a.chatRuntime != nil {
		_ = a.chatRuntime.SyncRolePrompts()
	}
	if req.Op == executor.ReconcileAdoptBackend {
		a.requestPeerSync()
	}
	if a.Input != nil {
		a.Input.ChatChanged("")
	}
	view, vErr := a.GetRole(ctx, req.RoleID, false)
	if vErr != nil {
		return rec, RoleView{}, vErr
	}
	return rec, view, nil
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
