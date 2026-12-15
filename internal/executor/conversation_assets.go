package executor

import (
	"embed"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
)

//go:embed chatbridge/*.mjs chatbridge/role.json
var chatBridgeFiles embed.FS

// Gateway captures each plugin in its own directory. Materialize shared
// modules there instead of shipping the source-tree re-exports.
func installChatAssets(assets embed.FS, source, destination string) error {
	if err := os.MkdirAll(destination, 0700); err != nil {
		return err
	}
	files, err := assets.ReadDir(source)
	if err != nil {
		return err
	}
	for _, file := range files {
		name := file.Name()
		fs, dir := assets, source
		if name == "role.mjs" || name == "tool-display.mjs" {
			fs, dir = chatBridgeFiles, "chatbridge"
		}
		data, err := fs.ReadFile(dir + "/" + name)
		if err != nil {
			return err
		}
		if err = config.AtomicFile(filepath.Join(destination, name), data, 0600); err != nil {
			return err
		}
	}
	if source == "chatbridge" {
		return nil
	}
	role, err := chatBridgeFiles.ReadFile("chatbridge/role.json")
	if err != nil {
		return err
	}
	return config.AtomicFile(filepath.Join(destination, "role.json"), role, 0600)
}

// Gateway media uses canonical lower-case session keys. Use the same native
// agent mapping as the bridge and the plugin that opens the memory index.
func openClawMediaSession(role, key string) (string, error) {
	if role == "" {
		role = conversation.DefaultRole
	}
	var binding struct {
		Role  string `json:"role_id"`
		Agent string `json:"agent_id"`
	}
	data, err := chatBridgeFiles.ReadFile("chatbridge/role.json")
	if err != nil || json.Unmarshal(data, &binding) != nil || role != binding.Role || binding.Agent == "" {
		return "", conversation.FailKey("binding_changed", "err.conv.runtime.binding_unavailable")
	}
	return "agent:" + binding.Agent + ":asterhand:" + strings.ToLower(key), nil
}
