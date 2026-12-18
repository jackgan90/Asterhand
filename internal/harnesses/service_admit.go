package harnesses

import (
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/automation"
)

func (s *Service) effectiveMaxAccessMode() string {
	if AccessModeRank(s.MaxAccessMode) > 0 {
		return s.MaxAccessMode
	}
	return AccessWorkspaceWrite
}

// ResolveWorkspace validates any local project directory against the built-in
// sensitive-path denylist, checks access_mode against the node's cap, and
// derives a deterministic per-project workspace identity without manual registration.
func (s *Service) ResolveWorkspace(rawPath, requestedAccess string) (DelegatedWorkspace, string, error) {
	if AccessModeRank(requestedAccess) == 0 {
		return DelegatedWorkspace{}, "", automation.Fail("invalid_parameters", "access_mode must be read_only or workspace_write")
	}
	maxMode := s.effectiveMaxAccessMode()
	if AccessModeRank(requestedAccess) > AccessModeRank(maxMode) {
		return DelegatedWorkspace{}, "", automation.Fail("unsupported_access_mode", "Requested access_mode is not enabled on this node")
	}
	canon, err := ValidateWorkspacePath(rawPath, s.home)
	if err != nil {
		return DelegatedWorkspace{}, "", err
	}
	ws := DelegatedWorkspace{
		ID:            DeriveWorkspaceID(canon),
		Name:          filepath.Base(canon),
		RootPath:      canon,
		MaxAccessMode: maxMode,
	}
	return ws, canon, nil
}

// WithCollabPolicyAdmit invokes fn synchronously while holding the harnesses
// policy read lock so callers can atomically verify both caller and target
// worker authorization, credential presence, and epochs with zero I/O.
func (s *Service) WithCollabPolicyAdmit(callerID, workerHarnessID string, fn func(CollabPolicySnapshot) error) error {
	if fn == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var snap CollabPolicySnapshot
	if callerID != "" {
		cp := s.state.Harnesses[callerID]
		snap.CallerEnabled = cp.CollabCallerEnabled
		snap.CallerCredActive = cp.CredentialHash != ""
		snap.CollabCallerEpoch = readEpochLocked(s.collabCallerEpochs, callerID)
	}
	if workerHarnessID != "" {
		wp := s.state.Harnesses[workerHarnessID]
		snap.WorkerEnabled = wp.CollabWorkerEnabled
		snap.AllowWorkspaceWrite = wp.AllowWorkspaceWrite
		snap.WorkerManualPath = wp.ManualPath
		snap.WorkerEpoch = readEpochLocked(s.workerEpochs, workerHarnessID)
		snap.WorkerDisableEpoch = readEpochLocked(s.workerDisableEpochs, workerHarnessID)
		snap.WorkerWriteEpoch = readEpochLocked(s.workerWriteEpochs, workerHarnessID)
	}
	return fn(snap)
}

func (s *Service) IsWorkerEnabled(harnessID string) (bool, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.state.Harnesses[harnessID]
	if !ok || !p.CollabWorkerEnabled {
		return false, ""
	}
	exe, found := s.resolveExecutable(harnessID, p.ManualPath)
	if !found {
		return true, ""
	}
	return true, exe
}

// WithWorkerPolicySnapshot invokes fn synchronously while holding the harnesses
// policy read lock so callers can atomically verify authorization, ManualPath,
// and worker epoch alongside an action without releasing the lock in between.
func (s *Service) WithWorkerPolicySnapshot(harnessID string, fn func(WorkerPolicySnapshot) error) error {
	if fn == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.state.Harnesses[harnessID]
	return fn(WorkerPolicySnapshot{
		Enabled:             p.CollabWorkerEnabled,
		AllowWorkspaceWrite: p.AllowWorkspaceWrite,
		ManualPath:          p.ManualPath,
		Epoch:               readEpochLocked(s.workerEpochs, harnessID),
	})
}

// WithWorkerPolicyAdmit invokes fn synchronously while holding the harnesses
// policy read lock so callers can atomically verify authorization and epoch.
func (s *Service) WithWorkerPolicyAdmit(harnessID string, fn func(enabled bool, epoch uint64) error) error {
	if fn == nil {
		return nil
	}
	return s.WithWorkerPolicySnapshot(harnessID, func(snap WorkerPolicySnapshot) error {
		return fn(snap.Enabled, snap.Epoch)
	})
}

// ResolveWorkerExecutable resolves the target harness executable from a captured
// ManualPath snapshot without holding the policy mutex during filesystem I/O.
func (s *Service) ResolveWorkerExecutable(harnessID, manualPath string) (string, bool) {
	return s.resolveExecutable(harnessID, manualPath)
}

// IsWorkerAccessEnabled checks both worker authorization and per-harness
// workspace_write opt-in, returning the resolved executable path when allowed.
func (s *Service) IsWorkerAccessEnabled(harnessID, accessMode string) (string, error) {
	s.mu.RLock()
	p, ok := s.state.Harnesses[harnessID]
	s.mu.RUnlock()
	if !ok || !p.CollabWorkerEnabled {
		return "", automation.Fail("forbidden", "Target harness worker authorization is disabled")
	}
	if accessMode == AccessWorkspaceWrite && !p.AllowWorkspaceWrite {
		return "", automation.Fail("forbidden", "Workspace write mode is not enabled for this harness")
	}
	exe, found := s.resolveExecutable(harnessID, p.ManualPath)
	if !found {
		return "", nil
	}
	return exe, nil
}
