package executor

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestDefaultToolPolicyReachesRuntimeConfiguration(t *testing.T) {
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		c := manager.Get()
		if !enabled {
			c.Roles[0].Tools = config.RoleToolPolicy{Enabled: false, Revision: "user-disabled"}
			if err := manager.Save(c); err != nil {
				t.Fatal(err)
			}
			c = manager.Get()
		}
		root := t.TempDir()
		_, promptEnabled := prepareConversationPrompt(c, root)
		if !promptEnabled {
			t.Fatal("prompt setup failed")
		}
		access := &workspace.Transport{URL: "http://127.0.0.1:1234", Token: "fixture"}
		data, err := conversationConfig(c, openClawOptions{}, providerBridge{}, root, 12345, promptEnabled, access)
		if err != nil {
			t.Fatal(err)
		}
		var settings struct {
			Agents struct {
				Ownership string `json:"ownership"`
				Entries   map[string]struct {
					Tools struct{ Allow, Deny []string }
				} `json:"entries"`
			} `json:"agents"`
			Tools   struct{ Allow, Deny []string }
			Plugins struct {
				Entries map[string]struct {
					Config struct{ ToolsAllow []string }
				}
			}
		}
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
		if settings.Agents.Ownership != "explicit" {
			t.Fatalf("expected explicit agents.ownership, got %q", settings.Agents.Ownership)
		}
		mainEntry := settings.Agents.Entries["main"]
		if enabled {
			if len(settings.Tools.Allow) != 0 {
				t.Fatalf("top-level tools.allow must stay unset in multi-agent Gateways, got %v", settings.Tools.Allow)
			}
			if !reflect.DeepEqual(mainEntry.Tools.Allow, nativeWorkspaceTools()) || !reflect.DeepEqual(settings.Plugins.Entries[chatPromptPlugin].Config.ToolsAllow, nativeWorkspaceTools()) {
				t.Fatal("default tools differ between runtime and prompt policy")
			}
		} else if len(settings.Tools.Allow) != 0 || !reflect.DeepEqual(settings.Tools.Deny, []string{"*"}) || !reflect.DeepEqual(mainEntry.Tools.Deny, []string{"*"}) || len(settings.Plugins.Entries[chatPromptPlugin].Config.ToolsAllow) != 0 {
			t.Fatal("explicitly disabled tools remain exposed")
		}
	}
}
