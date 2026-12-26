package app

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/operations"
)

const (
	defaultRolesListLimit = 32
	maxRolesListLimit     = 64
	rolesListPageBytes    = 48 * 1024
)

type rolesListInput struct {
	IncludeArchived bool   `json:"include_archived,omitempty" description:"Include archived roles in the response (default false)"`
	Limit           int    `json:"limit,omitempty" description:"Maximum roles per page (1..64, default 32); responses are also bounded by byte budget"`
	Cursor          string `json:"cursor,omitempty" description:"Opaque pagination cursor returned by the previous roles_list page"`
}

// AutomationRoleTools is the sanitized CLI/MCP projection of a role's tool
// policy. It intentionally omits TrustRules so raw host folder/executable paths
// are never exposed through public node-read role queries.
type AutomationRoleTools struct {
	Enabled        bool   `json:"enabled"`
	Revision       string `json:"revision,omitempty"`
	ExecutionMode  string `json:"execution_mode,omitempty"`
	TrustRevision  string `json:"trust_revision,omitempty"`
	TrustRuleCount int    `json:"trust_rule_count"`
}

// AutomationRoleSummary is the compact roles_list item (omitting full persona
// and raw TrustRules) so listing up to 64 roles stays well within response budgets.
type AutomationRoleSummary struct {
	ID             string              `json:"role_id"`
	WorkspaceID    string              `json:"workspace_id,omitempty"`
	Name           string              `json:"name"`
	NameDefault    bool                `json:"name_default"`
	Description    string              `json:"description,omitempty"`
	ModelOverride  string              `json:"model_override,omitempty"`
	EffectiveModel string              `json:"effective_model"`
	Default        bool                `json:"default,omitempty"`
	Archived       bool                `json:"archived"`
	Revision       string              `json:"revision"`
	Tools          AutomationRoleTools `json:"tools"`
	EffectiveTools bool                `json:"effective_tools_enabled"`
	SyncStatus     string              `json:"metadata_sync_status,omitempty"`
	CreatedAt      string              `json:"created_at,omitempty"`
	UpdatedAt      string              `json:"updated_at,omitempty"`
}

// AutomationRoleDetail is returned by roles_get/create/patch/archive: includes
// persona and sanitized metadata sync status, still omitting raw TrustRules.
type AutomationRoleDetail struct {
	AutomationRoleSummary
	Persona      string                   `json:"persona,omitempty"`
	MetadataSync *executor.RoleSyncRecord `json:"metadata_sync,omitempty"`
}

func automationRoleSummary(v RoleView) AutomationRoleSummary {
	syncStatus := ""
	if v.MetadataSync != nil {
		syncStatus = string(v.MetadataSync.Status)
	}
	return AutomationRoleSummary{
		ID:             v.ID,
		WorkspaceID:    v.WorkspaceID,
		Name:           v.Name,
		NameDefault:    v.NameDefault,
		Description:    v.Description,
		ModelOverride:  v.ModelOverride,
		EffectiveModel: v.EffectiveModel,
		Default:        v.Default,
		Archived:       v.Archived,
		Revision:       v.Revision,
		Tools: AutomationRoleTools{
			Enabled:        v.Tools.Enabled,
			Revision:       v.Tools.Revision,
			ExecutionMode:  v.Tools.ExecutionMode,
			TrustRevision:  v.Tools.TrustRevision,
			TrustRuleCount: len(v.Tools.TrustRules),
		},
		EffectiveTools: v.EffectiveTools,
		SyncStatus:     syncStatus,
		CreatedAt:      v.CreatedAt,
		UpdatedAt:      v.UpdatedAt,
	}
}

func automationRoleDetail(v RoleView) AutomationRoleDetail {
	return AutomationRoleDetail{
		AutomationRoleSummary: automationRoleSummary(v),
		Persona:               v.Persona,
		MetadataSync:          v.MetadataSync,
	}
}

type rolesGetInput struct {
	RoleID    string `json:"role_id" description:"Role identifier (default or r_<16 hex>)"`
	CheckSync bool   `json:"check_sync,omitempty" description:"Run a lightweight read-only host-vs-runtime metadata check"`
}

// rolesCreateInput intentionally excludes tools_enabled and trust rules.
// Automation-created roles always start with Tools.Enabled = false.
type rolesCreateInput struct {
	Name          string `json:"name" description:"Unique active role display name (1..40 runes)"`
	Description   string `json:"description,omitempty" description:"Short description (0..200 runes)"`
	Persona       string `json:"persona,omitempty" description:"Role persona instructions (0..4096 UTF-8 bytes)"`
	ModelOverride string `json:"model_override,omitempty" description:"Optional model override under the node's configured provider"`
}

// rolesPatchInput strictly allowlists editable metadata fields. Tool policy,
// trust rules, archive state and metadata conflict resolution stay separate.
type rolesPatchInput struct {
	RoleID           string  `json:"role_id" description:"Role identifier (default or r_<16 hex>)"`
	ExpectedRevision string  `json:"expected_revision" description:"Current role revision from roles_list or roles_get"`
	Name             *string `json:"name,omitempty" description:"New unique active role display name"`
	Description      *string `json:"description,omitempty" description:"Updated short description"`
	Persona          *string `json:"persona,omitempty" description:"Updated persona (requires execute role if the role has tools enabled)"`
	ModelOverride    *string `json:"model_override,omitempty" description:"Updated model override (empty string inherits node default; requires execute role if the role has tools enabled)"`
}

type rolesArchiveInput struct {
	RoleID           string `json:"role_id" description:"Non-default role identifier"`
	ExpectedRevision string `json:"expected_revision" description:"Current role revision"`
	Archived         bool   `json:"archived" description:"true to archive (read-only), false to restore (human_required if tools are enabled)"`
}

type roleCreateReceipt struct {
	RoleID   string `json:"role_id"`
	Revision string `json:"revision"`
}

func (a *App) registerAutomationRoles(r *automation.Registry) {
	nodeAccess := func(p automation.Principal) error {
		return p.Require("node", r.Node)
	}
	roleDetailSchema := automation.Schema[AutomationRoleDetail]()
	automation.Register(r, automation.Definition{
		Name:        "roles_list",
		Description: "List configured roles on this node as compact paginated summaries (use roles_get for full persona and detailed metadata sync)",
		Role:        "read",
		ScopeFamily: automation.ScopeRoles,
		DataSchema:  resultObject("next", "", "", map[string]any{"items": arrayOf(automation.Schema[AutomationRoleSummary]())}),
	}, nil, func(p automation.Principal, v rolesListInput) error {
		return nodeAccess(p)
	}, a.automationRolesList)

	automation.Register(r, automation.Definition{
		Name:        "roles_get",
		Description: "Read one role definition, effective model, workspace_id, persona, and optional read-only metadata sync status",
		Role:        "read",
		ScopeFamily: automation.ScopeRoles,
		DataSchema:  roleDetailSchema,
	}, nil, func(p automation.Principal, v rolesGetInput) error {
		return nodeAccess(p)
	}, func(ctx context.Context, call automation.Call, v rolesGetInput) (automation.Outcome, error) {
		if !wire.ValidRoleID(v.RoleID) {
			return automation.Outcome{}, automation.Fail("invalid_parameters", "Invalid role_id")
		}
		view, err := a.GetRole(ctx, v.RoleID, v.CheckSync)
		if err != nil {
			return automation.Outcome{}, roleAutomationError(err)
		}
		return automation.Outcome{Data: automationRoleDetail(view)}, nil
	})

	automation.Register(r, automation.Definition{
		Name:        "roles_create",
		Description: "Create a new role on this node. Automation-created roles always start with local tools disabled.",
		Role:        "edit",
		Write:       true,
		ScopeFamily: automation.ScopeRoles,
		DataSchema:  roleDetailSchema,
		Reconciler:  a.reconcileRoleCreate,
	}, func(v rolesCreateInput) string { return r.Node }, func(p automation.Principal, v rolesCreateInput) error {
		return nodeAccess(p)
	}, a.automationRoleCreate)

	automation.Register(r, automation.Definition{
		Name:        "roles_patch",
		Description: "Update allowed role fields (name, description, persona, model_override). Modifying persona or model_override on a tools-enabled role requires execute permission; renaming with unresolved metadata drift requires human confirmation.",
		Role:        "edit",
		Write:       true,
		ScopeFamily: automation.ScopeRoles,
		DataSchema:  roleDetailSchema,
	}, func(v rolesPatchInput) string { return "role:" + v.RoleID }, func(p automation.Principal, v rolesPatchInput) error {
		return nodeAccess(p)
	}, a.automationRolePatch)

	automation.Register(r, automation.Definition{
		Name:        "roles_archive",
		Description: "Archive a non-default role to read-only or restore an archived tools-disabled role. Restoring a tools-enabled role requires human confirmation in Web Settings.",
		Role:        "edit",
		Write:       true,
		ScopeFamily: automation.ScopeRoles,
		DataSchema:  roleDetailSchema,
	}, func(v rolesArchiveInput) string { return "role:" + v.RoleID }, func(p automation.Principal, v rolesArchiveInput) error {
		return nodeAccess(p)
	}, a.automationRoleArchive)
}

func (a *App) automationRolesList(ctx context.Context, call automation.Call, v rolesListInput) (automation.Outcome, error) {
	limit := v.Limit
	if limit <= 0 {
		limit = defaultRolesListLimit
	}
	if limit > maxRolesListLimit {
		limit = maxRolesListLimit
	}
	offset := 0
	if v.Cursor != "" {
		parsed, err := strconv.Atoi(v.Cursor)
		if err != nil || parsed < 0 {
			return automation.Outcome{}, automation.Fail("invalid_parameters", "Invalid cursor")
		}
		offset = parsed
	}
	all := a.ListRoles(v.IncludeArchived)
	items := make([]AutomationRoleSummary, 0, min(limit, max(0, len(all)-offset)))
	bytes := 0
	next := ""
	for i := offset; i < len(all); i++ {
		summary := automationRoleSummary(all[i])
		encoded, _ := json.Marshal(summary)
		if len(items) >= limit || (len(items) > 0 && bytes+len(encoded) > rolesListPageBytes) {
			next = strconv.Itoa(i)
			break
		}
		items = append(items, summary)
		bytes += len(encoded)
	}
	data := map[string]any{"items": items}
	if next != "" {
		data["next"] = next
	}
	return automation.Outcome{Data: data}, nil
}

func (a *App) automationRoleCreate(ctx context.Context, call automation.Call, v rolesCreateInput) (automation.Outcome, error) {
	if err := call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	view, err := a.CreateRole(ctx, CreateRoleInput{
		Name:           v.Name,
		Description:    v.Description,
		Persona:        v.Persona,
		ModelOverride:  v.ModelOverride,
		FromAutomation: true,
	})
	if err != nil {
		return automation.Outcome{}, roleAutomationError(err)
	}
	ref := roleCreateReceipt{RoleID: view.ID, Revision: view.Revision}
	if a.Store != nil {
		_ = a.Store.SaveAutomationState(operations.State{
			Identity: call.Identity,
			Instance: a.Automation.Registry.Instance,
			Complete: true,
			Data:     compactResult(ref),
			Updated:  time.Now().UnixMilli(),
		})
	}
	return automation.Outcome{Data: automationRoleDetail(view), Summary: ref, Accepted: true}, nil
}

func (a *App) automationRolePatch(ctx context.Context, call automation.Call, v rolesPatchInput) (automation.Outcome, error) {
	if !wire.ValidRoleID(v.RoleID) || v.ExpectedRevision == "" {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "Valid role_id and expected_revision are required")
	}
	if v.Name == nil && v.Description == nil && v.Persona == nil && v.ModelOverride == nil {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "Provide at least one editable role field")
	}
	if err := call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	view, err := a.PatchRole(ctx, PatchRoleInput{
		RoleID:           v.RoleID,
		ExpectedRevision: v.ExpectedRevision,
		Name:             v.Name,
		Description:      v.Description,
		Persona:          v.Persona,
		ModelOverride:    v.ModelOverride,
		FromAutomation:   true,
		HasExecuteGrant:  call.Principal.Role("execute"),
	})
	if err != nil {
		return automation.Outcome{}, roleAutomationError(err)
	}
	summary := map[string]string{"role_id": view.ID, "revision": view.Revision}
	return automation.Outcome{Data: automationRoleDetail(view), Summary: summary, Accepted: true}, nil
}

func (a *App) automationRoleArchive(ctx context.Context, call automation.Call, v rolesArchiveInput) (automation.Outcome, error) {
	if !wire.ValidRoleID(v.RoleID) || v.ExpectedRevision == "" {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "Valid role_id and expected_revision are required")
	}
	if v.RoleID == config.DefaultRoleID {
		return automation.Outcome{}, automation.Fail("forbidden", "Default role cannot be archived")
	}
	if err := call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	view, err := a.SetRoleArchived(ctx, v.RoleID, v.Archived, v.ExpectedRevision, true)
	if err != nil {
		return automation.Outcome{}, roleAutomationError(err)
	}
	summary := map[string]any{"role_id": view.ID, "revision": view.Revision, "archived": view.Archived}
	return automation.Outcome{Data: automationRoleDetail(view), Summary: summary, Accepted: true}, nil
}

func roleAutomationError(err error) error {
	if err == nil {
		return nil
	}
	var ae *automation.Error
	if errors.As(err, &ae) {
		return ae
	}
	var busy *RoleBusyError
	if errors.As(err, &busy) {
		ce := chatError(busy.Err)
		if ae, ok := ce.(*automation.Error); ok {
			ae.Code = "busy"
			return ae
		}
		return automation.Fail("busy", busy.Error())
	}
	return chatError(err)
}

func (a *App) recoverRoleCreate(receipt operations.Receipt) *roleCreateReceipt {
	state, err := a.Store.AutomationState(receipt.Identity)
	if err != nil {
		return nil
	}
	var ref roleCreateReceipt
	if json.Unmarshal(state.Data, &ref) != nil || !wire.ValidRoleID(ref.RoleID) {
		return nil
	}
	return &ref
}
