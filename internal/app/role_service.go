package app

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

// RoleView is the public sanitized projection of a role shared by Web Settings,
// desktop views, and CLI/MCP automation.
type RoleView struct {
	ID              string                   `json:"role_id"`
	WorkspaceID     string                   `json:"workspace_id,omitempty"`
	Name            string                   `json:"name"`
	NameDefault     bool                     `json:"name_default"`
	Description     string                   `json:"description,omitempty"`
	Persona         string                   `json:"persona,omitempty"`
	ModelOverride   string                   `json:"model_override,omitempty"`
	EffectiveModel  string                   `json:"effective_model"`
	Default         bool                     `json:"default,omitempty"`
	Archived        bool                     `json:"archived"`
	Revision        string                   `json:"revision"`
	Tools           config.RoleToolPolicy    `json:"tools"`
	EffectiveTools  bool                     `json:"effective_tools_enabled"`
	MetadataSync    *executor.RoleSyncRecord `json:"metadata_sync,omitempty"`
	CreatedAt       string                   `json:"created_at,omitempty"`
	UpdatedAt       string                   `json:"updated_at,omitempty"`
}

type CreateRoleInput struct {
	Name           string
	Description    string
	Persona        string
	ModelOverride  string
	ToolsEnabled   *bool // nil -> true for human Web, always forced false for automation
	FromAutomation bool
}

type PatchRoleInput struct {
	RoleID           string
	ExpectedRevision string
	Name             *string
	Description      *string
	Persona          *string
	ModelOverride    *string
	FromAutomation   bool
	HasExecuteGrant  bool
}

type RoleBusyError struct {
	BusyRoles []string
	Err       error
}

func (e *RoleBusyError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return "busy"
}

func (e *RoleBusyError) Unwrap() error { return e.Err }

// LookupRoleState resolves authoritative role lifecycle state (including
// durable delete/tombstone records) for conversation.Service.
func (a *App) LookupRoleState(roleID string) conversation.RoleState {
	if roleID == "" {
		return conversation.RoleState{}
	}
	if rec, ok := a.getRoleDeleteRecord(roleID); ok {
		if rec.State == RoleDeleteDeleted {
			return conversation.RoleState{Deleted: true}
		}
		return conversation.RoleState{Exists: true, Archived: true, Deleting: true}
	}
	role, ok := a.Config.Get().Role(roleID)
	if !ok {
		return conversation.RoleState{}
	}
	return conversation.RoleState{
		Exists:   true,
		Archived: role.Archived,
		Revision: role.Revision,
	}
}

func (a *App) projectRoleView(c config.Config, role config.RoleConfig, includeSync bool) RoleView {
	locale := i18n.Effective()
	view := RoleView{
		ID:             role.ID,
		WorkspaceID:    executor.CurrentRoleWorkspaceID(c.NodeID, role.ID),
		Name:           config.EffectiveRoleDisplayName(role, locale),
		NameDefault:    role.NameDefault,
		Description:    role.Description,
		Persona:        role.Persona,
		ModelOverride:  role.ModelOverride,
		EffectiveModel: c.EffectiveModel(role.ID),
		Default:        role.ID == config.DefaultRoleID,
		Archived:       role.Archived,
		Revision:       role.Revision,
		Tools:          role.Tools,
		EffectiveTools: role.EffectiveToolsEnabled(),
		CreatedAt:      role.CreatedAt,
		UpdatedAt:      role.UpdatedAt,
	}
	if includeSync && a.roleSync != nil {
		if rec, ok := a.roleSync.GetSyncRecord(role.ID); ok {
			copyRec := rec
			view.MetadataSync = &copyRec
		}
	}
	return view
}

// ListRoles returns all configured roles (optionally including archived ones).
func (a *App) ListRoles(includeArchived bool) []RoleView {
	c := a.Config.Get()
	out := make([]RoleView, 0, len(c.Roles))
	for _, r := range c.Roles {
		if !includeArchived && r.Archived {
			continue
		}
		if del, ok := a.getRoleDeleteRecord(r.ID); ok && del.State == RoleDeleteDeleted {
			continue
		}
		out = append(out, a.projectRoleView(c, r, true))
	}
	return out
}

// GetRole returns a single role projection and optionally performs a lightweight
// read-only metadata drift check (safe for both active and archived roles).
func (a *App) GetRole(ctx context.Context, roleID string, checkMetadata bool) (RoleView, error) {
	if del, ok := a.getRoleDeleteRecord(roleID); ok {
		if del.State == RoleDeleteDeleted {
			return RoleView{}, conversation.FailKey("role_deleted", "err.conv.wrong_node_target")
		}
	}
	c := a.Config.Get()
	role, ok := c.Role(roleID)
	if !ok {
		return RoleView{}, conversation.FailKey("not_found", "err.conv.wrong_node_target")
	}
	if checkMetadata && a.roleSync != nil {
		_, _ = a.roleSync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
			RoleID:   role.ID,
			Op:       executor.ReconcileAuto,
			ReadOnly: true,
		})
	}
	if del, ok := a.getRoleDeleteRecord(roleID); ok && del.State == RoleDeleteDeleted {
		return RoleView{}, conversation.FailKey("role_deleted", "err.conv.wrong_node_target")
	}
	fresh := a.Config.Get()
	role, ok = fresh.Role(roleID)
	if !ok {
		return RoleView{}, conversation.FailKey("not_found", "err.conv.wrong_node_target")
	}
	return a.projectRoleView(fresh, role, true), nil
}

func (a *App) acquireFullL1Barrier(ctx context.Context) (func(), []string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	releaseChat, busyRoles, err := a.Chat.BeginConfigurationWithBusyRoles()
	if err != nil {
		return nil, busyRoles, &RoleBusyError{BusyRoles: busyRoles, Err: err}
	}
	if a.chatRuntime == nil {
		return releaseChat, nil, nil
	}
	releaseRuntime, err := a.chatRuntime.BeginStaticConfig(ctx)
	if err != nil {
		releaseChat()
		return nil, busyRoles, &RoleBusyError{BusyRoles: busyRoles, Err: err}
	}
	return func() {
		releaseRuntime()
		releaseChat()
	}, nil, nil
}

// CreateRole creates a new non-default role under the full-path L1 barrier.
// Automation-originated creation always forces Tools.Enabled = false.
func (a *App) CreateRole(ctx context.Context, in CreateRoleInput) (RoleView, error) {
	name, err := config.ValidateRoleName(in.Name)
	if err != nil {
		return RoleView{}, conversation.FailKey("invalid_request", "err.role.invalid_name")
	}
	desc, err := config.ValidateRoleDescription(in.Description)
	if err != nil {
		return RoleView{}, conversation.FailKey("invalid_request", "err.role.invalid_description")
	}
	persona, err := config.ValidateRolePersona(in.Persona)
	if err != nil {
		return RoleView{}, conversation.FailKey("invalid_request", "err.role.invalid_persona")
	}
	curCfg := a.Config.Get()
	modelOverride, err := config.ValidateRoleModelOverride(curCfg, in.ModelOverride)
	if err != nil {
		return RoleView{}, conversation.FailKey("invalid_request", "err.role.invalid_model_override")
	}

	toolsEnabled := true
	if in.ToolsEnabled != nil {
		toolsEnabled = *in.ToolsEnabled
	}
	if in.FromAutomation {
		// Security boundary: CLI/MCP roles_create ALWAYS creates with tools disabled.
		toolsEnabled = false
	}

	release, _, err := a.acquireFullL1Barrier(ctx)
	if err != nil {
		return RoleView{}, err
	}
	defer release()

	usedIDs := a.collectAllUsedRoleIDs()
	var created config.RoleConfig
	now := model.Now()
	savedCfg, err := a.Config.Update(func(c config.Config) (config.Config, error) {
		active, total := config.CountRoles(c.Roles)
		if active >= config.MaxActiveRoles || total >= config.MaxTotalRoles {
			return config.Config{}, conversation.FailKey("limit_exceeded", "err.role.limit_exceeded")
		}
		if err := config.CheckRoleNameUnique(c.Roles, "", name); err != nil {
			return config.Config{}, conversation.FailKey("conflict", "err.role.name_duplicate")
		}
		if _, err := config.ValidateRoleModelOverride(c, modelOverride); err != nil {
			return config.Config{}, conversation.FailKey("invalid_request", "err.role.invalid_model_override")
		}
		for _, r := range c.Roles {
			usedIDs[r.ID] = true
		}
		roleID := config.NewRoleID(usedIDs)
		created = config.RoleConfig{
			ID:            roleID,
			Name:          name,
			NameDefault:   false,
			Description:   desc,
			Persona:       persona,
			ModelOverride: modelOverride,
			Archived:      false,
			Revision:      model.ID(),
			Tools: config.RoleToolPolicy{
				Enabled:       toolsEnabled,
				Revision:      model.ID(),
				ExecutionMode: config.ExecutionModeStandard,
				TrustRevision: model.ID(),
			},
			CreatedAt: now,
			UpdatedAt: now,
		}
		c.Roles = append(c.Roles, created)
		return c, nil
	})
	if err != nil {
		return RoleView{}, err
	}

	if a.chatRuntime != nil {
		_ = a.chatRuntime.SeedRoleNativeTemplates(created.ID)
		_ = a.chatRuntime.SyncRolePrompts()
	}
	if a.roleSync != nil {
		if _, syncErr := a.roleSync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
			RoleID:      created.ID,
			Op:          executor.ReconcileAuto,
			InitNewRole: true,
		}); syncErr != nil {
			log.Printf("role metadata initial sync for %s deferred: %v", created.ID, syncErr)
		}
	}
	a.requestPeerSync()
	if a.Input != nil {
		a.Input.ChatChanged("")
	}
	return a.projectRoleView(savedCfg, created, true), nil
}

// PatchRole updates an existing role using the strict field allowlist
// (name, description, persona, model_override). Only model_override triggers
// the L1 static configuration barrier; name/description/persona apply hot.
func (a *App) PatchRole(ctx context.Context, in PatchRoleInput) (RoleView, error) {
	if in.RoleID == "" || in.ExpectedRevision == "" {
		return RoleView{}, conversation.FailKey("invalid_request", "err.conv.wire.invalid_ids")
	}
	if del, ok := a.getRoleDeleteRecord(in.RoleID); ok {
		if del.State == RoleDeleteDeleted || del.State != "" {
			return RoleView{}, conversation.FailKey("role_deleted", "err.conv.wrong_node_target")
		}
	}

	var validatedName string
	var nameProvided bool
	if in.Name != nil {
		var err error
		validatedName, err = config.ValidateRoleName(*in.Name)
		if err != nil {
			return RoleView{}, conversation.FailKey("invalid_request", "err.role.invalid_name")
		}
		nameProvided = true
	}
	var validatedDesc string
	if in.Description != nil {
		var err error
		validatedDesc, err = config.ValidateRoleDescription(*in.Description)
		if err != nil {
			return RoleView{}, conversation.FailKey("invalid_request", "err.role.invalid_description")
		}
	}
	var validatedPersona string
	if in.Persona != nil {
		var err error
		validatedPersona, err = config.ValidateRolePersona(*in.Persona)
		if err != nil {
			return RoleView{}, conversation.FailKey("invalid_request", "err.role.invalid_persona")
		}
	}

	// Check whether model_override is actually changing to decide if L1 barrier is required.
	preCfg := a.Config.Get()
	preRole, ok := preCfg.Role(in.RoleID)
	if !ok {
		return RoleView{}, conversation.FailKey("not_found", "err.conv.wrong_node_target")
	}
	if preRole.Archived {
		return RoleView{}, conversation.FailKey("role_archived", "err.conv.role_archived")
	}
	needsL1 := false
	var validatedModel string
	if in.ModelOverride != nil {
		var err error
		validatedModel, err = config.ValidateRoleModelOverride(preCfg, *in.ModelOverride)
		if err != nil {
			return RoleView{}, conversation.FailKey("invalid_request", "err.role.invalid_model_override")
		}
		if validatedModel != preRole.ModelOverride {
			needsL1 = true
		}
	}

	if needsL1 {
		release, _, err := a.acquireFullL1Barrier(ctx)
		if err != nil {
			return RoleView{}, err
		}
		defer release()
	}

	applyPatch := func() (config.Config, config.RoleConfig, bool, error) {
		var updated config.RoleConfig
		var nameChanged bool
		savedCfg, err := a.Config.Update(func(c config.Config) (config.Config, error) {
			idx := -1
			for i := range c.Roles {
				if c.Roles[i].ID == in.RoleID {
					idx = i
					break
				}
			}
			if idx < 0 {
				return config.Config{}, conversation.FailKey("not_found", "err.conv.wrong_node_target")
			}
			cur := c.Roles[idx]
			if cur.Archived {
				return config.Config{}, conversation.FailKey("role_archived", "err.conv.role_archived")
			}
			if cur.Revision != in.ExpectedRevision {
				return config.Config{}, conversation.FailKey("revision_conflict", "err.role.revision_conflict")
			}
			// Re-check latest Tools.Enabled inside Config.Manager.Update lock (anti-escalation!).
			if in.FromAutomation && cur.Tools.Enabled && !in.HasExecuteGrant && (in.Persona != nil || in.ModelOverride != nil) {
				return config.Config{}, conversation.FailKey("forbidden", "err.role.execute_grant_required")
			}
			changed := false
			if nameProvided {
				if err := config.CheckRoleNameUnique(c.Roles, cur.ID, validatedName); err != nil {
					return config.Config{}, conversation.FailKey("conflict", "err.role.name_duplicate")
				}
				if cur.Name != validatedName || cur.NameDefault {
					nameChanged = true
					changed = true
				}
				cur.Name = validatedName
				cur.NameDefault = false
			}
			if in.Description != nil && cur.Description != validatedDesc {
				cur.Description = validatedDesc
				changed = true
			}
			if in.Persona != nil && cur.Persona != validatedPersona {
				cur.Persona = validatedPersona
				changed = true
			}
			if in.ModelOverride != nil {
				cleanModel, err := config.ValidateRoleModelOverride(c, *in.ModelOverride)
				if err != nil {
					return config.Config{}, conversation.FailKey("invalid_request", "err.role.invalid_model_override")
				}
				if cleanModel != cur.ModelOverride && !needsL1 {
					return config.Config{}, conversation.FailKey("revision_conflict", "err.role.revision_conflict")
				}
				if cur.ModelOverride != cleanModel {
					cur.ModelOverride = cleanModel
					changed = true
				}
			}
			if !changed {
				updated = cur
				return c, nil
			}
			cur.Revision = model.ID()
			cur.UpdatedAt = model.Now()
			c.Roles[idx] = cur
			updated = cur
			return c, nil
		})
		return savedCfg, updated, nameChanged, err
	}

	var savedCfg config.Config
	var updated config.RoleConfig
	var err error
	if nameProvided && a.roleSync != nil {
		// Serialize live IDENTITY.md drift extraction + config update + host push
		// under the per-role metadata lock (ADR-AST-023 anti-bypass guard).
		savedCfg, updated, err = a.roleSync.RunSerializedRename(ctx, in.RoleID, in.FromAutomation, applyPatch)
	} else {
		savedCfg, updated, _, err = applyPatch()
	}
	if err != nil {
		return RoleView{}, err
	}

	if a.chatRuntime != nil {
		_ = a.chatRuntime.SyncRolePrompts()
	}
	a.requestPeerSync()
	if a.Input != nil {
		a.Input.ChatChanged("")
	}
	return a.projectRoleView(savedCfg, updated, true), nil
}

// SetRoleArchived archives or unarchives a non-default role under the L1 barrier.
// Unarchiving a role with Tools.Enabled=true is rejected for automation callers
// with human_required (re-checked inside Config.Manager.Update lock).
func (a *App) SetRoleArchived(ctx context.Context, roleID string, archived bool, expectedRevision string, fromAutomation bool) (RoleView, error) {
	if roleID == "" || roleID == config.DefaultRoleID {
		return RoleView{}, conversation.FailKey("invalid_request", "err.role.default_protected")
	}
	if expectedRevision == "" {
		return RoleView{}, conversation.FailKey("invalid_request", "err.conv.wire.invalid_ids")
	}
	if _, deleting := a.getRoleDeleteRecord(roleID); deleting {
		return RoleView{}, conversation.FailKey("role_deleted", "err.conv.wrong_node_target")
	}

	release, _, err := a.acquireFullL1Barrier(ctx)
	if err != nil {
		return RoleView{}, err
	}
	defer release()

	var updated config.RoleConfig
	savedCfg, err := a.Config.Update(func(c config.Config) (config.Config, error) {
		idx := -1
		for i := range c.Roles {
			if c.Roles[i].ID == roleID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return config.Config{}, conversation.FailKey("not_found", "err.conv.wrong_node_target")
		}
		cur := c.Roles[idx]
		if cur.Revision != expectedRevision {
			return config.Config{}, conversation.FailKey("revision_conflict", "err.role.revision_conflict")
		}
		if cur.Archived == archived {
			updated = cur
			return c, nil
		}
		if !archived {
			// Re-check latest Tools.Enabled inside lock before allowing automation unarchive.
			if fromAutomation && cur.Tools.Enabled {
				return config.Config{}, conversation.FailKey("human_required", "err.role.unarchive_human_required")
			}
			active, _ := config.CountRoles(c.Roles)
			if active >= config.MaxActiveRoles {
				return config.Config{}, conversation.FailKey("limit_exceeded", "err.role.limit_exceeded")
			}
			if err := config.CheckRoleNameUnique(c.Roles, cur.ID, cur.Name); err != nil {
				return config.Config{}, conversation.FailKey("conflict", "err.role.name_duplicate")
			}
		}
		cur.Archived = archived
		cur.Revision = model.ID()
		cur.UpdatedAt = model.Now()
		c.Roles[idx] = cur
		updated = cur
		return c, nil
	})
	if err != nil {
		return RoleView{}, err
	}

	if archived {
		a.Chat.RevokeRole(roleID)
		if a.chatRuntime != nil {
			if ws := a.chatRuntime.CurrentWorkspaceForRole(roleID); ws != nil {
				_ = ws.Configure(false, updated.Tools.Revision)
			}
		}
		a.clearLastLocalRoleIf(roleID)
	} else {
		if a.chatRuntime != nil {
			if ws := a.chatRuntime.CurrentWorkspaceForRole(roleID); ws != nil {
				_ = ws.Configure(updated.EffectiveToolsEnabled(), updated.Tools.Revision)
			}
		}
		if a.roleSync != nil {
			_, _ = a.roleSync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
				RoleID:   roleID,
				Op:       executor.ReconcileAuto,
				ReadOnly: true,
			})
		}
	}
	if a.chatRuntime != nil {
		_ = a.chatRuntime.SyncRolePrompts()
	}
	a.requestPeerSync()
	if a.Input != nil {
		a.Input.ChatChanged("")
	}
	return a.projectRoleView(savedCfg, updated, true), nil
}

// LastLocalRoleID returns the persisted quick-input last selected local active
// role ID, falling back to "default" if unset, archived, or deleted.
func (a *App) LastLocalRoleID() string {
	var pref struct {
		RoleID string `json:"role_id"`
	}
	if err := a.Store.Get("ui-pref", "last_local_role_id", &pref); err == nil && pref.RoleID != "" {
		if role, ok := a.Config.Get().Role(pref.RoleID); ok && !role.Archived {
			if _, del := a.getRoleDeleteRecord(pref.RoleID); !del {
				return pref.RoleID
			}
		}
	}
	return config.DefaultRoleID
}

// SetLastLocalRoleID persists the user's last selected local active role in SQLite ui-pref.
func (a *App) SetLastLocalRoleID(roleID string) error {
	roleID = strings.TrimSpace(roleID)
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	role, ok := a.Config.Get().Role(roleID)
	if !ok || role.Archived {
		return conversation.FailKey("invalid_target", "err.conv.wire.invalid_target")
	}
	return a.Store.Put("ui-pref", "last_local_role_id", map[string]string{"role_id": roleID})
}

func (a *App) clearLastLocalRoleIf(roleID string) {
	var pref struct {
		RoleID string `json:"role_id"`
	}
	if err := a.Store.Get("ui-pref", "last_local_role_id", &pref); err == nil && pref.RoleID == roleID {
		_ = a.Store.Put("ui-pref", "last_local_role_id", map[string]string{"role_id": config.DefaultRoleID})
	}
}

func (a *App) collectAllUsedRoleIDs() map[string]bool {
	used := map[string]bool{config.DefaultRoleID: true}
	for _, r := range a.Config.Get().Roles {
		used[r.ID] = true
	}
	var dels []RoleDeleteRecord
	if err := a.Store.List("role-delete", &dels); err == nil {
		for _, d := range dels {
			if d.RoleID != "" {
				used[d.RoleID] = true
			}
		}
	}
	return used
}

func (a *App) getRoleDeleteRecord(roleID string) (RoleDeleteRecord, bool) {
	if a.Store == nil || roleID == "" {
		return RoleDeleteRecord{}, false
	}
	var rec RoleDeleteRecord
	if err := a.Store.Get("role-delete", roleID, &rec); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return RoleDeleteRecord{}, false
		}
		return RoleDeleteRecord{}, false
	}
	return rec, rec.State != ""
}

// scheduleRoleMetadataSync runs asynchronous ADR-AST-023 reconciliation for one
// role (used after turn settlement, workspace mutation/restore, and idle flush).
func (a *App) scheduleRoleMetadataSync(roleID string, readOnly bool) {
	if a == nil || a.roleSync == nil {
		return
	}
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	a.mu.Lock()
	if a.stopping {
		a.mu.Unlock()
		return
	}
	baseCtx := a.ctx
	a.mu.Unlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		ctx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
		defer cancel()
		role, ok := a.Config.Get().Role(roleID)
		if !ok {
			return
		}
		prevRec, hadPrev := a.roleSync.GetSyncRecord(roleID)
		rec, err := a.roleSync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
			RoleID:   roleID,
			Op:       executor.ReconcileAuto,
			ReadOnly: readOnly || role.Archived,
		})
		if err == nil && a.Input != nil && (!hadPrev || prevRec.Status != rec.Status || prevRec.SyncRevision != rec.SyncRevision) {
			a.Input.ChatChanged("")
		}
	}()
}

// reconcileAllRolesOnStartup recovers deferred PendingWrite updates and detects
// offline IDENTITY.md edits across all roles before the node starts serving.
func (a *App) reconcileAllRolesOnStartup(ctx context.Context) {
	if a == nil || a.roleSync == nil {
		return
	}
	roles := a.Config.Get().Roles
	for _, role := range roles {
		if ctx.Err() != nil {
			return
		}
		rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = a.roleSync.ReconcileRoleMetadata(rCtx, executor.ReconcileRequest{
			RoleID:   role.ID,
			Op:       executor.ReconcileAuto,
			ReadOnly: role.Archived,
		})
		cancel()
	}
}

// refreshSingleLocalRoleSyncReadOnly performs a lightweight read-only check on
// one active local role (used by local peer_hello when switching roles without
// scanning every role workspace on disk).
func (a *App) refreshSingleLocalRoleSyncReadOnly(ctx context.Context, roleID string) {
	if a == nil || a.roleSync == nil {
		return
	}
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	role, ok := a.Config.Get().Role(roleID)
	if !ok || role.Archived {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, _ = a.roleSync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
		RoleID:   role.ID,
		Op:       executor.ReconcileAuto,
		ReadOnly: true,
	})
}

// refreshLocalRoleSyncReadOnly performs a lightweight read-only check on active
// local roles when Quick-Input opens or refreshes local chat so external or
// runtime IDENTITY.md edits surface immediately.
func (a *App) refreshLocalRoleSyncReadOnly(ctx context.Context) {
	if a == nil || a.roleSync == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, role := range a.Config.Get().Roles {
		if role.Archived || ctx.Err() != nil {
			continue
		}
		_, _ = a.roleSync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
			RoleID:   role.ID,
			Op:       executor.ReconcileAuto,
			ReadOnly: true,
		})
	}
}
