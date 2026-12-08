package localcommands

// HistoryAvailable reports whether this registry can use persisted summaries.
func (r *Registry) HistoryAvailable() bool {
	return r.runsConfigured && r.managed != nil && r.managed.history != nil && !r.managed.historyFailed.Load()
}

// LiveRun observes the active map without falling back to persisted details.
func (r *Registry) LiveRun(commandID, runID string) *RunRecord {
	return r.managed.liveRun(commandID, runID)
}

func (m *RunManager) liveRun(commandID, runID string) *RunRecord {
	if m == nil || runID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	run := m.runs[runID]
	if run == nil || run.record.Command.ID != commandID {
		return nil
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if !run.busy || run.record.Phase == "finished" {
		return nil
	}
	record := m.snapshotLocked(run)
	return &record
}

func (r *Registry) CatalogRunsAvailable() bool { return r.runsConfigured }
