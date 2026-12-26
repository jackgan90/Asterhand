package app

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func workspacePublicError(err error) error {
	if err == nil {
		return nil
	}
	return &automation.Error{Code: workspace.Code(err), Message: "Workspace operation failed", MessageKey: "err.workspace.operation", Args: map[string]string{"code": workspace.Code(err)}}
}

func (a *App) workspaceByID(id string) (*workspace.Service, string, error) {
	if id == "" {
		return nil, "", automation.Fail("workspace_required", "An exact workspace_id is required")
	}
	c := a.Config.Get()
	for _, r := range c.Roles {
		if executor.CurrentRoleWorkspaceID(c.NodeID, r.ID) == id {
			files, err := a.Chat.WorkspaceForRole(r.ID)
			if err != nil {
				return nil, "", chatError(err)
			}
			if files.ID() != id {
				return nil, "", automation.Fail("wrong_workspace", "Workspace identity changed")
			}
			return files, r.ID, nil
		}
	}
	// Fallback for single-workspace test fakes whose ID is custom.
	files, err := a.Chat.Workspace()
	if err != nil {
		return nil, "", chatError(err)
	}
	if files.ID() == id {
		return files, config.DefaultRoleID, nil
	}
	return nil, "", automation.Fail("wrong_workspace", "Workspace identity changed")
}

func (a *App) publicWorkspace(p automation.Principal, id string, requireEnabled bool) (*workspace.Service, error) {
	files, _, err := a.publicWorkspaceForRole(p, "", id, requireEnabled, requireEnabled)
	return files, err
}

func (a *App) publicWorkspaceForRole(p automation.Principal, roleID, id string, requireWorkspaceID, requireEnabled bool) (*workspace.Service, string, error) {
	if requireWorkspaceID && id == "" {
		return nil, "", automation.Fail("workspace_required", "An exact workspace_id is required")
	}
	var files *workspace.Service
	var resolvedRole string
	var err error
	if roleID != "" {
		if !wire.ValidRoleID(roleID) {
			return nil, "", automation.Fail("invalid_parameters", "Invalid role_id")
		}
		files, err = a.Chat.WorkspaceForRole(roleID)
		if err != nil {
			return nil, "", chatError(err)
		}
		if id != "" && files.ID() != id {
			return nil, "", automation.Fail("wrong_workspace", "Workspace identity changed")
		}
		resolvedRole = roleID
	} else if id != "" {
		files, resolvedRole, err = a.workspaceByID(id)
		if err != nil {
			return nil, "", err
		}
	} else {
		files, err = a.Chat.Workspace()
		if err != nil {
			return nil, "", chatError(err)
		}
		resolvedRole = config.DefaultRoleID
	}
	if err = p.Require("workspaces", files.ID()); err != nil {
		return nil, "", err
	}
	if requireEnabled && !files.Status().Authorized {
		return nil, "", automation.Fail("not_authorized", "Workspace tools have not been enabled by the user")
	}
	return files, resolvedRole, nil
}

func (a *App) publicWorkspaceReadOnly(p automation.Principal, id string) (*workspace.Service, bool, error) {
	files, resolvedRole, err := a.publicWorkspaceForRole(p, "", id, true, false)
	if err != nil {
		return nil, false, err
	}
	if files.Status().Authorized {
		return files, false, nil
	}
	if role, ok := a.Config.Get().Role(resolvedRole); ok && role.Archived {
		return files, true, nil
	}
	return nil, false, automation.Fail("not_authorized", "Workspace tools have not been enabled by the user")
}

func workspaceOutcome(op workspace.Operation, err error) (automation.Outcome, error) {
	return automation.Outcome{Data: op, Summary: map[string]string{"activity_id": op.ID, "state": op.State}, Accepted: op.ID != "", Unknown: op.State == "unknown" || op.State == "started"}, workspacePublicError(err)
}

func (a *App) registerAutomationWorkspace(r *automation.Registry) {
	statusSchema := automation.Schema[workspace.Status]()
	pageSchema := automation.Schema[workspace.Page]()
	opSchema := automation.Schema[workspace.Operation]()
	for _, spec := range []struct {
		name, scope string
	}{
		{"workspaces_get", automation.ScopeWorkspaces},
		{"conversations_capabilities", automation.ScopeConversations},
	} {
		automation.Register(r, automation.Definition{Name: spec.name, Description: "Read supported, authorized and ready workspace capabilities without starting the model", Role: "read", ScopeFamily: spec.scope, DataSchema: statusSchema}, nil, nil,
			func(ctx context.Context, call automation.Call, v automation.WorkspaceInput) (automation.Outcome, error) {
				files, _, err := a.publicWorkspaceForRole(call.Principal, v.Role, v.Workspace, false, false)
				if err != nil {
					return automation.Outcome{}, err
				}
				return automation.Outcome{Data: files.Status()}, nil
			})
	}
	automation.Register(r, automation.Definition{Name: "workspace_files_list", Description: "List one bounded page of workspace-relative entries", Role: "read", ScopeFamily: automation.ScopeWorkspaces, DataSchema: pageSchema}, nil, nil,
		func(ctx context.Context, call automation.Call, v automation.WorkspaceList) (automation.Outcome, error) {
			files, archivedRead, err := a.publicWorkspaceReadOnly(call.Principal, v.Workspace)
			if err != nil {
				return automation.Outcome{}, err
			}
			var page workspace.Page
			if archivedRead {
				page, err = files.SearchArchivedContext(ctx, v.Path, "", v.Cursor, false, false)
			} else {
				page, err = files.SearchContext(ctx, v.Path, "", v.Cursor, false, false)
			}
			return automation.Outcome{Data: page}, workspacePublicError(err)
		})
	automation.Register(r, automation.Definition{Name: "workspace_files_search", Description: "Find files by literal filename or content with bounded scanning and pagination", Role: "read", ScopeFamily: automation.ScopeWorkspaces, DataSchema: pageSchema}, nil, nil,
		func(ctx context.Context, call automation.Call, v automation.WorkspaceSearch) (automation.Outcome, error) {
			files, archivedRead, err := a.publicWorkspaceReadOnly(call.Principal, v.Workspace)
			if err != nil {
				return automation.Outcome{}, err
			}
			var page workspace.Page
			if archivedRead {
				page, err = files.SearchArchivedContext(ctx, v.Path, v.Query, v.Cursor, v.Content, true)
			} else {
				page, err = files.SearchContext(ctx, v.Path, v.Query, v.Cursor, v.Content, true)
			}
			return automation.Outcome{Data: page}, workspacePublicError(err)
		})
	automation.Register(r, automation.Definition{Name: "workspace_files_read", Description: "Read a bounded base64 fragment, checking the expected file revision", Role: "read", ScopeFamily: automation.ScopeWorkspaces, DataSchema: automation.Schema[workspace.Fragment]()}, nil, nil,
		func(ctx context.Context, call automation.Call, v automation.WorkspaceRead) (automation.Outcome, error) {
			files, archivedRead, err := a.publicWorkspaceReadOnly(call.Principal, v.Workspace)
			if err != nil {
				return automation.Outcome{}, err
			}
			var data workspace.Fragment
			if archivedRead {
				data, err = files.ReadArchivedContext(ctx, v.Path, v.Revision, v.Offset)
			} else {
				data, err = files.ReadContext(ctx, v.Path, v.Revision, v.Offset)
			}
			return automation.Outcome{Data: data}, workspacePublicError(err)
		})
	automation.Register(r, automation.Definition{Name: "workspace_files_mutate", Description: "Create, replace, move or remove workspace text files with expected revisions and recoverable versions; a batch may partially complete", Role: "edit", Write: true, Batch: true, ScopeFamily: automation.ScopeWorkspaces, DataSchema: opSchema, Reconciler: a.reconcileWorkspaceOp}, func(v automation.WorkspaceMutate) string { return v.Workspace }, nil,
		func(ctx context.Context, call automation.Call, v automation.WorkspaceMutate) (automation.Outcome, error) {
			files, roleID, err := a.publicWorkspaceForRole(call.Principal, "", v.Workspace, true, true)
			if err != nil {
				return automation.Outcome{}, err
			}
			if err = call.Check(); err != nil {
				return automation.Outcome{}, err
			}
			op, err := files.Mutate(call.Identity.NativeID(), workspace.Scope{Policy: v.Policy}, v.Mutations)
			if err == nil {
				a.scheduleRoleMetadataSync(roleID, false)
			}
			return workspaceOutcome(op, err)
		})
	a.registerAutomationWorkspaceVersions(r, opSchema)
	a.registerAutomationActivities(r)
}

func (a *App) registerAutomationWorkspaceVersions(r *automation.Registry, opSchema map[string]any) {
	automation.Register(r, automation.Definition{Name: "workspace_versions_list", Description: "Read saved before-images and actual outcomes for a workspace file", Role: "read", ScopeFamily: automation.ScopeWorkspaces, DataSchema: resultObject("", "", "next", map[string]any{"items": arrayOf(opSchema)})}, nil, nil,
		func(ctx context.Context, call automation.Call, v automation.WorkspaceVersions) (automation.Outcome, error) {
			files, _, err := a.publicWorkspaceReadOnly(call.Principal, v.Workspace)
			if err != nil {
				return automation.Outcome{}, err
			}
			items, next, err := files.Versions(v.Path, v.After)
			return automation.Outcome{Data: map[string]any{"items": items, "next": next}}, workspacePublicError(err)
		})
	automation.Register(r, automation.Definition{Name: "workspace_versions_restore", Description: "Restore a saved before-image after checking the current revision; records a new recoverable change", Role: "edit", Write: true, Batch: true, ScopeFamily: automation.ScopeWorkspaces, DataSchema: opSchema, Reconciler: a.reconcileWorkspaceOp}, func(v automation.WorkspaceRestore) string { return v.Workspace }, nil,
		func(ctx context.Context, call automation.Call, v automation.WorkspaceRestore) (automation.Outcome, error) {
			files, roleID, err := a.publicWorkspaceForRole(call.Principal, "", v.Workspace, true, true)
			if err != nil {
				return automation.Outcome{}, err
			}
			if err = call.Check(); err != nil {
				return automation.Outcome{}, err
			}
			op, err := files.Restore(call.Identity.NativeID(), workspace.Scope{Policy: v.Policy}, v.Version, v.Path, v.Revision)
			if err == nil {
				a.scheduleRoleMetadataSync(roleID, false)
			}
			return workspaceOutcome(op, err)
		})
}
