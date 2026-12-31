package app

import (
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/workers"
)

// workerContextSourceInput is strictly decoded as a non-pointer struct so that
// omitting context_source preserves default behavior while explicit null, {},
// unknown fields, or wrong types fail identically across CLI and MCP.
type workerContextSourceInput struct {
	Mode            automation.OptionalString `json:"mode" enum:"none,caller_session,worker" description:"Point-in-time context sharing mode: \"none\" (default), \"caller_session\" (snapshot calling harness conversation), or \"worker\" (snapshot a same-workspace worker's completed turns)"`
	SourceHarness   automation.OptionalString `json:"source_harness,omitempty,omitzero" enum:"antigravity,codex,claude-code" description:"Source harness ID (required for local full-access caller_session without --caller; for managed callers must match caller identity when specified)"`
	SourceSessionID automation.OptionalString `json:"source_session_id,omitempty,omitzero" description:"Explicit source native session/conversation ID (required for local full-access caller_session without a verified session hint; for managed callers must match the verified session)"`
	SourceWorkerID  automation.OptionalString `json:"source_worker_id,omitempty,omitzero" description:"Same-workspace source worker_id (required when mode is \"worker\"; mutually exclusive with source_harness/source_session_id)"`
	MaxBytes        automation.OptionalInt    `json:"max_bytes,omitempty,omitzero" description:"Maximum UTF-8 bytes for the frozen XML context snapshot (4096..131072, default 65536)"`
}

func (c workerContextSourceInput) IsZero() bool {
	return !c.Mode.Set && !c.SourceHarness.Set && !c.SourceSessionID.Set && !c.SourceWorkerID.Set && !c.MaxBytes.Set
}

func resolveWorkerContextSource(call automation.Call, v workerCreateInput) (*workers.ContextSourceSpec, error) {
	cs := v.ContextSource
	if cs.IsZero() {
		return nil, nil
	}
	if !cs.Mode.Set {
		return nil, automation.Fail("invalid_parameters", "context_source.mode is required")
	}
	switch cs.Mode.Value {
	case contexts.ModeNone:
		if cs.SourceHarness.Set || cs.SourceSessionID.Set || cs.SourceWorkerID.Set || cs.MaxBytes.Set {
			return nil, automation.Fail("invalid_parameters", "context_source subfields cannot be set when mode is \"none\"")
		}
		return nil, nil
	case contexts.ModeWorker:
		return resolveWorkerModeContextSource(call, cs)
	case contexts.ModeCallerSession:
		return resolveCallerSessionContextSource(call, cs)
	default:
		return nil, automation.Fail("invalid_parameters", "context_source.mode must be \"none\", \"caller_session\", or \"worker\"")
	}
}

func resolveContextMaxBytes(opt automation.OptionalInt) (int, error) {
	return optionalIntRange(opt, "context_source.max_bytes", contexts.DefaultMaxBytes, contexts.MinMaxBytes, contexts.MaxSnapshotBytes)
}

func resolveWorkerModeContextSource(call automation.Call, cs workerContextSourceInput) (*workers.ContextSourceSpec, error) {
	if cs.SourceHarness.Set || cs.SourceSessionID.Set {
		return nil, automation.Fail("invalid_parameters", "source_harness and source_session_id cannot be used when context_source.mode is \"worker\"")
	}
	if !cs.SourceWorkerID.Set || strings.TrimSpace(cs.SourceWorkerID.Value) == "" {
		return nil, automation.Fail("invalid_parameters", "context_source.source_worker_id is required when mode is \"worker\"")
	}
	srcWorkerID := strings.TrimSpace(cs.SourceWorkerID.Value)
	maxBytes, err := resolveContextMaxBytes(cs.MaxBytes)
	if err != nil {
		return nil, err
	}
	if !call.Principal.Role("read") {
		return nil, automation.Fail("forbidden", "Reading source worker context requires the read role")
	}
	if err := call.Principal.Require("workers", srcWorkerID); err != nil {
		return nil, err
	}
	return &workers.ContextSourceSpec{
		Mode:           contexts.ModeWorker,
		SourceWorkerID: srcWorkerID,
		MaxBytes:       maxBytes,
	}, nil
}

func resolveCallerSessionContextSource(call automation.Call, cs workerContextSourceInput) (*workers.ContextSourceSpec, error) {
	if cs.SourceWorkerID.Set {
		return nil, automation.Fail("invalid_parameters", "source_worker_id cannot be used when context_source.mode is \"caller_session\"")
	}
	maxBytes, err := resolveContextMaxBytes(cs.MaxBytes)
	if err != nil {
		return nil, err
	}
	reqHarness := ""
	var reqCaps harnesses.Capabilities
	if cs.SourceHarness.Set {
		reqHarness = cs.SourceHarness.Value
		if reqHarness == "" || strings.TrimSpace(reqHarness) != reqHarness {
			return nil, automation.Fail("invalid_parameters", "context_source.source_harness must be a valid harness ID")
		}
		caps, ok := harnesses.StaticCapabilities(reqHarness)
		if !ok {
			return nil, automation.Fail("invalid_parameters", "Unknown context_source.source_harness")
		}
		reqCaps = caps
	}
	reqSID := ""
	if cs.SourceSessionID.Set {
		reqSID = strings.TrimSpace(cs.SourceSessionID.Value)
		if reqSID == "" {
			return nil, automation.Fail("invalid_parameters", "context_source.source_session_id cannot be empty")
		}
	}

	// Managed caller path: bind strictly to caller's verified identity and SourceHint.
	if callerID := strings.TrimSpace(call.Principal.CallerID); callerID != "" {
		if call.Principal.CollabCallerEpoch == 0 {
			return nil, automation.Fail("unauthorized", "Caller collaboration epoch is missing")
		}
		if reqHarness != "" && reqHarness != callerID {
			return nil, automation.Fail("forbidden", "Managed callers may only share context from their own harness")
		}
		caps, ok := harnesses.StaticCapabilities(callerID)
		if !ok || !caps.SupportsContextSource {
			return nil, automation.Fail("unsupported_context_source", "Calling harness does not support context extraction on this platform")
		}
		if call.SourceHint == nil || strings.TrimSpace(call.SourceHint.SessionID) == "" {
			return nil, automation.Fail("source_session_unverified", "Verified calling session identity is missing; refusing ambiguous host scan")
		}
		verifiedSID := strings.TrimSpace(call.SourceHint.SessionID)
		if reqSID != "" && reqSID != verifiedSID {
			return nil, automation.Fail("source_session_mismatch", "Requested source_session_id does not match the verified calling session")
		}
		return &workers.ContextSourceSpec{
			Mode:            contexts.ModeCallerSession,
			SourceHarness:   callerID,
			SourceSessionID: verifiedSID,
			SourceTurnID:    strings.TrimSpace(call.SourceHint.TurnID),
			SourceCallID:    strings.TrimSpace(call.SourceHint.CallID),
			MaxBytes:        maxBytes,
		}, nil
	}

	// Local full-access path (no --caller): require explicit source_harness + source_session_id.
	if reqHarness == "" || reqSID == "" {
		return nil, automation.Fail("source_session_unverified", "Explicit context_source.source_harness and context_source.source_session_id are required without a managed caller session")
	}
	if !reqCaps.SupportsContextSource {
		return nil, automation.Fail("unsupported_context_source", "Requested source_harness does not support context extraction on this platform")
	}
	return &workers.ContextSourceSpec{
		Mode:            contexts.ModeCallerSession,
		SourceHarness:   reqHarness,
		SourceSessionID: reqSID,
		MaxBytes:        maxBytes,
	}, nil
}

func buildWorkerCreateReceiptSummary(w workers.Worker, ctxSum *workers.CreateContextSummary) map[string]any {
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
	if ctxSum != nil {
		cp := *ctxSum
		out["context_snapshot"] = &cp
	}
	return out
}

func compactContextSnapshotView(v *workers.ContextSnapshotView) *workers.ContextSnapshotView {
	if v == nil {
		return nil
	}
	return &workers.ContextSnapshotView{
		SnapshotID:         v.SnapshotID,
		Status:             v.Status,
		SourceHarness:      v.SourceHarness,
		SourceWindows:      v.SourceWindows,
		CompactionMode:     v.CompactionMode,
		TurnsIncluded:      v.TurnsIncluded,
		TurnsOmitted:       v.TurnsOmitted,
		SourceTurnsExpired: v.SourceTurnsExpired,
		ByteLen:            v.ByteLen,
		BodyPurged:         v.BodyPurged,
		Truncated:          v.Truncated,
		BudgetVersion:      v.BudgetVersion,
		AttemptTurnID:      v.AttemptTurnID,
		DeliveredTurnID:    v.DeliveredTurnID,
		DeliveredAt:        v.DeliveredAt,
		FrozenAt:           v.FrozenAt,
		ExpiresAt:          v.ExpiresAt,
		Hint:               v.Hint,
	}
}
