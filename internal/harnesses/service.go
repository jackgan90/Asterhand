package harnesses

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
)

type codexObserveCache struct {
	exe        string
	observed   string
	observedAt time.Time
}

type Service struct {
	home       string
	executable string
	isolated   bool
	// Override paths/runners for isolated tests.
	AntigravityConfigPath string
	ClaudeConfigPath      string
	CmdRunner             CommandRunner
	DisableVersionProbe   bool
	// MaxAccessMode caps allowed worker access mode (defaults to workspace_write in M2).
	MaxAccessMode       string
	OnRevokeWorker      func(harnessID string)
	OnRevokeWorkerWrite func(harnessID string, newWriteEpoch uint64)
	OnRevokeCaller      func(callerID string, newEpoch uint64)

	mu                  sync.RWMutex
	state               State
	workerEpochs        map[string]uint64
	workerDisableEpochs map[string]uint64
	workerWriteEpochs   map[string]uint64
	collabCallerEpochs  map[string]uint64
	now                 func() time.Time
	saveFile            func(path string, data []byte) error
	cacheMu             sync.Mutex
	versionCache        map[string]versionCacheEntry
	codexObs            codexObserveCache
}

func Open(home, executable string) (*Service, error) {
	absHome, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	s := &Service{
		home:                absHome,
		executable:          executable,
		workerEpochs:        map[string]uint64{},
		workerDisableEpochs: map[string]uint64{},
		workerWriteEpochs:   map[string]uint64{},
		collabCallerEpochs:  map[string]uint64{},
		now:                 time.Now,
		saveFile: func(path string, data []byte) error {
			return config.AtomicFile(path, data, 0600)
		},
	}
	for _, id := range KnownHarnessIDs() {
		s.workerEpochs[id] = 1
		s.workerDisableEpochs[id] = 1
		s.workerWriteEpochs[id] = 1
		s.collabCallerEpochs[id] = 1
	}
	if _, development := devnodes.Current(); development {
		// Development instances may launch workers but never own user MCP entries.
		s.isolated, s.executable = true, ""
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) statePath() string { return filepath.Join(s.home, "harnesses.json") }
func (s *Service) callerTokenPath(harnessID string) string {
	return filepath.Join(s.home, "harness-callers", harnessID+".token")
}

func (s *Service) load() error {
	b, err := os.ReadFile(s.statePath())
	if errors.Is(err, os.ErrNotExist) {
		s.state = defaultState()
		return nil
	}
	if err != nil {
		return err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return err
	}
	if st.Schema > 1 {
		return core.Fail("configuration", "Newer harnesses configuration schema is unsupported")
	}
	if st.Schema == 0 {
		st.Schema = 1
	}
	if st.Revision == "" {
		st.Revision = model.ID()
	}
	if st.Harnesses == nil {
		st.Harnesses = map[string]HarnessPolicy{}
	}
	for _, id := range KnownHarnessIDs() {
		p, ok := st.Harnesses[id]
		if !ok {
			p = HarnessPolicy{ID: id}
		}
		if s.isolated {
			p = workerOnlyPolicy(id, p)
		}
		if caps, _ := StaticCapabilities(id); !caps.SupportsWorker {
			p.CollabWorkerEnabled = false
			p.AllowWorkspaceWrite = false
		}
		st.Harnesses[id] = p
	}
	s.state = st
	return nil
}

func defaultState() State {
	hm := map[string]HarnessPolicy{}
	for _, id := range KnownHarnessIDs() {
		hm[id] = HarnessPolicy{ID: id}
	}
	return State{Schema: 1, Revision: model.ID(), Harnesses: hm}
}

func (s *Service) saveLocked() error {
	next := s.state
	next.Revision = model.ID()
	if err := s.saveStateLocked(next); err != nil {
		return err
	}
	s.state = next
	return nil
}

func (s *Service) saveStateLocked(st State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if s.saveFile != nil {
		return s.saveFile(s.statePath(), b)
	}
	return config.AtomicFile(s.statePath(), b, 0600)
}

func (s *Service) cloneStateWithPolicyLocked(harnessID string, p HarnessPolicy) State {
	harnessesCopy := make(map[string]HarnessPolicy, len(s.state.Harnesses)+1)
	for k, v := range s.state.Harnesses {
		harnessesCopy[k] = v
	}
	harnessesCopy[harnessID] = p
	nextState := s.state
	nextState.Revision = model.ID()
	nextState.Harnesses = harnessesCopy
	return nextState
}

func readEpochLocked(epochs map[string]uint64, harnessID string) uint64 {
	if e := epochs[harnessID]; e != 0 {
		return e
	}
	return 1
}

func bumpEpochLocked(epochs *map[string]uint64, harnessID string) uint64 {
	if *epochs == nil {
		*epochs = map[string]uint64{}
	}
	if (*epochs)[harnessID] == 0 {
		(*epochs)[harnessID] = 1
	}
	(*epochs)[harnessID]++
	return (*epochs)[harnessID]
}

func (s *Service) bumpCollabCallerEpochLocked(harnessID string) uint64 {
	return bumpEpochLocked(&s.collabCallerEpochs, harnessID)
}

type UpdatePolicyInput struct {
	HarnessID           string   `json:"harness_id"`
	ExpectedRevision    string   `json:"expected_revision,omitempty"`
	GeneralToolsEnabled *bool    `json:"general_tools_enabled,omitempty"`
	CollabCallerEnabled *bool    `json:"collab_caller_enabled,omitempty"`
	DesktopPanelEnabled *bool    `json:"desktop_panel_enabled,omitempty"`
	CollabWorkerEnabled *bool    `json:"collab_worker_enabled,omitempty"`
	AllowWorkspaceWrite *bool    `json:"allow_workspace_write,omitempty"`
	ManualPath          *string  `json:"manual_path,omitempty"`
	ReconcileMCP        bool     `json:"reconcile_mcp,omitempty"`
	TakeOverConflict    bool     `json:"take_over_conflict,omitempty"`
	ConfirmedNodes      []string `json:"confirmed_nodes,omitempty"`
}

func (s *Service) UpdatePolicy(in UpdatePolicyInput) (StatusView, error) {
	return devnodes.RetryGroup(context.Background(), func() (StatusView, error) {
		return s.updatePolicy(in)
	})
}

func applyPolicyPatch(p *HarnessPolicy, caps Capabilities, in UpdatePolicyInput) error {
	if in.GeneralToolsEnabled != nil {
		p.GeneralToolsEnabled = *in.GeneralToolsEnabled
	}
	if in.CollabCallerEnabled != nil {
		p.CollabCallerEnabled = *in.CollabCallerEnabled
	}
	if in.DesktopPanelEnabled != nil {
		if !caps.SupportsDesktopPanel {
			return core.Fail("invalid_parameters", "desktop_panel_enabled is not supported for this harness")
		}
		p.DesktopPanelEnabled = *in.DesktopPanelEnabled
	}
	if in.CollabWorkerEnabled != nil {
		if *in.CollabWorkerEnabled && !caps.SupportsWorker {
			return core.Fail("unsupported_worker", "This harness cannot act as a managed worker")
		}
		p.CollabWorkerEnabled = *in.CollabWorkerEnabled
	}
	if in.AllowWorkspaceWrite != nil {
		if *in.AllowWorkspaceWrite && !caps.SupportsWorker {
			return core.Fail("unsupported_worker", "This harness cannot act as a managed worker")
		}
		p.AllowWorkspaceWrite = *in.AllowWorkspaceWrite
	}
	if in.ManualPath != nil {
		p.ManualPath = strings.TrimSpace(*in.ManualPath)
	}
	return nil
}

func (s *Service) updatePolicy(in UpdatePolicyInput) (StatusView, error) {
	if s.isolated && (in.GeneralToolsEnabled != nil || in.CollabCallerEnabled != nil || in.DesktopPanelEnabled != nil || in.ReconcileMCP || in.TakeOverConflict) {
		return StatusView{}, i18n.Err("err.devnodes.user_settings")
	}
	caps, ok := StaticCapabilities(in.HarnessID)
	if !ok {
		return StatusView{}, core.Fail("invalid_parameters", "Unknown harness_id")
	}
	s.mu.Lock()
	if in.ExpectedRevision != "" && in.ExpectedRevision != s.state.Revision {
		s.mu.Unlock()
		return StatusView{}, &core.Error{Code: "revision_conflict", MessageKey: "err.harnesses.revision_conflict"}
	}
	p := s.state.Harnesses[in.HarnessID]
	wasCollabCaller := p.CollabCallerEnabled
	wasCred := p.CredentialHash != ""
	wasWorker := p.CollabWorkerEnabled
	wasWrite := p.AllowWorkspaceWrite
	wasPath := p.ManualPath
	if err := applyPolicyPatch(&p, caps, in); err != nil {
		s.mu.Unlock()
		return StatusView{}, err
	}

	mcpDesired := p.GeneralToolsEnabled || p.CollabCallerEnabled
	issuedNewCred := false
	revokeCredFile := false
	if mcpDesired && p.CredentialHash == "" {
		if err := s.issueCredentialLocked(&p); err != nil {
			s.mu.Unlock()
			return StatusView{}, err
		}
		issuedNewCred = true
	} else if !mcpDesired && p.CredentialHash != "" {
		p.CredentialHash = ""
		p.CredentialIssuedAt = time.Time{}
		revokeCredFile = true
	}

	nextState := s.cloneStateWithPolicyLocked(in.HarnessID, p)
	if err := s.savePolicyLocked(nextState, in); err != nil {
		if issuedNewCred {
			_ = os.Remove(s.callerTokenPath(p.ID))
		}
		s.mu.Unlock()
		return StatusView{}, err
	}
	s.state = nextState
	if revokeCredFile {
		_ = os.Remove(s.callerTokenPath(p.ID))
	}
	if (wasWorker && !p.CollabWorkerEnabled) || wasPath != p.ManualPath {
		bumpEpochLocked(&s.workerEpochs, in.HarnessID)
	}
	if wasWorker && !p.CollabWorkerEnabled {
		bumpEpochLocked(&s.workerDisableEpochs, in.HarnessID)
	}
	var newWriteEpoch uint64
	if wasWrite && !p.AllowWorkspaceWrite {
		newWriteEpoch = bumpEpochLocked(&s.workerWriteEpochs, in.HarnessID)
	}
	callerEpochBumped := false
	var newCallerEpoch uint64
	if (wasCollabCaller && !p.CollabCallerEnabled) || (!mcpDesired && wasCred) || issuedNewCred {
		newCallerEpoch = s.bumpCollabCallerEpochLocked(in.HarnessID)
		callerEpochBumped = true
	}
	revokeWorkerCB := s.OnRevokeWorker
	revokeWriteCB := s.OnRevokeWorkerWrite
	revokeCallerCB := s.OnRevokeCaller
	s.mu.Unlock()

	if wasWorker && !p.CollabWorkerEnabled && revokeWorkerCB != nil {
		revokeWorkerCB(in.HarnessID)
	} else if wasWrite && !p.AllowWorkspaceWrite && revokeWriteCB != nil {
		revokeWriteCB(in.HarnessID, newWriteEpoch)
	}
	if callerEpochBumped && revokeCallerCB != nil {
		revokeCallerCB(in.HarnessID, newCallerEpoch)
	}

	if in.ReconcileMCP && caps.CallerManaged && s.executable != "" {
		s.reconcileHarnessMCP(in.HarnessID, p.ManualPath, mcpDesired, in.TakeOverConflict)
	}

	return s.Status(), nil
}
