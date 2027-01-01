package app

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/roles"
	"github.com/jackgan90/Asterhand/internal/store"
)

const (
	RoleDeleteDeleting          = roles.DeleteStateDeleting
	RoleDeleteNativeDataRemoved = roles.DeleteStateNativeDataRemoved
	RoleDeleteHostDataRemoved   = roles.DeleteStateHostDataRemoved
	RoleDeleteDeleted           = roles.DeleteStateDeleted
)

type (
	RoleView         = roles.View
	CreateRoleInput  = roles.CreateInput
	PatchRoleInput   = roles.PatchInput
	RoleBusyError    = roles.BusyError
	RoleDeleteRecord = roles.DeleteRecord
)

type chatRoleAdapter struct {
	app *App
}

func (c chatRoleAdapter) BeginConfigurationWithBusyRoles() (func(), []string, error) {
	return c.app.Chat.BeginConfigurationWithBusyRoles()
}

func (c chatRoleAdapter) RevokeRole(roleID string) {
	c.app.Chat.RevokeRole(roleID)
}

func (c chatRoleAdapter) PurgeRoleDrafts(roleID string) {
	c.app.Chat.PurgeRoleDrafts(roleID)
}

func (c chatRoleAdapter) DeleteMediaGCItem(kind, pathKey, objectHash string, canDeleteObject func(string) (bool, error)) error {
	return c.app.Chat.DeleteMediaGCItem(kind, pathKey, objectHash, canDeleteObject)
}

type runtimeRoleAdapter struct {
	app *App
}

func (r runtimeRoleAdapter) BeginStaticConfig(ctx context.Context) (func(), error) {
	if r.app.chatRuntime == nil {
		return func() {}, nil
	}
	return r.app.chatRuntime.BeginStaticConfig(ctx)
}

func (r runtimeRoleAdapter) SeedRoleNativeTemplates(roleID string) error {
	if r.app.chatRuntime == nil {
		return nil
	}
	return r.app.chatRuntime.SeedRoleNativeTemplates(roleID)
}

func (r runtimeRoleAdapter) SyncRolePrompts() error {
	if r.app.chatRuntime == nil {
		return nil
	}
	return r.app.chatRuntime.SyncRolePrompts()
}

func (r runtimeRoleAdapter) ConfigureRoleWorkspace(roleID string, enabled bool, revision string) {
	if r.app.chatRuntime == nil {
		return
	}
	if ws := r.app.chatRuntime.CurrentWorkspaceForRole(roleID); ws != nil {
		_ = ws.Configure(enabled, revision)
	}
}

func (r runtimeRoleAdapter) ForgetRoleWorkspace(roleID string) {
	if r.app.chatRuntime != nil {
		r.app.chatRuntime.ForgetRoleWorkspace(roleID)
	}
}

func (r runtimeRoleAdapter) PurgeNativeData(roleID string) error {
	return executor.PurgeRoleNativeData(executor.RuntimeRootDir(r.app.Config.Home), roleID)
}

func (a *App) initRolesService() {
	roleSync := executor.NewRoleMetadataCoordinator(
		a.Config,
		a.Store,
		executor.NewOpenClawMetadataAdapter(a.chatRuntime),
		func(roleID string) bool {
			return a.Chat != nil && a.Chat.RoleBusy(roleID)
		},
		func(string) {
			if a.chatRuntime != nil {
				_ = a.chatRuntime.SyncRolePrompts()
			}
			a.notifyRefresh("roles")
			a.requestPeerSync()
			if a.Input != nil {
				a.Input.ChatChanged("")
			}
		},
	)
	a.Roles = roles.NewService(roles.Dependencies{
		Config:  a.Config,
		Store:   a.Store,
		Chat:    chatRoleAdapter{app: a},
		Runtime: runtimeRoleAdapter{app: a},
		Sync:    roleSync,
		Hooks: roles.Hooks{
			StartBackground: a.shutdown.TryGo,
			OnPeerSync:      a.requestPeerSync,
			OnChatChanged: func() {
				a.notifyRefresh("roles")
				if a.Input != nil {
					a.Input.ChatChanged("")
				}
			},
			DrainInternalRefs: a.drainRoleInternalRefs,
		},
	})
}

func (a *App) LookupRoleState(roleID string) conversation.RoleState {
	return a.Roles.LookupState(roleID)
}

func (a *App) ListRoles(includeArchived bool) []RoleView {
	return a.Roles.List(includeArchived)
}

func (a *App) GetRole(ctx context.Context, roleID string, checkMetadata bool) (RoleView, error) {
	return a.Roles.Get(ctx, roleID, checkMetadata)
}

func (a *App) acquireFullL1Barrier(ctx context.Context) (func(), []string, error) {
	return a.Roles.AcquireFullL1Barrier(ctx)
}

func (a *App) CreateRole(ctx context.Context, in CreateRoleInput) (RoleView, error) {
	return a.Roles.Create(ctx, in)
}

func (a *App) PatchRole(ctx context.Context, in PatchRoleInput) (RoleView, error) {
	return a.Roles.Patch(ctx, in)
}

func (a *App) SetRoleArchived(ctx context.Context, roleID string, archived bool, expectedRevision string, fromAutomation bool) (RoleView, error) {
	return a.Roles.SetArchived(ctx, roleID, archived, expectedRevision, fromAutomation)
}

func (a *App) DeleteRole(ctx context.Context, roleID, expectedRevision string) error {
	return a.Roles.Delete(ctx, roleID, expectedRevision)
}

func (a *App) DrainMediaGC() error {
	return a.Roles.DrainMediaGC()
}

func (a *App) ResumePendingRoleDeletes(ctx context.Context) {
	a.Roles.ResumePendingDeletes(ctx)
}

func (a *App) LastLocalRoleID() string {
	return a.Roles.LastLocalRoleID()
}

func (a *App) SetLastLocalRoleID(roleID string) error {
	return a.Roles.SetLastLocalRoleID(roleID)
}

func (a *App) getRoleDeleteRecord(roleID string) (RoleDeleteRecord, bool) {
	return a.Roles.GetDeleteRecord(roleID)
}

func (a *App) ResolveRoleMetadataDrift(ctx context.Context, req executor.ReconcileRequest) (executor.RoleSyncRecord, RoleView, error) {
	return a.Roles.ResolveMetadataDrift(ctx, req)
}

func (a *App) scheduleRoleMetadataSync(roleID string, readOnly bool) {
	a.Roles.ScheduleMetadataSync(roleID, readOnly)
}

func (a *App) reconcileAllRolesOnStartup(ctx context.Context) {
	a.Roles.ReconcileAllOnStartup(ctx)
}

func (a *App) refreshSingleLocalRoleSyncReadOnly(ctx context.Context, roleID string) {
	a.Roles.RefreshSingleLocalSyncReadOnly(ctx, roleID)
}

func (a *App) refreshLocalRoleSyncReadOnly(ctx context.Context) {
	a.Roles.RefreshLocalSyncReadOnly(ctx)
}

// drainRoleInternalRefs cleans up background chat-watch and outbound/inbound
// chat-reply bookmarks referencing roleID before purging host rows so no
// background loop deadlocks or orphans pointers.
func (a *App) drainRoleInternalRefs(roleID string) {
	var watches []chatWork
	if err := a.Store.List(store.BucketChatWatch, &watches); err == nil {
		for _, w := range watches {
			if w.RoleID == roleID && w.ID != "" {
				_ = a.Store.Delete(store.BucketChatWatch, w.ID)
			}
		}
	}
	var replies []replyBookmark
	if err := a.Store.List(store.BucketChatReply, &replies); err == nil {
		for _, rep := range replies {
			if rep.ID == "" {
				continue
			}
			if rep.SourceRoleID == roleID {
				_ = a.Store.Delete(store.BucketChatReply, rep.ID)
				continue
			}
			// If a same-node delegation targets the role being permanently deleted,
			// terminate the caller's reply bookmark with a clear notice so it never
			// stalls polling a deleted role.
			if rep.TransportKind == "local" && rep.destRole() == roleID {
				nodeName := a.Config.Get().Name
				if nodeName == "" {
					nodeName = rep.destNodeName()
				}
				roleName := a.localRoleDisplayName(roleID)
				if roleName == "" {
					roleName = rep.DestinationRoleName
				}
				header := formatRoleNodeHeader(roleName, roleID, nodeName)
				msg := header + "\n" + i18n.T(i18n.Effective(), "chat.peer.cancelled")
				item := conversation.ResultMessage{
					ID:           model.Hash([]string{rep.ID, "role-deleted"})[:32],
					Conversation: rep.Conversation,
					Turn:         rep.Turn,
					Kind:         "peer",
					Text:         msg,
				}
				if a.Chat.CommitPeerReply(rep.Conversation, rep.ID, nil, []conversation.ResultMessage{item}) != nil {
					_ = a.Store.Delete(store.BucketChatReply, rep.ID)
				}
			}
		}
	}
}
