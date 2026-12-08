package harnesses

// WorkerViews projects policy and executable detection without synchronous CLI
// version probes or MCP configuration reads.
func (s *Service) WorkerViews() StatusView {
	s.mu.RLock()
	policies := make(map[string]HarnessPolicy, len(s.state.Harnesses))
	for id, policy := range s.state.Harnesses {
		policies[id] = policy
	}
	revision := s.state.Revision
	s.mu.RUnlock()
	views := make([]HarnessView, 0, len(KnownHarnessIDs()))
	for _, id := range KnownHarnessIDs() {
		p := policies[id]
		caps, _ := StaticCapabilities(id)
		exe, detected := s.resolveExecutable(id, p.ManualPath)
		views = append(views, HarnessView{
			ID: id, Capabilities: caps, Detected: detected, ExecutablePath: exe, ManualPath: p.ManualPath,
			GeneralToolsEnabled: p.GeneralToolsEnabled, CollabCallerEnabled: p.CollabCallerEnabled,
			CollabWorkerEnabled: p.CollabWorkerEnabled, AllowWorkspaceWrite: p.AllowWorkspaceWrite,
		})
	}
	return StatusView{Revision: revision, Harnesses: views}
}
