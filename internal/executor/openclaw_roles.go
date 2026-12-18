package executor

import (
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/model"
)

// OpenClawAgentID maps an Asterhand role ID onto its locked OpenClaw 2026.10.7
// native agent ID. The default role stays mapped to "main" so existing v1
// native transcripts, sessions, and memory-core indexes upgrade losslessly.
func OpenClawAgentID(roleID string) string {
	if roleID == "" || roleID == config.DefaultRoleID {
		return "main"
	}
	return "role_" + roleID
}

// RuntimeRootDir returns the logical runtime directory for the node's current
// conversation binding generation.
func RuntimeRootDir(home string) string {
	return filepath.Join(home, "conversations", "runtime-"+chatBindingID())
}

// RoleWorkspaceDir returns the host workspace root for roleID under the node's
// logical runtime generation directory.
func RoleWorkspaceDir(runtimeRoot, roleID string) string {
	if roleID == "" || roleID == config.DefaultRoleID {
		return filepath.Join(runtimeRoot, "workspace")
	}
	return filepath.Join(runtimeRoot, "roles", roleID, "workspace")
}

// RoleFileVersionsDir returns the host file-version history directory for roleID.
func RoleFileVersionsDir(runtimeRoot, roleID string) string {
	if roleID == "" || roleID == config.DefaultRoleID {
		return filepath.Join(runtimeRoot, "file-versions")
	}
	return filepath.Join(runtimeRoot, "roles", roleID, "file-versions")
}

// RoleWorkspaceID computes the stable opaque workspace identifier for roleID.
// The default role preserves the legacy v1 digest formula.
func RoleWorkspaceID(nodeID, bindingGen, roleID string) string {
	if roleID == "" || roleID == config.DefaultRoleID {
		return model.Digest([]byte(nodeID + ":" + bindingGen))[:32]
	}
	return model.Digest([]byte(nodeID + ":" + bindingGen + ":" + roleID))[:32]
}

// CurrentRoleWorkspaceID returns the deterministic workspace ID for roleID on
// nodeID without touching the filesystem.
func CurrentRoleWorkspaceID(nodeID, roleID string) string {
	return RoleWorkspaceID(nodeID, chatBindingID(), roleID)
}

// effectiveRoles returns the normalized role list for config generation,
// falling back to the synthesized default role for unmigrated in-memory tests.
func effectiveRoles(c config.Config) []config.RoleConfig {
	if len(c.Roles) > 0 {
		return c.Roles
	}
	return []config.RoleConfig{c.DefaultRole()}
}

// configureOpenClawAgents emits the OpenClaw 2026.10.7 explicit multi-agent
// configuration (agents.ownership="explicit", agents.defaults.systemAgent,
// deduplicated agents.defaults.models, and per-role agents.entries).
//
// Per M0-4 preflight verification on OpenClaw 2026.10.7:
//   - Top-level tools MUST NOT set allow or sandbox.tools.allow in mixed Gateways,
//     because OpenClaw fails any agent whose explicit allowlist resolves to zero tools.
//   - Each tools-enabled active role declares its own sandbox + tools.allow +
//     tools.sandbox.tools.allow inside agents.entries.<agentId>.
//   - Each tools-disabled or archived role declares sandbox.mode="off" and
//     tools.deny=["*"] inside agents.entries.<agentId>, keeping archived history
//     readable (M0-8) while preventing any tool exposure or execution.
func configureOpenClawAgents(value map[string]any, c config.Config, root string, tools []string, anyToolsEnabled bool) {
	roles := effectiveRoles(c)

	modelsMap := map[string]any{}
	if c.LLM.Model != "" {
		modelsMap[c.LLM.Model] = map[string]any{"agentRuntime": map[string]any{"id": "openclaw"}}
	}

	entries := map[string]any{}
	sandboxRoot := filepath.Join(root, "sandboxes")
	for _, role := range roles {
		agentID := OpenClawAgentID(role.ID)
		wsDir := RoleWorkspaceDir(root, role.ID)
		effModel := c.EffectiveModel(role.ID)
		if effModel != "" {
			modelsMap[effModel] = map[string]any{"agentRuntime": map[string]any{"id": "openclaw"}}
		}
		entry := map[string]any{
			"workspace": wsDir,
			"model":     effModel,
		}
		if anyToolsEnabled {
			if role.EffectiveToolsEnabled() {
				entry["sandbox"] = map[string]any{
					"mode":            "all",
					"backend":         "asterhand-files",
					"scope":           "agent",
					"workspaceAccess": "rw",
					"workspaceRoot":   sandboxRoot,
					"docker":          map[string]any{"workdir": wsDir},
					"browser":         map[string]any{"enabled": false},
					"prune":           map[string]any{"idleHours": 0, "maxAgeDays": 0},
				}
				entry["tools"] = map[string]any{
					"allow": tools,
					"sandbox": map[string]any{
						"tools": map[string]any{"allow": tools},
					},
				}
			} else {
				entry["sandbox"] = map[string]any{"mode": "off"}
				entry["tools"] = map[string]any{"deny": []string{"*"}}
			}
		} else {
			entry["sandbox"] = map[string]any{"mode": "off"}
			entry["tools"] = map[string]any{"deny": []string{"*"}}
		}
		entries[agentID] = entry
	}

	defaults := map[string]any{
		"model":               c.LLM.Model,
		"systemAgent":         map[string]any{"agentId": "main"},
		"imageMaxDimensionPx": 2048,
		"workspace":           RoleWorkspaceDir(root, config.DefaultRoleID),
		"skipBootstrap":       anyToolsEnabled,
		"heartbeat":           map[string]any{"every": "0m"},
		"compaction":          map[string]any{"memoryFlush": map[string]any{"enabled": false}},
		"models":              modelsMap,
	}

	value["agents"] = map[string]any{
		"ownership": "explicit",
		"defaults":  defaults,
		"entries":   entries,
	}
}
