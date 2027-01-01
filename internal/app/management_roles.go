package app

import (
	"context"
	"encoding/json"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

func (a *App) managementRoles(ctx context.Context, action string, raw json.RawMessage) (any, error) {
	var roleID string
	if action != "list" && action != "create" {
		var body map[string]json.RawMessage
		if json.Unmarshal(raw, &body) != nil || json.Unmarshal(body["role_id"], &roleID) != nil || !wire.ValidRoleID(roleID) {
			return nil, i18n.Err("err.conv.wire.invalid_target")
		}
		delete(body, "role_id")
		raw = compactResult(body)
	}
	switch action {
	case "list":
		var in struct {
			IncludeArchived bool `json:"include_archived"`
		}
		if err := decodeManagement(raw, &in); err != nil {
			return nil, err
		}
		return a.rolesSnapshot(in.IncludeArchived), nil
	case "get":
		var in struct {
			CheckSync bool `json:"check_sync"`
		}
		if err := decodeManagement(raw, &in); err != nil {
			return nil, err
		}
		view, err := a.GetRole(ctx, roleID, in.CheckSync)
		if err != nil {
			return nil, err
		}
		return a.enrichRoleView(view), nil
	case "create":
		var input humanRolesCreateInput
		if err := decodeManagement(raw, &input); err != nil {
			return nil, err
		}
		return a.humanRolesCreate(ctx, input)
	case "patch":
		var input humanRolesPatchInput
		if err := decodeManagement(raw, &input); err != nil {
			return nil, err
		}
		return a.humanRolesPatch(ctx, roleID, input)
	case "archive", "unarchive":
		var input humanRolesArchiveInput
		if err := decodeManagement(raw, &input); err != nil {
			return nil, err
		}
		return a.humanRolesArchive(ctx, roleID, action == "archive", input)
	case "delete":
		var input humanRolesDeleteInput
		if err := decodeManagement(raw, &input); err != nil {
			return nil, err
		}
		return a.humanRolesDelete(ctx, roleID, a.requestLocale(nil), input)
	case "workspace_permission":
		var input humanRoleWorkspacePermissionInput
		if err := decodeManagement(raw, &input); err != nil {
			return nil, err
		}
		return a.humanRoleWorkspacePermission(ctx, roleID, input)
	case "metadata_sync_resolve":
		var input humanRoleMetadataSyncResolveInput
		if err := decodeManagement(raw, &input); err != nil {
			return nil, err
		}
		return a.humanRoleMetadataSyncResolve(ctx, roleID, input)
	}
	return nil, i18n.Err("err.management.protocol")
}
