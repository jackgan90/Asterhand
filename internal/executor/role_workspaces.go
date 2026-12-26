package executor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type gatewayEpochKey struct{}

type roleMapEntry struct {
	RoleID         string `json:"role_id"`
	AgentID        string `json:"agent_id"`
	Workspace      string `json:"workspace"`
	WorkspaceID    string `json:"workspace_id"`
	Policy         string `json:"policy"`
	ToolsEnabled   bool   `json:"tools_enabled"`
	Archived       bool   `json:"archived"`
	ModelHasVision bool   `json:"model_has_vision"`
}

type roleMapFile struct {
	Version      int                     `json:"version"`
	GatewayEpoch uint64                  `json:"gateway_epoch"`
	Roles        map[string]roleMapEntry `json:"roles"`
}

type rolePromptEntry struct {
	RoleID          string `json:"role_id"`
	Name            string `json:"name"`
	NameDefault     bool   `json:"name_default"`
	Persona         string `json:"persona"`
	PersonaRevision string `json:"persona_revision"`
	RoleRevision    string `json:"role_revision"`
}

type rolePromptsFile struct {
	Version int                        `json:"version"`
	Roles   map[string]rolePromptEntry `json:"roles"`
}

func writeRoleMap(root string, epoch uint64, c config.Config) (string, error) {
	if epoch == 0 {
		epoch = 1
	}
	roles := map[string]roleMapEntry{}
	gen := chatBindingID()
	for _, role := range effectiveRoles(c) {
		roles[role.ID] = roleMapEntry{
			RoleID:         role.ID,
			AgentID:        OpenClawAgentID(role.ID),
			Workspace:      RoleWorkspaceDir(root, role.ID),
			WorkspaceID:    RoleWorkspaceID(c.NodeID, gen, role.ID),
			Policy:         role.Tools.Revision,
			ToolsEnabled:   role.EffectiveToolsEnabled(),
			Archived:       role.Archived,
			ModelHasVision: llm.SupportsImages(c.EffectiveModel(role.ID)),
		}
	}
	data, err := json.MarshalIndent(roleMapFile{
		Version:      1,
		GatewayEpoch: epoch,
		Roles:        roles,
	}, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, "role-map.json")
	if err := config.AtomicFile(path, data, 0600); err != nil {
		return "", err
	}
	return path, nil
}

func writeRolePrompts(root string, c config.Config) (string, error) {
	roles := map[string]rolePromptEntry{}
	for _, role := range effectiveRoles(c) {
		personaRev := model.Digest([]byte(role.Name + "\x00" + role.Persona))[:16]
		roles[role.ID] = rolePromptEntry{
			RoleID:          role.ID,
			Name:            role.Name,
			NameDefault:     role.NameDefault,
			Persona:         role.Persona,
			PersonaRevision: personaRev,
			RoleRevision:    role.Revision,
		}
	}
	data, err := json.MarshalIndent(rolePromptsFile{
		Version: 1,
		Roles:   roles,
	}, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, "role-prompts.json")
	if err := config.AtomicFile(path, data, 0600); err != nil {
		return "", err
	}
	return path, nil
}

// SyncRolePrompts atomically refreshes role-prompts.json so name and persona
// edits take effect on the next turn without restarting the Gateway.
func (r *ConversationRuntime) SyncRolePrompts() error {
	c := r.config.Get()
	root := filepath.Join(r.config.Home, "conversations", "runtime-"+chatBindingID())
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	_, err := writeRolePrompts(root, c)
	return err
}

func (r *ConversationRuntime) allOpenWorkspaces() []*workspace.Service {
	r.workspaceMu.Lock()
	defer r.workspaceMu.Unlock()
	out := make([]*workspace.Service, 0, len(r.workspaces))
	for _, ws := range r.workspaces {
		if ws != nil {
			out = append(out, ws)
		}
	}
	return out
}

func (r *ConversationRuntime) anyWorkspaceBusy() bool {
	for _, ws := range r.allOpenWorkspaces() {
		if ws.Status().Busy {
			return true
		}
	}
	return false
}

// CurrentWorkspaceForRole returns the already-open workspace service for roleID
// without opening disk or applying configuration.
func (r *ConversationRuntime) CurrentWorkspaceForRole(roleID string) *workspace.Service {
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	r.workspaceMu.Lock()
	defer r.workspaceMu.Unlock()
	if r.workspaces == nil {
		return nil
	}
	return r.workspaces[roleID]
}

// WorkspaceForRole returns the isolated workspace service for roleID.
func (r *ConversationRuntime) WorkspaceForRole(roleID string) (*workspace.Service, error) {
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	r.workspaceMu.Lock()
	c := r.config.Get()
	role, ok := c.Role(roleID)
	if !ok {
		r.workspaceMu.Unlock()
		return nil, conversation.FailKey("wrong_target", "err.conv.wrong_node_target")
	}
	if r.workspaces == nil {
		r.workspaces = map[string]*workspace.Service{}
	}
	files := r.workspaces[role.ID]
	if files == nil {
		gen := chatBindingID()
		root := filepath.Join(r.config.Home, "conversations", "runtime-"+gen)
		wsDir := RoleWorkspaceDir(root, role.ID)
		verDir := RoleFileVersionsDir(root, role.ID)
		wsID := RoleWorkspaceID(c.NodeID, gen, role.ID)
		var err error
		files, err = workspace.Open(wsDir, verDir, wsID)
		if err != nil {
			r.workspaceMu.Unlock()
			return nil, err
		}
		files.SetHomeRoot(r.config.Home)
		files.SetTurnPolicy(r.CheckTurn)
		files.ConfigureAttachmentSource(r.OpenAttachment)
		files.ConfigurePlatformBridge(r.platformBridge)
		if r.platformShutdown {
			files.BeginPlatformShutdown()
		}
		files.ConfigureWebSearch(c.EffectiveWebSearch(), r.config.Credential)
		capturedRoleID := role.ID
		files.SetTrustCallbacks(func(rules []config.TrustRule) error {
			return r.persistTrustRulesForRole(capturedRoleID, rules)
		}, r.fireApprovalAttention)
		files.ConfigureTrust(role.Tools.ExecutionMode, role.Tools.TrustRevision, role.Tools.TrustRules)
		r.workspaces[role.ID] = files
	}
	state := files.Status()
	effEnabled := role.EffectiveToolsEnabled()
	if state.Authorized != effEnabled || state.Policy != role.Tools.Revision {
		if err := files.Configure(effEnabled, role.Tools.Revision); err != nil {
			r.workspaceMu.Unlock()
			return nil, err
		}
	}
	r.workspaceMu.Unlock()

	r.syncWorkspaceTrustForRole(role.ID, files)
	return files, nil
}

// ForgetRoleWorkspace releases the cached workspace handle for a deleted role.
func (r *ConversationRuntime) ForgetRoleWorkspace(roleID string) {
	if roleID == "" || roleID == config.DefaultRoleID {
		return
	}
	r.workspaceMu.Lock()
	delete(r.workspaces, roleID)
	r.workspaceMu.Unlock()
}

func (r *ConversationRuntime) syncWorkspaceTrustForRole(roleID string, files *workspace.Service) {
	if files == nil {
		return
	}
	r.trustApplyMu.Lock()
	defer r.trustApplyMu.Unlock()
	role, ok := r.config.Get().Role(roleID)
	if !ok {
		return
	}
	lt := role.Tools
	state := files.Status()
	if state.ExecutionMode != lt.ExecutionMode || state.TrustRevision != lt.TrustRevision {
		files.ConfigureTrust(lt.ExecutionMode, lt.TrustRevision, lt.TrustRules)
	}
}

func (r *ConversationRuntime) persistTrustRules(rules []config.TrustRule) error {
	return r.persistTrustRulesForRole(config.DefaultRoleID, rules)
}

func (r *ConversationRuntime) persistTrustRulesForRole(roleID string, rules []config.TrustRule) error {
	if len(rules) == 0 {
		return nil
	}
	files := r.CurrentWorkspaceForRole(roleID)

	r.trustApplyMu.Lock()
	defer r.trustApplyMu.Unlock()
	saved, err := r.config.UpdateRoleTrust(roleID, func(cur config.RoleToolPolicy) (config.RoleToolPolicy, error) {
		cur.TrustRules = append(cur.TrustRules, rules...)
		return cur, nil
	})
	if err != nil {
		return err
	}
	if files != nil {
		files.ConfigureTrust(saved.ExecutionMode, saved.TrustRevision, saved.TrustRules)
	}
	return nil
}

// SetRoleWorkspaceTrustPolicy updates confirmation mode or removes a persistent
// trust rule for a single role immediately without restarting the Gateway.
func (r *ConversationRuntime) SetRoleWorkspaceTrustPolicy(_ context.Context, roleID, executionMode, removeRuleID string) (workspace.Status, error) {
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	mode := strings.ToLower(strings.TrimSpace(executionMode))
	removeID := strings.TrimSpace(removeRuleID)
	if (mode != "" && mode != config.ExecutionModeStandard && mode != config.ExecutionModeTurbo) || (mode == "" && removeID == "") {
		return workspace.Status{}, conversation.FailKey("invalid_request", "err.workspace.operation", map[string]string{"code": "invalid_request"})
	}
	if role, ok := r.config.Get().Role(roleID); !ok {
		return workspace.Status{}, conversation.FailKey("wrong_target", "err.conv.wrong_node_target")
	} else if role.Archived {
		return workspace.Status{}, conversation.FailKey("role_archived", "err.conv.role_archived")
	}
	files, err := r.WorkspaceForRole(roleID)
	if err != nil {
		return workspace.Status{}, err
	}
	r.trustApplyMu.Lock()
	defer r.trustApplyMu.Unlock()
	saved, err := r.config.UpdateRoleTrust(roleID, func(cur config.RoleToolPolicy) (config.RoleToolPolicy, error) {
		if mode != "" {
			cur.ExecutionMode = mode
		}
		if removeID != "" && len(cur.TrustRules) > 0 {
			filtered := cur.TrustRules[:0]
			for _, rule := range cur.TrustRules {
				if rule.ID != removeID {
					filtered = append(filtered, rule)
				}
			}
			cur.TrustRules = filtered
		}
		return cur, nil
	})
	if err != nil {
		if errors.Is(err, config.ErrRoleArchived) {
			return workspace.Status{}, conversation.FailKey("role_archived", "err.conv.role_archived")
		}
		if errors.Is(err, config.ErrRoleNotFound) {
			return workspace.Status{}, conversation.FailKey("wrong_target", "err.conv.wrong_node_target")
		}
		return workspace.Status{}, err
	}
	files.ConfigureTrust(saved.ExecutionMode, saved.TrustRevision, saved.TrustRules)
	return files.Status(), nil
}

// SetRoleWorkspacePolicy toggles Tools.Enabled for roleID under the full-path
// L1 configuring barrier, stopping any running Gateway OUTSIDE all locks.
func (r *ConversationRuntime) SetRoleWorkspacePolicy(ctx context.Context, roleID string, enabled bool, expected string) (workspace.Status, error) {
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	files, err := r.WorkspaceForRole(roleID)
	if err != nil {
		return workspace.Status{}, err
	}
	c := r.config.Get()
	role, ok := c.Role(roleID)
	if !ok {
		return workspace.Status{}, conversation.FailKey("wrong_target", "err.conv.wrong_node_target")
	}
	if role.Archived {
		return workspace.Status{}, conversation.FailKey("role_archived", "err.conv.role_archived")
	}
	if role.Tools.Revision != expected {
		return workspace.Status{}, conversation.Fail("revision_conflict", "err.workspace.conflict")
	}
	if files.Status().Busy {
		return workspace.Status{}, conversation.Fail("busy", "err.workspace.busy")
	}
	if enabled && !files.Status().Supported {
		return workspace.Status{}, workspaceUnavailable()
	}

	release, err := r.BeginStaticConfig(ctx)
	if err != nil {
		return workspace.Status{}, err
	}
	defer release()

	r.workspaceMu.Lock()
	defer r.workspaceMu.Unlock()
	if files.Status().Busy {
		return workspace.Status{}, conversation.Fail("busy", "err.workspace.busy")
	}
	nextRev := model.ID()
	previous := role.Tools
	if err = files.Configure(enabled, nextRev); err != nil {
		return workspace.Status{}, err
	}
	if _, err = r.config.Update(func(latest config.Config) (config.Config, error) {
		idx := -1
		for i := range latest.Roles {
			if latest.Roles[i].ID == roleID {
				idx = i
				break
			}
		}
		if idx < 0 || latest.Roles[idx].Tools.Revision != expected {
			return config.Config{}, conversation.Fail("revision_conflict", "err.workspace.conflict")
		}
		if latest.Roles[idx].Archived {
			return config.Config{}, conversation.FailKey("role_archived", "err.conv.role_archived")
		}
		previous = latest.Roles[idx].Tools
		latest.Roles[idx].Tools.Enabled = enabled
		latest.Roles[idx].Tools.Revision = nextRev
		latest.Roles[idx].Revision = model.ID()
		return latest, nil
	}); err != nil {
		_ = files.Configure(previous.Enabled, previous.Revision)
		return workspace.Status{}, err
	}
	return files.Status(), nil
}
