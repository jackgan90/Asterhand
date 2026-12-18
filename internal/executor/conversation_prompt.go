package executor

import (
	"embed"
	"encoding/json"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/prompt"
)

const chatPromptPlugin = "asterhand-chat-policy"

//go:embed promptplugin/*
var chatPromptFiles embed.FS

func conversationRolePrompt(c config.Config, roleID string) prompt.Plan {
	role, ok := c.Role(roleID)
	if !ok {
		role = c.DefaultRole()
	}
	toolsOn := role.EffectiveToolsEnabled()
	guidance := ""
	if toolsOn {
		guidance = "For a requested image reply, attach an existing workspace PNG or JPEG on a standalone MEDIA:./relative-name.png line in the final response. Do not use an absolute path or Markdown link."
	}
	return prompt.WithGuidance(prompt.Append, prompt.Model{Provider: c.LLM.Provider, Name: c.EffectiveModel(role.ID)},
		prompt.Capabilities{ToolsEnabled: toolsOn, History: true, Streaming: true, Cancellation: true}, guidance)
}

func conversationPrompt(c config.Config) prompt.Plan {
	return conversationRolePrompt(c, config.DefaultRoleID)
}

// Policy files are derived installation artifacts in the protected chat runtime.
// Failure disables only this optional plugin; the native conversation still runs.
func prepareConversationPrompt(c config.Config, root string) (prompt.Plan, bool) {
	plan := conversationRolePrompt(c, config.DefaultRoleID)
	plan.Instance = model.ID()
	roles := effectiveRoles(c)
	if len(roles) > 0 {
		plan.Roles = make(map[string]prompt.RolePlan, len(roles))
		for _, role := range roles {
			if role.Archived {
				continue
			}
			rp := conversationRolePrompt(c, role.ID)
			plan.Roles[role.ID] = prompt.RolePlan{
				Application: rp.Application,
				Text:        rp.Text,
				Digest:      rp.Digest,
			}
		}
	}
	if err := installChatAssets(chatPromptFiles, "promptplugin", filepath.Join(root, "prompt-plugin")); err != nil {
		return plan, false
	}
	data, err := json.Marshal(plan)
	if err != nil || config.AtomicFile(filepath.Join(root, "prompt-policy.json"), data, 0600) != nil {
		return plan, false
	}
	return plan, true
}

func configureConversationPrompt(value map[string]any, root string, enabled bool) {
	if !enabled {
		return
	}
	plugins := value["plugins"].(map[string]any)
	plugins["allow"] = append(plugins["allow"].([]string), chatPromptPlugin)
	plugins["load"].(map[string]any)["paths"] = append(plugins["load"].(map[string]any)["paths"].([]string), filepath.Join(root, "prompt-plugin"))
	plugins["entries"].(map[string]any)[chatPromptPlugin] = map[string]any{"enabled": true,
		"hooks": map[string]any{"allowConversationAccess": true, "allowPromptInjection": true},
		"config": map[string]any{
			"policyPath":      filepath.Join(root, "prompt-policy.json"),
			"roleMapPath":     filepath.Join(root, "role-map.json"),
			"rolePromptsPath": filepath.Join(root, "role-prompts.json"),
		}}
}
