//go:build windows

package launch

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/config"
)

func TestLaunchAndActivateLargeRoleConfig(t *testing.T) {
	home := t.TempDir()
	_, runtime := statusFixture(t, home, healthy)
	writeJSON(t, filepath.Join(home, "runtime.json"), runtime)
	cfg := config.Config{ConfigVersion: config.CurrentConfigVersion, NodeID: "test-node"}
	for i := range 17 {
		cfg.Roles = append(cfg.Roles, config.RoleConfig{
			ID: fmt.Sprintf("r_%016x", i), Name: fmt.Sprintf("role %d", i), Revision: "v1",
			Persona: strings.Repeat("人", config.MaxRolePersonaBytes/3),
		})
	}
	cfg.Roles[0].ID = config.DefaultRoleID
	path := filepath.Join(home, "config.json")
	writeJSON(t, path, cfg)
	if readJSON(path, &config.Config{}) == nil {
		t.Fatal("fixture must exceed the 64 KiB state limit")
	}
	if err := prepareHome(home); err != nil {
		t.Fatal(err)
	}
	var activations atomic.Int32
	listener, err := activation.Listen(home, func(activation.Target) error {
		activations.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := OpenExisting(home, ManagementWindow); err != nil || activations.Load() != 1 {
		t.Fatalf("activation failed: count=%d, err=%v", activations.Load(), err)
	}
	writeJSON(t, path, map[string]string{"node_id": cfg.NodeID, "padding": strings.Repeat("x", 1<<20)})
	if prepareHome(home) == nil || OpenExisting(home, ManagementWindow) == nil || activations.Load() != 1 {
		t.Fatal("config larger than 1 MiB reached activation")
	}
}
