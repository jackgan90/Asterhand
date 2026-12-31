package workers

import "strings"

func workerOpSummary(w Worker) map[string]any {
	out := map[string]any{
		"worker_id":               w.ID,
		"workspace_id":            w.WorkspaceID,
		"alias":                   w.Alias,
		"state":                   w.State,
		"approval_mode":           w.ApprovalMode,
		"effective_approval_mode": w.EffectiveApprovalMode,
		"memory_mode":             w.MemoryMode,
	}
	if w.ServiceTier != "" {
		out["service_tier"] = w.ServiceTier
	}
	return out
}

func turnOpSummary(t Turn) map[string]any {
	out := map[string]any{"worker_id": t.WorkerID, "turn_id": t.ID, "workspace_id": t.WorkspaceID, "state": t.State}
	if t.ContextNotice != "" {
		out["context_notice"] = t.ContextNotice
	}
	if t.ServiceTier != "" {
		out["service_tier"] = t.ServiceTier
	}
	return out
}

func dedupKey(key, fallback string) string {
	if key != "" {
		return key
	}
	return fallback
}

func legacyWorkerMatchesActor(w Worker, actor, target string) bool {
	if target != "" && w.HarnessID != target {
		return false
	}
	return w.ActorID != "" && w.ActorID == actor
}

func legacyTurnMatchesActor(t Turn, actor, target string) bool {
	if target != "" && t.WorkerID != target {
		return false
	}
	if t.ActorID != "" {
		return t.ActorID == actor
	}
	if strings.HasPrefix(actor, "harness:") {
		expected := strings.TrimPrefix(actor, "harness:")
		return expected != "" && t.CallerID == expected
	}
	return false
}
