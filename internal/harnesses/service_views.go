package harnesses

func (s *Service) snapshotPolicies() (string, map[string]HarnessPolicy) {
	s.mu.RLock()
	rev := s.state.Revision
	policies := make(map[string]HarnessPolicy, len(s.state.Harnesses))
	for k, v := range s.state.Harnesses {
		policies[k] = v
	}
	s.mu.RUnlock()
	return rev, policies
}

func (s *Service) Status() StatusView {
	rev, policies := s.snapshotPolicies()
	views := make([]HarnessView, 0, len(KnownHarnessIDs()))
	for _, id := range KnownHarnessIDs() {
		views = append(views, s.buildHarnessView(id, policies[id]))
	}
	return StatusView{Revision: rev, Harnesses: views}
}

func (s *Service) Get(harnessID string) (HarnessView, bool) {
	if _, ok := StaticCapabilities(harnessID); !ok {
		return HarnessView{}, false
	}
	s.mu.RLock()
	p := s.state.Harnesses[harnessID]
	s.mu.RUnlock()
	return s.buildHarnessView(harnessID, p), true
}

func (s *Service) buildHarnessView(id string, p HarnessPolicy) HarnessView {
	caps := s.capabilities(id)
	exe, detected := s.resolveExecutable(id, p.ManualPath)
	ver := ""
	if detected {
		ver = s.probeVersion(id, exe)
	}
	observed, mcpPath := s.observeHarnessMCP(id, p, exe, detected)
	return HarnessView{
		ID:                     id,
		Capabilities:           caps,
		Detected:               detected,
		Version:                ver,
		ExecutablePath:         exe,
		ManualPath:             p.ManualPath,
		GeneralToolsEnabled:    p.GeneralToolsEnabled,
		CollabCallerEnabled:    p.CollabCallerEnabled,
		DesktopPanelEnabled:    p.DesktopPanelEnabled,
		CollabWorkerEnabled:    p.CollabWorkerEnabled,
		AllowWorkspaceWrite:    p.AllowWorkspaceWrite,
		CallerCredentialActive: p.CredentialHash != "",
		MCPDesired:             p.GeneralToolsEnabled || p.CollabCallerEnabled,
		MCPObserved:            observed,
		MCPConfigPath:          mcpPath,
		LastReconcileError:     p.LastReconcileError,
	}
}

// WorkerViews projects policy and executable detection without synchronous CLI
// version probes or MCP configuration reads.
func (s *Service) WorkerViews() StatusView {
	revision, policies := s.snapshotPolicies()
	views := make([]HarnessView, 0, len(KnownHarnessIDs()))
	for _, id := range KnownHarnessIDs() {
		p := policies[id]
		caps := s.capabilities(id)
		exe, detected := s.resolveExecutable(id, p.ManualPath)
		views = append(views, HarnessView{
			ID:                  id,
			Capabilities:        caps,
			Detected:            detected,
			ExecutablePath:      exe,
			ManualPath:          p.ManualPath,
			GeneralToolsEnabled: p.GeneralToolsEnabled,
			CollabCallerEnabled: p.CollabCallerEnabled,
			CollabWorkerEnabled: p.CollabWorkerEnabled,
			AllowWorkspaceWrite: p.AllowWorkspaceWrite,
		})
	}
	return StatusView{Revision: revision, Harnesses: views}
}
