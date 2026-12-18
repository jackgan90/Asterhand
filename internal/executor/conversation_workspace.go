package executor

import (
	"context"
	"embed"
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

const workspacePlugin = "asterhand-workspace"

//go:embed workspaceplugin/*.mjs workspaceplugin/*.json
var workspacePluginFiles embed.FS

type workspaceTransportKey struct{}

func workspaceUnavailable() error { return errors.New("workspace service is unavailable") }
func workspaceError(err error) error {
	return &conversation.Error{Code: workspace.Code(err), Message: "Workspace operation failed", MessageKey: "err.workspace.operation", MessageArgs: map[string]string{"code": workspace.Code(err)}}
}

func (r *ConversationRuntime) SetPlatformBridge(bridge workspace.PlatformBridge) {
	r.workspaceMu.Lock()
	r.platformBridge = bridge
	open := make([]*workspace.Service, 0, len(r.workspaces))
	for _, ws := range r.workspaces {
		if ws != nil {
			open = append(open, ws)
		}
	}
	r.workspaceMu.Unlock()
	for _, ws := range open {
		ws.ConfigurePlatformBridge(bridge)
	}
}

func (r *ConversationRuntime) DrainPlatform(ctx context.Context) error {
	var err error
	for _, files := range r.allOpenWorkspaces() {
		err = errors.Join(err, files.DrainPlatform(ctx))
	}
	return err
}

func (r *ConversationRuntime) InvalidatePeerApprovals(source, revision string) {
	for _, files := range r.allOpenWorkspaces() {
		files.InvalidatePeerApprovals(source, revision)
	}
}

func (r *ConversationRuntime) BeginPlatformShutdown() {
	r.workspaceMu.Lock()
	r.platformShutdown = true
	open := make([]*workspace.Service, 0, len(r.workspaces))
	for _, ws := range r.workspaces {
		if ws != nil {
			open = append(open, ws)
		}
	}
	r.workspaceMu.Unlock()
	for _, ws := range open {
		ws.BeginPlatformShutdown()
	}
}

// CurrentWorkspace returns the default role's already-open workspace service
// without opening disk or applying configuration.
func (r *ConversationRuntime) CurrentWorkspace() *workspace.Service {
	return r.CurrentWorkspaceForRole(config.DefaultRoleID)
}

func (r *ConversationRuntime) Workspace() (*workspace.Service, error) {
	return r.WorkspaceForRole(config.DefaultRoleID)
}

// ApplyWorkspaceWebSearch updates every open role workspace with the node-level
// web search policy and optionally drains all secret readers before secret rotation.
func (r *ConversationRuntime) ApplyWorkspaceWebSearch(policy config.WebSearchPolicy, drainSecrets bool) {
	open := r.allOpenWorkspaces()
	for _, files := range open {
		files.ConfigureWebSearch(policy, r.config.Credential)
	}
	if drainSecrets {
		for _, files := range open {
			files.WaitForWebSecretReaders()
		}
	}
}

// SetWorkspaceTrustPolicy updates the default role's confirmation mode or removes
// a persistent trust rule immediately without restarting the Gateway.
func (r *ConversationRuntime) SetWorkspaceTrustPolicy(ctx context.Context, executionMode, removeRuleID string) (workspace.Status, error) {
	return r.SetRoleWorkspaceTrustPolicy(ctx, config.DefaultRoleID, executionMode, removeRuleID)
}

func (r *ConversationRuntime) startWithWorkspace(ctx context.Context, c config.Config, options openClawOptions, provider providerBridge, key, root string) (*chatProcess, error) {
	if !c.AnyRoleToolsEnabled() {
		return startConversationProcess(ctx, c, options, provider, key, root)
	}
	epoch, _ := ctx.Value(gatewayEpochKey{}).(uint64)
	if epoch == 0 {
		epoch = 1
	}
	endpoints := make(map[string]workspace.RoleEndpoint)
	var activeServices []*workspace.Service
	for _, role := range effectiveRoles(c) {
		if role.Archived {
			continue
		}
		if !role.EffectiveToolsEnabled() {
			if err := seedNativeWorkspaceDirOnce(root, role.ID, options.EntryPath); err != nil {
				return nil, err
			}
			continue
		}
		files, err := r.WorkspaceForRole(role.ID)
		if err != nil {
			return nil, err
		}
		files.SetHomeRoot(r.config.Home)
		if options.NodePath != "" {
			files.SetBundledNodeDir(filepath.Dir(options.NodePath))
		}
		if !files.Status().Supported {
			return nil, workspaceUnavailable()
		}
		if !isRoleWorkspaceSeeded(root, role.ID) {
			if err := seedNativeWorkspace(files, options.EntryPath, role.Tools.Revision); err != nil {
				return nil, err
			}
			markRoleWorkspaceSeeded(root, role.ID)
		}
		endpoints[role.ID] = workspace.RoleEndpoint{
			RoleID:      role.ID,
			AgentID:     OpenClawAgentID(role.ID),
			WorkspaceID: files.ID(),
			Service:     files,
		}
		activeServices = append(activeServices, files)
	}
	if len(endpoints) == 0 {
		return startConversationProcess(ctx, c, options, provider, key, root)
	}
	access, err := workspace.ServeMulti(epoch, endpoints)
	if err != nil {
		return nil, err
	}
	process, err := startConversationProcess(context.WithValue(ctx, workspaceTransportKey{}, access), c, options, provider, key, root)
	if process == nil {
		_ = access.Close()
		return nil, err
	}
	// The managed process owner kills the entire native child tree on exit.
	settled := make(chan struct{})
	process.settled = settled
	go func() {
		defer close(settled)
		<-process.exited
		process.stop()
		_ = access.Close()
		for _, files := range activeServices {
			_ = files.RuntimeStopped()
		}
	}()
	return process, err
}

// SetWorkspacePolicy toggles the default role's Tools.Enabled under the L1 barrier.
func (r *ConversationRuntime) SetWorkspacePolicy(ctx context.Context, enabled bool, expected string) (workspace.Status, error) {
	return r.SetRoleWorkspacePolicy(ctx, config.DefaultRoleID, enabled, expected)
}

func prepareWorkspacePlugin(root string) error {
	return installChatAssets(workspacePluginFiles, "workspaceplugin", filepath.Join(root, "workspace-plugin"))
}

func configureWorkspacePDF(root string, options openClawOptions, access *workspace.Transport) error {
	worker := filepath.Join(root, "workspace-plugin", "pdf-worker.mjs")
	clawpdf := filepath.Join(filepath.Dir(filepath.Dir(options.EntryPath)), "clawpdf", "dist", "index.js")
	for _, path := range []string{options.NodePath, worker, clawpdf} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return workspaceError(&workspace.Error{Code: "pdf_runtime_unavailable"})
		}
	}
	access.ConfigurePDFRuntime(options.NodePath, worker, clawpdf)
	return nil
}

func nativeWorkspaceTools() []string {
	return workspace.AssistantToolNames()
}

func configureWorkspace(value map[string]any, c config.Config, root string, access *workspace.Transport) error {
	web := map[string]any{"search": map[string]any{"enabled": false}, "fetch": map[string]any{"enabled": false}}
	anyEnabled := c.AnyRoleToolsEnabled()
	if !anyEnabled {
		value["tools"].(map[string]any)["web"] = web
		configureOpenClawAgents(value, c, root, nil, false)
		return nil
	}
	defRole := c.DefaultRole()
	if access == nil {
		return workspaceUnavailable()
	}
	roleToolsAllow := map[string][]string{}
	for _, role := range effectiveRoles(c) {
		if role.EffectiveToolsEnabled() {
			if role.Tools.Revision == "" {
				return workspaceUnavailable()
			}
			roleToolsAllow[role.ID] = nativeWorkspaceTools()
		} else {
			roleToolsAllow[role.ID] = []string{}
		}
	}
	tools := nativeWorkspaceTools()
	workspaceRoot := RoleWorkspaceDir(root, config.DefaultRoleID)
	configureOpenClawAgents(value, c, root, tools, true)
	// Per M0-4 verification on OpenClaw 2026.10.7, top-level tools MUST NOT set
	// allow or sandbox.tools.allow; per-agent entries carry exact allow/deny lists.
	value["tools"] = map[string]any{
		"web":          web,
		"deny":         []string{"exec", "process", "code_execution", "skills_read", "memory-core", "pdf", "view_image"},
		"agentToAgent": map[string]any{"enabled": false},
		"sessions":     map[string]any{"visibility": "self"},
		"updatePlan":   false,
		"fs":           map[string]any{"workspaceOnly": true},
		"exec":         map[string]any{"applyPatch": map[string]any{"enabled": true, "workspaceOnly": true}},
		"codeMode":     map[string]any{"enabled": false},
		"toolSearch":   false,
	}
	plugins := value["plugins"].(map[string]any)
	plugins["slots"].(map[string]any)["memory"] = "memory-core"
	plugins["allow"] = append(plugins["allow"].([]string), workspacePlugin, "memory-core")
	plugins["load"].(map[string]any)["paths"] = append(plugins["load"].(map[string]any)["paths"].([]string), filepath.Join(root, "workspace-plugin"))
	entries := plugins["entries"].(map[string]any)
	if entry, ok := entries[chatPromptPlugin].(map[string]any); ok {
		cfg := entry["config"].(map[string]any)
		cfg["toolsAllow"] = tools
		cfg["roleToolsAllow"] = roleToolsAllow
	}
	workspaceConfig := map[string]any{
		"workspace":      workspaceRoot,
		"endpoint":       access.URL,
		"token":          "${ASTERHAND_WORKSPACE_TOKEN}",
		"policy":         defRole.Tools.Revision,
		"modelHasVision": llm.SupportsImages(c.EffectiveModel(defRole.ID)),
		"roleMapPath":    filepath.Join(root, "role-map.json"),
	}
	if userHome, err := os.UserHomeDir(); err == nil && userHome != "" {
		workspaceConfig["userHome"] = userHome
	}
	entries[workspacePlugin] = map[string]any{"enabled": true, "hooks": map[string]any{"allowConversationAccess": true, "allowPromptInjection": true}, "config": workspaceConfig}
	entries["memory-core"] = map[string]any{"enabled": true, "config": map[string]any{"dreaming": map[string]any{"enabled": false}}}
	value["memory"] = map[string]any{"search": map[string]any{"provider": "none", "sources": []string{"memory"},
		"rememberAcrossConversations": false, "extraPaths": []string{}, "experimental": map[string]any{"sessionMemory": false},
		"multimodal": map[string]any{"enabled": false}, "store": map[string]any{"vector": map[string]any{"enabled": false}}}}
	return nil
}

// SeedRoleNativeTemplates performs host-controlled one-time creation of the
// fixed OpenClaw native workspace templates for roleID without granting model
// tool permissions. Existing files are never overwritten, and archived roles
// are never touched.
func (r *ConversationRuntime) SeedRoleNativeTemplates(roleID string) error {
	if r == nil || r.config == nil {
		return nil
	}
	c := r.config.Get()
	if role, ok := c.Role(roleID); ok && role.Archived {
		return nil
	}
	options, err := clawOptions(c)
	if err != nil || options.EntryPath == "" {
		return nil
	}
	return seedNativeWorkspaceDirOnce(RuntimeRootDir(r.config.Home), roleID, options.EntryPath)
}

func roleSeedMarkerPath(root, roleID string) string {
	return filepath.Join(root, "state", "seeded-"+roleID)
}

// workspaceAlreadyNativeInitialized reports whether OpenClaw itself already
// initialized this workspace (for example during pure-text mode with
// skipBootstrap=false before transitioning to a mixed Gateway). OpenClaw always
// writes AGENTS.md (and workspace-state.json) on native bootstrap, whereas
// Asterhand host-side IDENTITY.md sync never creates AGENTS.md.
func workspaceAlreadyNativeInitialized(dir string) bool {
	if dir == "" {
		return false
	}
	if info, err := os.Stat(filepath.Join(dir, "AGENTS.md")); err == nil && !info.IsDir() {
		return true
	}
	if info, err := os.Stat(filepath.Join(dir, ".openclaw", "workspace-state.json")); err == nil && !info.IsDir() {
		return true
	}
	return false
}

func isRoleWorkspaceSeeded(root, roleID string) bool {
	if root == "" || roleID == "" {
		return false
	}
	if _, err := os.Stat(roleSeedMarkerPath(root, roleID)); err == nil {
		return true
	}
	if workspaceAlreadyNativeInitialized(RoleWorkspaceDir(root, roleID)) {
		markRoleWorkspaceSeeded(root, roleID)
		return true
	}
	return false
}

func markRoleWorkspaceSeeded(root, roleID string) {
	if root == "" || roleID == "" {
		return
	}
	markerPath := roleSeedMarkerPath(root, roleID)
	if err := os.MkdirAll(filepath.Dir(markerPath), 0o700); err == nil {
		_ = os.WriteFile(markerPath, []byte("1\n"), 0o600)
	}
}

func seedNativeWorkspaceDirOnce(root, roleID, entry string) error {
	if root == "" || roleID == "" || entry == "" {
		return nil
	}
	if isRoleWorkspaceSeeded(root, roleID) {
		return nil
	}
	tplDir := filepath.Join(filepath.Dir(entry), "docs", "reference", "templates")
	if _, err := os.Stat(tplDir); err != nil {
		return nil
	}
	if err := seedNativeWorkspaceDir(RoleWorkspaceDir(root, roleID), entry); err != nil {
		return err
	}
	markRoleWorkspaceSeeded(root, roleID)
	return nil
}

func seedNativeWorkspaceDir(dir, entry string) error {
	if dir == "" || entry == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tplDir := filepath.Join(filepath.Dir(entry), "docs", "reference", "templates")
	if _, err := os.Stat(tplDir); err != nil {
		return nil
	}
	for _, name := range []string{"AGENTS.md", "SOUL.md", "TOOLS.md", "IDENTITY.md", "USER.md", "HEARTBEAT.md", "BOOTSTRAP.md"} {
		dst := filepath.Join(dir, name)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(tplDir, name))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		if strings.HasPrefix(text, "---\n") {
			if end := strings.Index(text[4:], "\n---\n"); end >= 0 {
				text = text[end+9:]
			}
		}
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			return err
		}
		_, writeErr := f.WriteString(text)
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(dst)
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// Copy only fixed templates from the verified runtime bundle. Startup never
// widens a model read root to the installation tree or overwrites custom text.
func seedNativeWorkspace(files *workspace.Service, entry, policy string) error {
	for _, name := range []string{"AGENTS.md", "SOUL.md", "TOOLS.md", "IDENTITY.md", "USER.md", "HEARTBEAT.md", "BOOTSTRAP.md"} {
		info, err := files.Stat(name)
		if err != nil {
			return err
		}
		if info != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(entry), "docs", "reference", "templates", name))
		if err != nil {
			return err
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		if strings.HasPrefix(text, "---\n") {
			if end := strings.Index(text[4:], "\n---\n"); end >= 0 {
				text = text[end+9:]
			}
		}
		id := "template-" + model.Digest([]byte(name + policy))[:32]
		_, err = files.Mutate(id, workspace.Scope{Policy: policy}, []workspace.Mutation{{Action: "write", Path: name, Expected: workspace.MissingRevision, Content: text}})
		if err != nil {
			return err
		}
	}
	return nil
}
