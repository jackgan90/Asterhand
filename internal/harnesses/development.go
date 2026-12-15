package harnesses

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

// WorkerConfirmation is returned before any change is committed. The web
// client can acknowledge the displayed names when retrying the same change.
type WorkerConfirmation struct {
	*i18n.KeyedError
	Nodes []string
}

func workerOnlyPolicy(id string, p HarnessPolicy) HarnessPolicy {
	return HarnessPolicy{
		ID: id, ManualPath: p.ManualPath,
		CollabWorkerEnabled: p.CollabWorkerEnabled,
		AllowWorkspaceWrite: p.AllowWorkspaceWrite,
	}
}

func (s *Service) capabilities(id string) Capabilities {
	caps, _ := StaticCapabilities(id)
	if s.isolated {
		caps.CallerManaged = false
		caps.SupportsCaller = false
	}
	return caps
}

// Called with s.mu held. Serialize the check AND the atomic replacement of
// harnesses.json so simultaneous enables cannot both observe an empty group.
// Release the group lock before callbacks, version probes or user confirmation.
func (s *Service) savePolicyLocked(next State, in UpdatePolicyInput) error {
	if !s.isolated {
		return s.saveStateLocked(next)
	}
	unlock, err := devnodes.TryLockGroup()
	if err != nil {
		return err
	}
	defer unlock()
	id := in.HarnessID
	if !s.state.Harnesses[id].CollabWorkerEnabled && next.Harnesses[id].CollabWorkerEnabled {
		nodes, err := enabledDevelopmentNodes(id)
		if err != nil {
			return err
		}
		if len(nodes) > 0 && !slices.Equal(nodes, in.ConfirmedNodes) {
			return &WorkerConfirmation{
				KeyedError: i18n.Err("err.devnodes.worker_confirmation"),
				Nodes:      nodes,
			}
		}
	}
	return s.saveStateLocked(next)
}

// Use persisted switches, including stopped instances. Never inspect the
// external clients' accounts, credentials, or user-level MCP configuration.
func enabledDevelopmentNodes(id string) ([]string, error) {
	var enabled []string
	for _, peer := range devnodes.Candidates() {
		data, err := os.ReadFile(filepath.Join(peer.Home, "harnesses.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var settings struct {
			Schema    int `json:"schema"`
			Harnesses map[string]struct {
				Enabled bool `json:"collab_worker_enabled"`
			} `json:"harnesses"`
		}
		if err != nil || json.Unmarshal(data, &settings) != nil || settings.Schema > 1 || settings.Harnesses == nil {
			return nil, i18n.Err("err.devnodes.worker_check")
		}
		if settings.Harnesses[id].Enabled {
			enabled = append(enabled, peer.Name)
		}
	}
	return enabled, nil
}
