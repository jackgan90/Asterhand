// Package roles owns the single-node multi-role domain lifecycle, metadata
// reconciliation coordination, quick-input default role preference, and
// recoverable hard-deletion state machine. It depends only on domain contracts
// and never on UI, Web, desktop host, or top-level automation layers.
package roles

import (
	"context"
	"log"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

// View is the public sanitized projection of a role shared by Web Settings,
// desktop views, and CLI/MCP automation.
type View struct {
	ID             string                   `json:"role_id"`
	WorkspaceID    string                   `json:"workspace_id,omitempty"`
	Name           string                   `json:"name"`
	NameDefault    bool                     `json:"name_default"`
	Description    string                   `json:"description,omitempty"`
	Persona        string                   `json:"persona,omitempty"`
	ModelOverride  string                   `json:"model_override,omitempty"`
	EffectiveModel string                   `json:"effective_model"`
	Default        bool                     `json:"default,omitempty"`
	Archived       bool                     `json:"archived"`
	Revision       string                   `json:"revision"`
	Tools          config.RoleToolPolicy    `json:"tools"`
	EffectiveTools bool                     `json:"effective_tools_enabled"`
	MetadataSync   *executor.RoleSyncRecord `json:"metadata_sync,omitempty"`
	CreatedAt      string                   `json:"created_at,omitempty"`
	UpdatedAt      string                   `json:"updated_at,omitempty"`
}

type CreateInput struct {
	Name           string
	Description    string
	Persona        string
	ModelOverride  string
	ToolsEnabled   *bool // nil -> true for human Web, always forced false for automation
	FromAutomation bool
}

type PatchInput struct {
	RoleID           string
	ExpectedRevision string
	Name             *string
	Description      *string
	Persona          *string
	ModelOverride    *string
	FromAutomation   bool
	HasExecuteGrant  bool
}

type BusyError struct {
	BusyRoles []string
	Err       error
}

func (e *BusyError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return "busy"
}

func (e *BusyError) Unwrap() error { return e.Err }

// ChatBackend is the narrow conversation lifecycle dependency required by Service.
type ChatBackend interface {
	BeginConfigurationWithBusyRoles() (func(), []string, error)
	RevokeRole(roleID string)
	PurgeRoleDrafts(roleID string)
	DeleteMediaGCItem(kind, pathKey, objectHash string, canDeleteObject func(string) (bool, error)) error
}

// RuntimeBackend is the narrow runtime workspace/template dependency required by Service.
type RuntimeBackend interface {
	BeginStaticConfig(ctx context.Context) (func(), error)
	SeedRoleNativeTemplates(roleID string) error
	SyncRolePrompts() error
	ConfigureRoleWorkspace(roleID string, enabled bool, revision string)
	ForgetRoleWorkspace(roleID string)
	PurgeNativeData(roleID string) error
}

// MetadataSyncer abstracts host-vs-runtime role metadata drift reconciliation.
type MetadataSyncer interface {
	GetSyncRecord(roleID string) (executor.RoleSyncRecord, bool)
	ReconcileRoleMetadata(ctx context.Context, req executor.ReconcileRequest) (executor.RoleSyncRecord, error)
	RunSerializedRename(ctx context.Context, roleID string, fromAutomation bool, apply func() (config.Config, config.RoleConfig, bool, error)) (config.Config, config.RoleConfig, error)
}

// Hooks connects domain lifecycle transitions to host notifications, background
// task admission, and app-owned watch/reply draining without creating cycles.
type Hooks struct {
	StartBackground   func(fn func(context.Context)) bool
	OnPeerSync        func()
	OnChatChanged     func()
	DrainInternalRefs func(roleID string)
}

// Dependencies collects the narrow collaborators injected into Service.
type Dependencies struct {
	Config  *config.Manager
	Store   *store.Store
	Chat    ChatBackend
	Runtime RuntimeBackend
	Sync    MetadataSyncer
	Hooks   Hooks
}

// Service manages single-node multi-role CRUD, archive/restore, metadata sync
// coordination, quick-input last-role persistence, and recoverable hard delete.
type Service struct {
	cfg     *config.Manager
	store   *store.Store
	chat    ChatBackend
	runtime RuntimeBackend
	sync    MetadataSyncer
	hooks   Hooks
}

func NewService(deps Dependencies) *Service {
	return &Service{
		cfg:     deps.Config,
		store:   deps.Store,
		chat:    deps.Chat,
		runtime: deps.Runtime,
		sync:    deps.Sync,
		hooks:   deps.Hooks,
	}
}

func (s *Service) notifyPeerSync() {
	if s != nil && s.hooks.OnPeerSync != nil {
		s.hooks.OnPeerSync()
	}
}

func (s *Service) notifyChatChanged() {
	if s != nil && s.hooks.OnChatChanged != nil {
		s.hooks.OnChatChanged()
	}
}

// LookupState resolves authoritative role lifecycle state (including durable
// delete/tombstone records) for conversation.Service.
func (s *Service) LookupState(roleID string) conversation.RoleState {
	if s == nil || roleID == "" {
		return conversation.RoleState{}
	}
	if rec, ok := s.GetDeleteRecord(roleID); ok {
		if rec.State == DeleteStateDeleted {
			return conversation.RoleState{Deleted: true}
		}
		return conversation.RoleState{Exists: true, Archived: true, Deleting: true}
	}
	role, ok := s.cfg.Get().Role(roleID)
	if !ok {
		return conversation.RoleState{}
	}
	return conversation.RoleState{
		Exists:   true,
		Archived: role.Archived,
		Revision: role.Revision,
	}
}

func (s *Service) projectView(c config.Config, role config.RoleConfig, includeSync bool) View {
	locale := i18n.Effective()
	view := View{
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
	if includeSync && s.sync != nil {
		if rec, ok := s.sync.GetSyncRecord(role.ID); ok {
			copyRec := rec
			view.MetadataSync = &copyRec
		}
	}
	return view
}

// List returns all configured roles (optionally including archived ones).
func (s *Service) List(includeArchived bool) []View {
	c := s.cfg.Get()
	out := make([]View, 0, len(c.Roles))
	for _, r := range c.Roles {
		if !includeArchived && r.Archived {
			continue
		}
		if del, ok := s.GetDeleteRecord(r.ID); ok && del.State == DeleteStateDeleted {
			continue
		}
		out = append(out, s.projectView(c, r, true))
	}
	return out
}

// Get returns a single role projection and optionally performs a lightweight
// read-only metadata drift check (safe for both active and archived roles).
func (s *Service) Get(ctx context.Context, roleID string, checkMetadata bool) (View, error) {
	if del, ok := s.GetDeleteRecord(roleID); ok && del.State == DeleteStateDeleted {
		return View{}, conversation.FailKey("role_deleted", "err.conv.wrong_node_target")
	}
	c := s.cfg.Get()
	role, ok := c.Role(roleID)
	if !ok {
		return View{}, conversation.FailKey("not_found", "err.conv.wrong_node_target")
	}
	if checkMetadata && s.sync != nil {
		_, _ = s.sync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
			RoleID:   role.ID,
			Op:       executor.ReconcileAuto,
			ReadOnly: true,
		})
	}
	if del, ok := s.GetDeleteRecord(roleID); ok && del.State == DeleteStateDeleted {
		return View{}, conversation.FailKey("role_deleted", "err.conv.wrong_node_target")
	}
	fresh := s.cfg.Get()
	role, ok = fresh.Role(roleID)
	if !ok {
		return View{}, conversation.FailKey("not_found", "err.conv.wrong_node_target")
	}
	return s.projectView(fresh, role, true), nil
}

// AcquireFullL1Barrier serializes static multi-role configuration mutations
// across conversation slots and the runtime Gateway.
func (s *Service) AcquireFullL1Barrier(ctx context.Context) (func(), []string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	releaseChat, busyRoles, err := s.chat.BeginConfigurationWithBusyRoles()
	if err != nil {
		return nil, busyRoles, &BusyError{BusyRoles: busyRoles, Err: err}
	}
	if s.runtime == nil {
		return releaseChat, nil, nil
	}
	releaseRuntime, err := s.runtime.BeginStaticConfig(ctx)
	if err != nil {
		releaseChat()
		return nil, busyRoles, &BusyError{BusyRoles: busyRoles, Err: err}
	}
	return func() {
		releaseRuntime()
		releaseChat()
	}, nil, nil
}

// Create creates a new non-default role under the full-path L1 barrier.
// Automation-originated creation always forces Tools.Enabled = false.
func (s *Service) Create(ctx context.Context, in CreateInput) (View, error) {
	name, err := config.ValidateRoleName(in.Name)
	if err != nil {
		return View{}, conversation.FailKey("invalid_request", "err.role.invalid_name")
	}
	desc, err := config.ValidateRoleDescription(in.Description)
	if err != nil {
		return View{}, conversation.FailKey("invalid_request", "err.role.invalid_description")
	}
	persona, err := config.ValidateRolePersona(in.Persona)
	if err != nil {
		return View{}, conversation.FailKey("invalid_request", "err.role.invalid_persona")
	}
	modelOverride, err := config.ValidateRoleModelOverride(s.cfg.Get(), in.ModelOverride)
	if err != nil {
		return View{}, conversation.FailKey("invalid_request", "err.role.invalid_model_override")
	}
	toolsEnabled := true
	if in.ToolsEnabled != nil {
		toolsEnabled = *in.ToolsEnabled
	}
	if in.FromAutomation {
		// Security boundary: CLI/MCP roles_create ALWAYS creates with tools disabled.
		toolsEnabled = false
	}

	release, _, err := s.AcquireFullL1Barrier(ctx)
	if err != nil {
		return View{}, err
	}
	defer release()

	usedIDs := s.collectAllUsedRoleIDs()
	var created config.RoleConfig
	now := model.Now()
	savedCfg, err := s.cfg.Update(func(c config.Config) (config.Config, error) {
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
		created = config.RoleConfig{
			ID:            config.NewRoleID(usedIDs),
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
		return View{}, err
	}

	if s.runtime != nil {
		_ = s.runtime.SeedRoleNativeTemplates(created.ID)
		_ = s.runtime.SyncRolePrompts()
	}
	if s.sync != nil {
		if _, syncErr := s.sync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
			RoleID:      created.ID,
			Op:          executor.ReconcileAuto,
			InitNewRole: true,
		}); syncErr != nil {
			log.Printf("role metadata initial sync for %s deferred: %v", created.ID, syncErr)
		}
	}
	s.notifyPeerSync()
	s.notifyChatChanged()
	return s.projectView(savedCfg, created, true), nil
}

type validatedPatchFields struct {
	name         string
	nameProvided bool
	description  string
	persona      string
}

func validatePatchInput(in PatchInput) (validatedPatchFields, error) {
	var out validatedPatchFields
	if in.Name != nil {
		validated, err := config.ValidateRoleName(*in.Name)
		if err != nil {
			return out, conversation.FailKey("invalid_request", "err.role.invalid_name")
		}
		out.name, out.nameProvided = validated, true
	}
	if in.Description != nil {
		validated, err := config.ValidateRoleDescription(*in.Description)
		if err != nil {
			return out, conversation.FailKey("invalid_request", "err.role.invalid_description")
		}
		out.description = validated
	}
	if in.Persona != nil {
		validated, err := config.ValidateRolePersona(*in.Persona)
		if err != nil {
			return out, conversation.FailKey("invalid_request", "err.role.invalid_persona")
		}
		out.persona = validated
	}
	return out, nil
}

func (s *Service) preparePatchPreconditions(in PatchInput) (bool, error) {
	preCfg := s.cfg.Get()
	preRole, ok := preCfg.Role(in.RoleID)
	if !ok {
		return false, conversation.FailKey("not_found", "err.conv.wrong_node_target")
	}
	if preRole.Archived {
		return false, conversation.FailKey("role_archived", "err.conv.role_archived")
	}
	if in.ModelOverride == nil {
		return false, nil
	}
	validatedModel, err := config.ValidateRoleModelOverride(preCfg, *in.ModelOverride)
	if err != nil {
		return false, conversation.FailKey("invalid_request", "err.role.invalid_model_override")
	}
	return validatedModel != preRole.ModelOverride, nil
}

func (s *Service) applyPatchConfig(in PatchInput, fields validatedPatchFields, needsL1 bool) (config.Config, config.RoleConfig, bool, error) {
	var updated config.RoleConfig
	var nameChanged bool
	savedCfg, err := s.cfg.Update(func(c config.Config) (config.Config, error) {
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
		// Re-check latest Tools.Enabled inside Config.Manager.Update lock (anti-escalation).
		if in.FromAutomation && cur.Tools.Enabled && !in.HasExecuteGrant && (in.Persona != nil || in.ModelOverride != nil) {
			return config.Config{}, conversation.FailKey("forbidden", "err.role.execute_grant_required")
		}
		changed := false
		if fields.nameProvided {
			if err := config.CheckRoleNameUnique(c.Roles, cur.ID, fields.name); err != nil {
				return config.Config{}, conversation.FailKey("conflict", "err.role.name_duplicate")
			}
			if cur.Name != fields.name || cur.NameDefault {
				nameChanged = true
				changed = true
			}
			cur.Name, cur.NameDefault = fields.name, false
		}
		if in.Description != nil && cur.Description != fields.description {
			cur.Description = fields.description
			changed = true
		}
		if in.Persona != nil && cur.Persona != fields.persona {
			cur.Persona = fields.persona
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

// Patch updates an existing role using the strict field allowlist
// (name, description, persona, model_override). Only model_override triggers
// the L1 static configuration barrier; name/description/persona apply hot.
func (s *Service) Patch(ctx context.Context, in PatchInput) (View, error) {
	if in.RoleID == "" || in.ExpectedRevision == "" {
		return View{}, conversation.FailKey("invalid_request", "err.conv.wire.invalid_ids")
	}
	if del, ok := s.GetDeleteRecord(in.RoleID); ok && del.State != "" {
		return View{}, conversation.FailKey("role_deleted", "err.conv.wrong_node_target")
	}
	fields, err := validatePatchInput(in)
	if err != nil {
		return View{}, err
	}
	needsL1, err := s.preparePatchPreconditions(in)
	if err != nil {
		return View{}, err
	}
	if needsL1 {
		release, _, err := s.AcquireFullL1Barrier(ctx)
		if err != nil {
			return View{}, err
		}
		defer release()
	}

	applyPatch := func() (config.Config, config.RoleConfig, bool, error) {
		return s.applyPatchConfig(in, fields, needsL1)
	}
	var savedCfg config.Config
	var updated config.RoleConfig
	if fields.nameProvided && s.sync != nil {
		// Serialize live IDENTITY.md drift extraction + config update + host push
		// under the per-role metadata lock (ADR-AST-023 anti-bypass guard).
		savedCfg, updated, err = s.sync.RunSerializedRename(ctx, in.RoleID, in.FromAutomation, applyPatch)
	} else {
		savedCfg, updated, _, err = applyPatch()
	}
	if err != nil {
		return View{}, err
	}

	if s.runtime != nil {
		_ = s.runtime.SyncRolePrompts()
	}
	s.notifyPeerSync()
	s.notifyChatChanged()
	return s.projectView(savedCfg, updated, true), nil
}

// SetArchived archives or unarchives a non-default role under the L1 barrier.
// Unarchiving a role with Tools.Enabled=true is rejected for automation callers
// with human_required (re-checked inside Config.Manager.Update lock).
func (s *Service) SetArchived(ctx context.Context, roleID string, archived bool, expectedRevision string, fromAutomation bool) (View, error) {
	if roleID == "" || roleID == config.DefaultRoleID {
		return View{}, conversation.FailKey("invalid_request", "err.role.default_protected")
	}
	if expectedRevision == "" {
		return View{}, conversation.FailKey("invalid_request", "err.conv.wire.invalid_ids")
	}
	if _, deleting := s.GetDeleteRecord(roleID); deleting {
		return View{}, conversation.FailKey("role_deleted", "err.conv.wrong_node_target")
	}

	release, _, err := s.AcquireFullL1Barrier(ctx)
	if err != nil {
		return View{}, err
	}
	defer release()

	var updated config.RoleConfig
	savedCfg, err := s.cfg.Update(func(c config.Config) (config.Config, error) {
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
		return View{}, err
	}

	if archived {
		s.chat.RevokeRole(roleID)
		if s.runtime != nil {
			s.runtime.ConfigureRoleWorkspace(roleID, false, updated.Tools.Revision)
		}
		s.ClearLastLocalRoleIf(roleID)
	} else {
		if s.runtime != nil {
			s.runtime.ConfigureRoleWorkspace(roleID, updated.EffectiveToolsEnabled(), updated.Tools.Revision)
		}
		if s.sync != nil {
			_, _ = s.sync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
				RoleID:   roleID,
				Op:       executor.ReconcileAuto,
				ReadOnly: true,
			})
		}
	}
	if s.runtime != nil {
		_ = s.runtime.SyncRolePrompts()
	}
	s.notifyPeerSync()
	s.notifyChatChanged()
	return s.projectView(savedCfg, updated, true), nil
}
