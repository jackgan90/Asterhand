package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

const (
	MaxCombinedPromptTextBytes   = 192 << 10 // 192 KiB combined text cap when prepending snapshot
	MaxWireFrameBytes            = 256 << 10 // Hard wire frame cap across all adapters
	CreateMinPromptHeadroomBytes = 16 << 10  // 16 KiB minimum prompt headroom asserted at create
	WireEnvelopeReserveBytes     = 4 << 10   // 4 KiB bounded runtime dynamic envelope reserve
	maxGlobalContextExtracts     = 2
	contextExtractTimeout        = 10 * time.Second
)

// TurnWireEstimateInput holds all known turn fields measured through Go's
// standard json.Marshal encoder before create/send admission.
type TurnWireEstimateInput struct {
	HarnessID          string
	AccessMode         string
	ApprovalMode       string
	SessionAutoApprove bool
	WorkspaceRoot      string
	RoleHint           string
	FirstTurn          bool
	Model              string
	ReasoningEffort    string
	Prompt             string
}

func prependContextSnapshot(snapshotXML, userPrompt string) string {
	return strings.TrimSpace(snapshotXML) + "\n\n" + userPrompt
}

func acpRolePrefix(harnessID, roleHint string, firstTurn bool) string {
	// Antigravity injects role_hint natively via ACP _meta.antigravity.systemPrompt.append;
	// only DeepSeek Harness prepends role_hint to the first user prompt.
	if !firstTurn || harnessID != harnesses.HarnessDeepSeek {
		return ""
	}
	rh := strings.TrimSpace(roleHint)
	if rh == "" {
		return ""
	}
	return "[Role Instructions]\n" + rh + "\n\n"
}

// measureEncodedTurnPayloadBytes encodes all known turn fields using the exact
// same Go json.Marshal structures (including \u0026/\u003c/\u003e escaping) as
// the runtime adapters. Bounded dynamic runtime fields (threadId/sessionId,
// RPC id, clientUserMessageId) are covered separately by WireEnvelopeReserveBytes.
func measureEncodedTurnPayloadBytes(in TurnWireEstimateInput) (int, error) {
	var frame any
	switch in.HarnessID {
	case harnesses.HarnessCodex:
		spec := TurnStartSpec{
			WorkspaceRoot:      in.WorkspaceRoot,
			AccessMode:         in.AccessMode,
			ApprovalMode:       in.ApprovalMode,
			SessionAutoApprove: in.SessionAutoApprove,
			Prompt:             in.Prompt,
			Model:              in.Model,
			ReasoningEffort:    in.ReasoningEffort,
		}
		plan := codexTurnConfigPlan{
			wantModel:  strings.TrimSpace(in.Model),
			wantEffort: strings.ToLower(strings.TrimSpace(in.ReasoningEffort)),
			sendModel:  strings.TrimSpace(in.Model) != "",
			sendEffort: strings.TrimSpace(in.ReasoningEffort) != "",
		}
		frame = map[string]any{
			"id":     1,
			"method": "turn/start",
			"params": buildCodexTurnStartParams("", spec, plan),
		}
	case harnesses.HarnessClaudeCode:
		frame = map[string]any{
			"type": "user",
			"message": map[string]any{
				"role":    "user",
				"content": in.Prompt,
			},
		}
	case harnesses.HarnessDeepSeek, harnesses.HarnessAntigravity:
		promptText := acpRolePrefix(in.HarnessID, in.RoleHint, in.FirstTurn) + in.Prompt
		frame = map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "session/prompt",
			"params": map[string]any{
				"sessionId": "",
				"prompt": []map[string]any{
					{"type": "text", "text": promptText},
				},
			},
		}
	default:
		frame = map[string]any{"prompt": in.Prompt}
	}
	b, err := json.Marshal(frame)
	if err != nil {
		return 0, err
	}
	return len(b) + 1, nil
}

func validateCreateSnapshotBudget(harnessID, accessMode, approvalMode, workspaceRoot, roleHint, modelName, effort, snapshotXML string) error {
	prefix := acpRolePrefix(harnessID, roleHint, true)
	minTextLen := len(prefix) + len(strings.TrimSpace(snapshotXML)) + 2 + CreateMinPromptHeadroomBytes
	if minTextLen > MaxCombinedPromptTextBytes {
		return automation.Fail("prompt_too_large", fmt.Sprintf("Context snapshot plus target prefix leaves less than %d KiB prompt headroom within %d KiB limit", CreateMinPromptHeadroomBytes>>10, MaxCombinedPromptTextBytes>>10))
	}
	headroom := strings.Repeat("a", CreateMinPromptHeadroomBytes)
	wireBytes, err := measureEncodedTurnPayloadBytes(TurnWireEstimateInput{
		HarnessID:       harnessID,
		AccessMode:      accessMode,
		ApprovalMode:    approvalMode,
		WorkspaceRoot:   workspaceRoot,
		RoleHint:        roleHint,
		FirstTurn:       true,
		Model:           modelName,
		ReasoningEffort: effort,
		Prompt:          prependContextSnapshot(snapshotXML, headroom),
	})
	if err != nil {
		return automation.Fail("prompt_too_large", "Unable to measure encoded turn payload size")
	}
	if wireBytes+WireEnvelopeReserveBytes > MaxWireFrameBytes {
		return automation.Fail("prompt_too_large", fmt.Sprintf("Encoded Turn 1 wire frame estimate (%d bytes + %d reserve) exceeds %d byte limit; reduce max_bytes or role_hint", wireBytes, WireEnvelopeReserveBytes, MaxWireFrameBytes))
	}
	return nil
}

func validateSendSnapshotBudget(w Worker, effectiveModel, turnEffort, snapshotXML, composedPrompt string) (string, error) {
	firstTurn := w.NativeSessionID == ""
	combined := prependContextSnapshot(snapshotXML, composedPrompt)
	prefix := acpRolePrefix(w.HarnessID, w.RoleHint, firstTurn)
	if len(prefix)+len(combined) > MaxCombinedPromptTextBytes {
		return "", automation.Fail("prompt_too_large", fmt.Sprintf("Combined context snapshot and prompt (%d bytes) exceeds %d KiB limit", len(prefix)+len(combined), MaxCombinedPromptTextBytes>>10))
	}
	wireBytes, err := measureEncodedTurnPayloadBytes(TurnWireEstimateInput{
		HarnessID:          w.HarnessID,
		AccessMode:         w.AccessMode,
		ApprovalMode:       w.EffectiveApprovalMode,
		SessionAutoApprove: w.SessionAutoApprove,
		WorkspaceRoot:      w.WorkspaceRoot,
		RoleHint:           w.RoleHint,
		FirstTurn:          firstTurn,
		Model:              effectiveModel,
		ReasoningEffort:    turnEffort,
		Prompt:             combined,
	})
	if err != nil {
		return "", automation.Fail("prompt_too_large", "Unable to measure encoded turn payload size")
	}
	if wireBytes+WireEnvelopeReserveBytes > MaxWireFrameBytes {
		return "", automation.Fail("prompt_too_large", fmt.Sprintf("Encoded Turn 1 wire frame estimate (%d bytes + %d reserve) exceeds %d byte limit", wireBytes, WireEnvelopeReserveBytes, MaxWireFrameBytes))
	}
	return combined, nil
}

func validateCollabPolicySnapshot(
	snap harnesses.CollabPolicySnapshot,
	callerID string, callerEpoch uint64,
	accessMode string,
	requireWorkerEpoch, requireWriteEpoch uint64,
	contextInvolved bool,
) error {
	if !snap.WorkerEnabled {
		return automation.Fail("authorization_revoked", "Target worker harness collaboration authorization is disabled")
	}
	if requireWorkerEpoch > 0 && snap.WorkerEpoch != requireWorkerEpoch {
		return automation.Fail("authorization_revoked", "Target worker harness policy changed during admission")
	}
	if accessMode == harnesses.AccessWorkspaceWrite {
		if !snap.AllowWorkspaceWrite {
			return automation.Fail("authorization_revoked", "Target worker harness workspace_write authorization is disabled")
		}
		if requireWriteEpoch > 0 && snap.WorkerWriteEpoch != requireWriteEpoch {
			return automation.Fail("authorization_revoked", "Target worker harness workspace_write authorization changed during admission")
		}
	}
	if callerID != "" {
		if callerEpoch > 0 {
			if !snap.CallerEnabled || !snap.CallerCredActive || snap.CollabCallerEpoch != callerEpoch {
				return automation.Fail("authorization_revoked", "Caller collaboration authorization or credential was revoked or rotated")
			}
		} else if contextInvolved {
			return automation.Fail("unauthorized", "Caller collaboration epoch is required for context sharing")
		}
	}
	return nil
}

func (s *Service) checkCollabAdmit(callerID string, callerEpoch uint64, targetHarnessID, accessMode string, requireWorkerEpoch, requireWriteEpoch uint64, contextInvolved bool) (uint64, uint64, error) {
	if s.harnesses == nil {
		return 0, 0, nil
	}
	var sampledWorkerEpoch, sampledWriteEpoch uint64
	err := s.harnesses.WithCollabPolicyAdmit(callerID, targetHarnessID, func(snap harnesses.CollabPolicySnapshot) error {
		if err := validateCollabPolicySnapshot(snap, callerID, callerEpoch, accessMode, requireWorkerEpoch, requireWriteEpoch, contextInvolved); err != nil {
			return err
		}
		sampledWorkerEpoch = snap.WorkerEpoch
		sampledWriteEpoch = snap.WorkerWriteEpoch
		return nil
	})
	return sampledWorkerEpoch, sampledWriteEpoch, err
}

func (s *Service) extractContextSnapshotForCreate(exCtx context.Context, spec *ContextSourceSpec, wsID, workspaceRoot string, extractBaseCtx context.Context) (contexts.FrozenSnapshot, error) {
	select {
	case s.ctxExtractSlots <- struct{}{}:
		defer func() { <-s.ctxExtractSlots }()
	case <-exCtx.Done():
		if extractBaseCtx != nil && extractBaseCtx.Err() != nil {
			return contexts.FrozenSnapshot{}, automation.Fail("unavailable", "Node is stopping")
		}
		return contexts.FrozenSnapshot{}, automation.Fail("context_extract_timeout", "Context extraction timed out waiting for concurrency slot")
	}

	var (
		fs  contexts.FrozenSnapshot
		err error
	)
	switch spec.Mode {
	case contexts.ModeCallerSession:
		fs, err = contexts.Extract(exCtx, contexts.ExtractRequest{
			SourceHarness: spec.SourceHarness,
			SessionID:     spec.SourceSessionID,
			TurnID:        spec.SourceTurnID,
			CallID:        spec.SourceCallID,
			WorkspaceRoot: workspaceRoot,
			MaxBytes:      spec.MaxBytes,
			UserHome:      spec.UserHome,
			Now:           s.now,
		})
	case contexts.ModeWorker:
		fs, err = s.extractFromWorker(exCtx, spec.SourceWorkerID, wsID, workspaceRoot, spec.MaxBytes)
	default:
		return contexts.FrozenSnapshot{}, automation.Fail("invalid_parameters", "Unsupported context_source mode")
	}
	if err != nil {
		if extractBaseCtx != nil && extractBaseCtx.Err() != nil {
			return contexts.FrozenSnapshot{}, automation.Fail("unavailable", "Node is stopping")
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(exCtx.Err(), context.DeadlineExceeded) {
			return contexts.FrozenSnapshot{}, automation.Fail("context_extract_timeout", "Context extraction exceeded 10s timeout")
		}
		return contexts.FrozenSnapshot{}, err
	}
	if err := exCtx.Err(); err != nil {
		if extractBaseCtx != nil && extractBaseCtx.Err() != nil {
			return contexts.FrozenSnapshot{}, automation.Fail("unavailable", "Node is stopping")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return contexts.FrozenSnapshot{}, automation.Fail("context_extract_timeout", "Context extraction exceeded 10s timeout")
		}
		return contexts.FrozenSnapshot{}, err
	}
	return fs, nil
}

func (s *Service) extractFromWorker(ctx context.Context, sourceWorkerID, wsID, workspaceRoot string, maxBytes int) (contexts.FrozenSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return contexts.FrozenSnapshot{}, err
	}
	srcID := strings.TrimSpace(sourceWorkerID)
	if srcID == "" {
		return contexts.FrozenSnapshot{}, automation.Fail("invalid_parameters", "source_worker_id is required when mode is worker")
	}
	srcW, err := s.store.GetWorkerContext(ctx, srcID)
	if errors.Is(err, ErrNotFound) {
		return contexts.FrozenSnapshot{}, automation.Fail("not_found", "Source worker not found")
	}
	if err != nil {
		return contexts.FrozenSnapshot{}, err
	}
	sameRoot := harnesses.SamePath(srcW.WorkspaceRoot, workspaceRoot)
	if !sameRoot {
		if canonSrc, cErr := harnesses.CanonicalPath(srcW.WorkspaceRoot); cErr == nil {
			sameRoot = harnesses.SamePath(canonSrc, workspaceRoot)
		}
	}
	if !harnesses.WorkspaceIDMatchesRoot(srcW.WorkspaceID, srcW.WorkspaceRoot, wsID) || !sameRoot {
		return contexts.FrozenSnapshot{}, automation.Fail("workspace_mismatch", "Source worker belongs to a different workspace")
	}
	readRes, err := s.store.ReadCompletedTurnsForContext(ctx, srcW.ID, maxWorkerContextTurns)
	if err != nil {
		return contexts.FrozenSnapshot{}, err
	}
	turns := make([]contexts.TurnEntry, 0, len(readRes.Rows)*2)
	for _, r := range readRes.Rows {
		if err := ctx.Err(); err != nil {
			return contexts.FrozenSnapshot{}, err
		}
		ts := ""
		if !r.Turn.StartedAt.IsZero() {
			ts = r.Turn.StartedAt.UTC().Format(time.RFC3339)
		}
		if p := strings.TrimSpace(r.PromptText); p != "" {
			turns = append(turns, contexts.TurnEntry{
				WindowIndex: 0,
				Role:        "user",
				Text:        p,
				Timestamp:   ts,
			})
		}
		if a := strings.TrimSpace(r.AnswerText); a != "" {
			turns = append(turns, contexts.TurnEntry{
				WindowIndex: 0,
				Role:        "assistant",
				Text:        a,
				Timestamp:   ts,
			})
		}
	}
	if len(turns) == 0 {
		return contexts.FrozenSnapshot{}, automation.Fail("context_source_empty", "Source worker has no completed shareable turns")
	}
	var warnings []string
	if readRes.HasExpired {
		warnings = append(warnings, contexts.WarnWorkerSourceTurnsExpired)
	}
	if readRes.HasSecretSkipped {
		warnings = append(warnings, contexts.WarnWorkerSecretTurnsOmitted)
	}
	raw := contexts.RawConversation{
		SourceHarness:      srcW.HarnessID,
		SourceRef:          "worker:" + srcW.ID,
		WorkspaceRoot:      workspaceRoot,
		CompactionMode:     contexts.CompactionNone,
		SourceWindows:      1,
		Turns:              turns,
		Warnings:           warnings,
		FrozenAt:           s.now().UTC(),
		SourceTurnsExpired: readRes.HasExpired,
	}
	fs, err := contexts.FreezeConversationContext(ctx, raw, maxBytes)
	if err != nil {
		return contexts.FrozenSnapshot{}, err
	}
	if readRes.OmittedTurns > 0 {
		fs.TurnsOmitted += readRes.OmittedTurns
		fs.Truncated = true
	}
	return fs, nil
}

func (s *Service) validatePendingSendLocked(in SendInput, w Worker, effectiveModel, turnEffort, composedPrompt string, now time.Time) (bool, string, error) {
	rec, err := s.store.GetContextSnapshot(w.ID)
	if errors.Is(err, ErrNotFound) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if rec.Status == SnapshotDeliveryUncertain && rec.BodyPurged {
		return false, uncertainContinueHint, nil
	}
	if rec.Status == SnapshotExpired {
		return true, "", automation.Fail("context_snapshot_expired", "Context snapshot expired before first turn was sent")
	}
	if rec.Status != SnapshotPending {
		return false, "", nil
	}
	if rec.BodyPurged || (rec.ExpiresAt > 0 && rec.ExpiresAt <= now.UTC().UnixMilli()) {
		_ = s.store.PruneContextSnapshots(now, s.protectedSnapshotWorkersLocked())
		return true, "", automation.Fail("context_snapshot_expired", "Context snapshot expired before first turn was sent")
	}
	if in.CallerID != "" && w.ActorID != "" && in.ActorID != w.ActorID {
		return true, "", automation.Fail("forbidden", "Only the worker creator or a local operator may send the first turn for a pending context snapshot")
	}
	_, err = validateSendSnapshotBudget(w, effectiveModel, turnEffort, rec.Body, composedPrompt)
	return true, "", err
}

func (s *Service) makeBeforeWriteFrameGuard(rt *runningTurn, w Worker) func() error {
	return func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.stopping || s.closed {
			rt.cancelled = true
			return automation.Fail("cancelled", "Node is stopping")
		}
		if rt.revoked {
			return automation.Fail("authorization_revoked", rt.revokeReason)
		}
		if rt.cancelled || (rt.turnCtx != nil && rt.turnCtx.Err() != nil) {
			return automation.Fail("cancelled", "Turn cancelled before frame write")
		}
		if _, _, err := s.checkCollabAdmit(rt.callerID, rt.callerEpoch, w.HarnessID, w.AccessMode, rt.targetWorkerEpoch, rt.targetWriteEpoch, rt.contextDispatched); err != nil {
			rt.revoked = true
			rt.cancelled = true
			rt.revokeReason = err.Error()
			return err
		}
		return nil
	}
}

func (s *Service) prepareContextDeliveryForTurn(rt *runningTurn, w *Worker, t *Turn, adapter Adapter, handle ThreadHandle, prompt string) (string, bool, bool) {
	now := s.now().UTC()
	snap, err := s.store.GetContextSnapshot(w.ID)
	if errors.Is(err, ErrNotFound) || (err == nil && snap.Status != SnapshotPending) {
		if workerChanged, sessionBound := applyOpenedHandle(w, t, handle, now); workerChanged {
			s.updateWorkerState(w.ID, func(cur *Worker) { applyOpenedHandle(cur, nil, handle, now) })
			if sessionBound {
				s.updateTurnState(t.ID, func(cur *Turn) {
					cur.NativeSessionID = handle.NativeSessionID
					cur.UpdatedAt = now
				})
			}
		}
		return prompt, false, false
	}
	if err != nil {
		s.evictResidentByHandle(handle)
		killErr := adapter.ForceKill(handle)
		if killErr != nil {
			s.recordTurnStopErr(rt, killErr)
			_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Failed to read snapshot (%v) and stop unconfirmed: %v", err, killErr))
		} else {
			_, _ = s.finalizeTurn(rt, w, t, TurnFailed, nil, "state_persist_failed", err.Error())
		}
		return "", false, true
	}

	// Expiry was already adjudicated atomically in SaveNewTurnWithSnapshotCheck
	// before admitting this TurnPrepared turn; once admitted, never reject by
	// wall clock during slow OpenThread (guard only against purged body).
	if snap.BodyPurged {
		s.evictResidentByHandle(handle)
		killErr := adapter.ForceKill(handle)
		if killErr != nil {
			s.recordTurnStopErr(rt, killErr)
			_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Context snapshot body missing and stop unconfirmed: %v", killErr))
		} else {
			_, _ = s.finalizeTurn(rt, w, t, TurnFailed, nil, "context_snapshot_expired", "Context snapshot body was purged before dispatch")
		}
		return "", false, true
	}

	combinedPrompt, bErr := validateSendSnapshotBudget(*w, t.Model, t.ReasoningEffort, snap.Body, prompt)
	if bErr != nil {
		s.evictResidentByHandle(handle)
		killErr := adapter.ForceKill(handle)
		if killErr != nil {
			s.recordTurnStopErr(rt, killErr)
			_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Prompt exceeded wire budget (%v) and stop unconfirmed: %v", bErr, killErr))
		} else {
			_, _ = s.finalizeTurn(rt, w, t, TurnFailed, nil, "prompt_too_large", bErr.Error())
		}
		return "", false, true
	}

	// Breakpoint 1+2: atomically mark snapshot dispatched and record candidate
	// NativeSessionID under s.mu without prematurely promoting Worker.NativeSessionID.
	s.mu.Lock()
	updatedW, updatedT, dErr := s.store.CommitSnapshotDispatched(w.ID, snap.SnapshotID, t.ID, w.SessionEpoch, handle.NativeSessionID, handle, now)
	if dErr == nil {
		rt.contextSnapshotID = snap.SnapshotID
		rt.contextDispatched = true
		rt.contextAttemptEpoch = updatedW.SessionEpoch
		rt.contextCandidateSID = handle.NativeSessionID
	}
	s.mu.Unlock()
	if dErr != nil {
		s.evictResidentByHandle(handle)
		killErr := adapter.ForceKill(handle)
		if killErr != nil {
			s.recordTurnStopErr(rt, killErr)
			_ = s.enterReconciliationRetained(rt, w, t, "process_stop_unconfirmed", fmt.Sprintf("Failed to persist snapshot dispatch (%v) and stop unconfirmed: %v", dErr, killErr))
		} else {
			_, _ = s.finalizeTurn(rt, w, t, TurnFailed, nil, "state_persist_failed", fmt.Sprintf("Failed to persist context dispatch: %v", dErr))
		}
		return "", false, true
	}
	*w = updatedW
	*t = updatedT
	return combinedPrompt, true, false
}

func (s *Service) isContextDispatched(rt *runningTurn) bool {
	if rt == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return rt.contextDispatched
}

func (s *Service) isContextAccepted(rt *runningTurn) bool {
	if rt == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return rt.contextAccepted
}

// handleContextTurnAccepted runs on the adapter's stdout reader goroutine, so
// it MUST NEVER read or mutate the runner's *Worker or *Turn pointers. All
// persistent Worker/Snapshot mutations serialize under s.mu alongside
// SetSessionAutoApproveHuman and commitTurnAndWorker.
func (s *Service) handleContextTurnAccepted(rt *runningTurn, workerID, turnID string, handle ThreadHandle, ev AdapterEvent) {
	if rt == nil {
		return
	}
	if ev.AttemptTurnID == "" || ev.AttemptTurnID != turnID {
		return
	}
	if ev.NativeSessionID == "" || ev.NativeSessionID != handle.NativeSessionID {
		return
	}
	now := s.now().UTC()
	s.mu.Lock()
	if !rt.contextDispatched || rt.contextAccepted {
		s.mu.Unlock()
		return
	}
	if rt.handle == nil || !sameHandle(*rt.handle, handle) {
		s.mu.Unlock()
		return
	}
	expectedEpoch := rt.contextAttemptEpoch
	sid := firstNonEmptyStr(ev.NativeSessionID, rt.contextCandidateSID)
	_, _, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(workerID, turnID, "", sid, expectedEpoch, false, now)
	rt.contextAccepted = true
	rt.contextDeliveredAt = now
	if sid != "" && rt.contextCandidateSID == "" {
		rt.contextCandidateSID = sid
	}
	// While the turn is actively executing, keep any transient ACK persistence
	// retry strictly on rt (flushed by ensureContextAcceptedPersisted at exit)
	// and NEVER insert an active turn into s.pendingReconcile.
	rt.contextAcceptPersisted = err == nil
	s.mu.Unlock()
}

func (s *Service) commitCodexContextAccepted(rt *runningTurn, w *Worker, t *Turn, nativeTurnID string, advanceRunning bool) bool {
	if rt == nil || w.HarnessID != harnesses.HarnessCodex || !s.isContextDispatched(rt) {
		return false
	}
	now := s.now().UTC()
	s.mu.Lock()
	expectedEpoch := rt.contextAttemptEpoch
	candidateSID := rt.contextCandidateSID
	if nativeTurnID != "" && rt.nativeTurnID == "" {
		rt.nativeTurnID = nativeTurnID
	}
	updatedT, updatedW, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(w.ID, t.ID, nativeTurnID, candidateSID, expectedEpoch, advanceRunning, now)
	rt.contextAccepted = true
	rt.contextDeliveredAt = now
	if err != nil {
		rt.contextAcceptPersisted = false
		s.mu.Unlock()
		return true
	}
	rt.contextAcceptPersisted = true
	s.mu.Unlock()
	*t = updatedT
	if updatedW.NativeSessionID != "" {
		w.NativeSessionID = updatedW.NativeSessionID
		w.UpdatedAt = updatedW.UpdatedAt
	}
	return true
}

// ensureContextAcceptedPersisted flushes any Breakpoint 5 in-memory confirmed
// acceptance before a turn transitions to terminal or reconciliation_required,
// ensuring DB recovery during an active turn never loses delivered + SID.
func (s *Service) ensureContextAcceptedPersisted(rt *runningTurn, w *Worker, t *Turn) error {
	if rt == nil {
		return nil
	}
	s.mu.Lock()
	if !rt.contextDispatched || !rt.contextAccepted || rt.contextAcceptPersisted {
		s.mu.Unlock()
		return nil
	}
	deliveredAt := rt.contextDeliveredAt
	if deliveredAt.IsZero() {
		deliveredAt = s.now().UTC()
	}
	nativeTurnID := firstNonEmptyStr(t.NativeTurnID, rt.nativeTurnID)
	_, updatedW, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(w.ID, t.ID, nativeTurnID, rt.contextCandidateSID, rt.contextAttemptEpoch, false, deliveredAt)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	rt.contextAcceptPersisted = true
	delete(s.pendingReconcile, t.ID)
	s.mu.Unlock()
	if updatedW.NativeSessionID != "" {
		w.NativeSessionID = updatedW.NativeSessionID
		w.UpdatedAt = updatedW.UpdatedAt
	}
	return nil
}

// adjudicateBreakpoint3 commits the 2x2 orthogonal post-dispatch adjudication
// (zeroWrite x processStopConfirmed) in one SQLite transaction.
func (s *Service) adjudicateBreakpoint3(
	rt *runningTurn, w *Worker, t *Turn,
	zeroWrite bool, killErr error,
	turnState, errCode, errMsg string,
	revoked bool, revokeReason string,
) error {
	now := s.now().UTC()
	retainLock := killErr != nil && w.AccessMode == harnesses.AccessWorkspaceWrite
	lockRoot, lockKey := "", ""
	if retainLock {
		lockRoot = w.WorkspaceRoot
		lockKey = w.WorktreeKey
		if rt != nil {
			if rt.workspaceRoot != "" {
				lockRoot = rt.workspaceRoot
			}
			if rt.worktreeKey != "" {
				lockKey = rt.worktreeKey
			}
			s.retainWriteLock(rt.turnID)
		}
		errCode = "process_stop_unconfirmed"
		if killErr != nil {
			errMsg = fmt.Sprintf("%s (process stop unconfirmed: %v)", errMsg, killErr)
		}
	}
	var afterVCS *VCSSnapshot
	if zeroWrite && killErr == nil {
		afterVCS = CaptureVCSSnapshot(context.Background(), w.WorkspaceRoot)
	}
	var latestSeq int64
	if rt != nil {
		s.mu.Lock()
		latestSeq = rt.commentarySeq
		s.mu.Unlock()
	}
	s.archiveTurnCommentaries(rt, "")

	s.mu.Lock()
	var (
		curTurn       Turn
		curWorker     Worker
		workerUpdated bool
		evicted       *residentProc
		err           error
	)
	runCommit := func() error {
		if revoked && zeroWrite && killErr == nil {
			turnState = TurnCancelledRevoked
			errCode = "authorization_revoked"
			errMsg = firstNonEmptyStr(revokeReason, "Authorization was revoked")
		}
		var cErr error
		curTurn, curWorker, workerUpdated, cErr = s.store.CommitBreakpoint3(breakpoint3Commit{
			workerID:     w.ID,
			turnID:       t.ID,
			zeroWrite:    zeroWrite,
			retainLock:   killErr != nil,
			lockRoot:     lockRoot,
			lockKey:      lockKey,
			turnState:    turnState,
			errCode:      errCode,
			errMsg:       errMsg,
			revoked:      revoked,
			revokeReason: revokeReason,
			nativeTurnID: t.NativeTurnID,
			afterVCS:     afterVCS,
			latestSeq:    latestSeq,
			now:          now,
		})
		if cErr == nil {
			if rt != nil && (!zeroWrite || killErr != nil) {
				rt.enteredReconcile = true
			}
			if !retainLock {
				if lk, ok := s.writeLocks[t.ID]; ok && lk.retained {
					delete(s.writeLocks, t.ID)
				}
			}
			if rp, ok := s.residents[w.ID]; ok {
				evicted = rp
				delete(s.residents, w.ID)
			}
		} else {
			s.recordPersistFailureLocked(rt, w.ID, t.ID, w.AccessMode, errCode, errMsg, killErr != nil, lockRoot, lockKey, t.NativeTurnID, revoked, revokeReason, true, zeroWrite, cErr)
		}
		return cErr
	}
	if !revoked && t.RevocationRequested {
		revoked = true
		revokeReason = firstNonEmptyStr(revokeReason, t.RevocationReason)
	}
	if rt != nil && !revoked {
		if rt.revoked {
			revoked = true
			revokeReason = firstNonEmptyStr(revokeReason, rt.revokeReason, "Authorization was revoked")
			err = runCommit()
		} else if s.harnesses != nil {
			err = s.harnesses.WithCollabPolicyAdmit(rt.callerID, w.HarnessID, func(snap harnesses.CollabPolicySnapshot) error {
				if rev, rsn := checkCompletionPolicyRevoked(snap, rt, w.AccessMode); rev {
					rt.revoked = true
					rt.cancelled = true
					rt.revokeReason = rsn
					revoked = true
					revokeReason = firstNonEmptyStr(revokeReason, rsn)
				}
				return runCommit()
			})
		} else {
			err = runCommit()
		}
	} else {
		err = runCommit()
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	*t = curTurn
	if workerUpdated {
		*w = curWorker
	}
	s.closeDetachedResident(evicted)
	s.notifyWaiters(t.ID)
	return nil
}

func (s *Service) handleLateStartResultWithContext(turnID, workerID, harnessID string, attemptEpoch int, isContextAttempt bool, late turnStartResult) {
	if late.err != nil || late.nativeID == "" {
		return
	}
	if harnessID == harnesses.HarnessCodex && isContextAttempt {
		now := s.now().UTC()
		s.mu.Lock()
		_, _, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(workerID, turnID, late.nativeID, "", attemptEpoch, false, now)
		if err != nil {
			s.pendingLateAcks[turnID] = pendingLateAckInfo{
				turnID:       turnID,
				workerID:     workerID,
				nativeTurnID: late.nativeID,
				attemptEpoch: attemptEpoch,
				deliveredAt:  now,
			}
		} else {
			delete(s.pendingLateAcks, turnID)
		}
		s.mu.Unlock()
		return
	}
	_ = s.updateTurnState(turnID, func(cur *Turn) {
		if cur.NativeTurnID == "" {
			cur.NativeTurnID = late.nativeID
			cur.UpdatedAt = s.now().UTC()
		}
	})
}

func (s *Service) flushPendingLateAck(turnID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushPendingLateAckLocked(turnID)
}

func (s *Service) flushPendingLateAckLocked(turnID string) error {
	la, ok := s.pendingLateAcks[turnID]
	if !ok {
		return nil
	}
	_, _, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(la.workerID, la.turnID, la.nativeTurnID, "", la.attemptEpoch, false, la.deliveredAt)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	delete(s.pendingLateAcks, turnID)
	return nil
}

func (s *Service) flushPendingLateAcksForWorker(workerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tid, la := range s.pendingLateAcks {
		if la.workerID != workerID {
			continue
		}
		_, _, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(la.workerID, la.turnID, la.nativeTurnID, "", la.attemptEpoch, false, la.deliveredAt)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		delete(s.pendingLateAcks, tid)
	}
	return nil
}

func (s *Service) flushAllPendingLateAcks() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for tid, la := range s.pendingLateAcks {
		_, _, _, err := s.store.CommitSnapshotDeliveredAndPromoteSID(la.workerID, la.turnID, la.nativeTurnID, "", la.attemptEpoch, false, la.deliveredAt)
		if err == nil || errors.Is(err, ErrNotFound) {
			delete(s.pendingLateAcks, tid)
		} else {
			errs = append(errs, fmt.Errorf("flush late ack %s: %w", tid, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) recordPersistFailureWithContext(
	rt *runningTurn, w *Worker, t *Turn,
	errCode, errMsg string, retainLock bool,
	lockRoot, lockKey, nativeTurnID string,
	revoked bool, revokeReason string,
	ctxAttempt, ctxZeroWrite bool,
	persistErr error,
) {
	if rt == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !revoked && t != nil && t.RevocationRequested {
		revoked = true
		revokeReason = firstNonEmptyStr(revokeReason, t.RevocationReason)
	}
	if !revoked {
		if rev, rsn := s.effectiveRevocationLocked(rt, w); rev {
			revoked = true
			revokeReason = firstNonEmptyStr(revokeReason, rsn)
		}
	}
	s.recordPersistFailureLocked(rt, w.ID, t.ID, w.AccessMode, errCode, errMsg, retainLock, lockRoot, lockKey, nativeTurnID, revoked, revokeReason, ctxAttempt, ctxZeroWrite, persistErr)
}

func (s *Service) recordPersistFailureLocked(
	rt *runningTurn, workerID, turnID, accessMode string,
	errCode, errMsg string, retainLock bool,
	lockRoot, lockKey, nativeTurnID string,
	revoked bool, revokeReason string,
	ctxAttempt, ctxZeroWrite bool,
	persistErr error,
) {
	if rt == nil {
		return
	}
	rt.enteredReconcile = true
	shouldRetain := retainLock && accessMode == harnesses.AccessWorkspaceWrite
	if lockRoot == "" {
		lockRoot = rt.workspaceRoot
	}
	if lockKey == "" {
		lockKey = rt.worktreeKey
	}
	if persistErr != nil && rt.persistErr == nil {
		rt.persistErr = persistErr
	}
	if shouldRetain {
		if lk, ok := s.writeLocks[rt.turnID]; ok {
			lk.retained = true
			s.writeLocks[rt.turnID] = lk
		}
	}
	info := pendingReconcileInfo{
		turnID:           turnID,
		workerID:         workerID,
		errCode:          errCode,
		errMsg:           errMsg,
		retainLock:       shouldRetain,
		lockRoot:         lockRoot,
		lockKey:          lockKey,
		nativeTurnID:     nativeTurnID,
		revoked:          revoked,
		revokeReason:     revokeReason,
		contextAttempt:   ctxAttempt || rt.contextDispatched,
		contextAccepted:  rt.contextAccepted,
		contextZeroWrite: ctxZeroWrite && !rt.contextAccepted,
		attemptEpoch:     rt.contextAttemptEpoch,
		attemptNativeSID: rt.contextCandidateSID,
		deliveredAt:      rt.contextDeliveredAt,
	}
	s.pendingReconcile[turnID] = info
}

func (s *Service) protectedSnapshotWorkersLocked() []string {
	seen := map[string]bool{}
	var out []string
	for wid := range s.workerTurn {
		if !seen[wid] {
			seen[wid] = true
			out = append(out, wid)
		}
	}
	for _, pr := range s.pendingReconcile {
		if pr.workerID != "" && !seen[pr.workerID] {
			seen[pr.workerID] = true
			out = append(out, pr.workerID)
		}
	}
	for _, la := range s.pendingLateAcks {
		if la.workerID != "" && !seen[la.workerID] {
			seen[la.workerID] = true
			out = append(out, la.workerID)
		}
	}
	return out
}

func (s *Service) pruneContextSnapshots(now time.Time) {
	s.mu.Lock()
	protected := s.protectedSnapshotWorkersLocked()
	s.mu.Unlock()
	_ = s.store.PruneContextSnapshots(now, protected)
}

func (s *Service) startupContextRecovery(now time.Time) error {
	contexts.CleanupStaleMirrorDirs()
	if err := s.store.RecoverStartupDispatchedSnapshots(now); err != nil {
		return err
	}
	s.pruneContextSnapshots(now)
	return nil
}

func (s *Service) hydrateWorkerSnapshot(w *Worker) {
	if w == nil || w.ID == "" {
		return
	}
	if view, err := s.store.GetContextSnapshotView(w.ID); err == nil && view != nil {
		w.ContextSnapshot = view
	}
}

func (s *Service) hydrateWorkerSnapshots(ws []Worker) {
	if len(ws) == 0 {
		return
	}
	ids := make([]string, len(ws))
	for i := range ws {
		ids[i] = ws[i].ID
	}
	views, err := s.store.ListContextSnapshotViews(ids)
	if err != nil || len(views) == 0 {
		return
	}
	for i := range ws {
		if v := views[ws[i].ID]; v != nil {
			ws[i].ContextSnapshot = v
		}
	}
}

func (s *Service) workerOpSummaryWithContext(w Worker) (map[string]any, error) {
	out := workerOpSummary(w)
	sum, err := s.store.GetCreateContextSummary(w.ID)
	if err != nil {
		return nil, err
	}
	if sum != nil {
		out["context_snapshot"] = sum
	}
	return out, nil
}
