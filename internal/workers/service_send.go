package workers

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/model"
)

type sendPolicySample struct {
	manualPath   string
	workerEpoch  uint64
	disableEpoch uint64
	writeEpoch   uint64
}

func (s *Service) validateSendLocked(in SendInput) (Worker, string, sendPolicySample, []string, error) {
	w, err := s.store.GetWorker(in.WorkerID)
	if errors.Is(err, ErrNotFound) {
		return Worker{}, "", sendPolicySample{}, nil, automation.Fail("not_found", "Worker not found")
	}
	if err != nil {
		return Worker{}, "", sendPolicySample{}, nil, err
	}
	if in.ExpectedWorkspaceID != "" && !harnesses.WorkspaceIDMatchesRoot(w.WorkspaceID, w.WorkspaceRoot, in.ExpectedWorkspaceID) {
		return Worker{}, "", sendPolicySample{}, nil, automation.Fail("workspace_mismatch", "Worker does not belong to the expected workspace")
	}
	if w.State == WorkerClosed {
		return Worker{}, "", sendPolicySample{}, nil, automation.Fail("conflict", "Worker is closed")
	}
	if w.State == WorkerReconcile || s.hasPendingOrRetainedForWorkerLocked(w.ID) {
		return Worker{}, "", sendPolicySample{}, nil, automation.Fail("reconciliation_required", "Worker has an unresolved turn requiring reconciliation")
	}
	if _, busy := s.workerTurn[w.ID]; busy {
		return Worker{}, "", sendPolicySample{}, nil, automation.Fail("worker_busy", "Worker already has an active turn")
	}
	if len(s.activeTurns) >= s.budgets.MaxActiveTurns {
		return Worker{}, "", sendPolicySample{}, nil, automation.Fail("worker_capacity", "Node active worker turn capacity reached")
	}
	var sample sendPolicySample
	var exe string
	if s.harnesses != nil {
		if err := s.harnesses.WithCollabPolicyAdmit(in.CallerID, w.HarnessID, func(snap harnesses.CollabPolicySnapshot) error {
			if !snap.WorkerEnabled {
				return automation.Fail("forbidden", "Target harness worker authorization is disabled")
			}
			if w.AccessMode == harnesses.AccessWorkspaceWrite && !snap.AllowWorkspaceWrite {
				return automation.Fail("forbidden", "Workspace write mode is not enabled for this harness")
			}
			sample = sendPolicySample{
				manualPath:   snap.WorkerManualPath,
				workerEpoch:  snap.WorkerEpoch,
				disableEpoch: snap.WorkerDisableEpoch,
				writeEpoch:   snap.WorkerWriteEpoch,
			}
			return nil
		}); err != nil {
			return Worker{}, "", sendPolicySample{}, nil, err
		}
		if resolved, found := s.harnesses.ResolveWorkerExecutable(w.HarnessID, sample.manualPath); found {
			exe = resolved
		}
	}
	ws, _, err := s.harnesses.ResolveWorkspace(w.WorkspaceRoot, w.AccessMode)
	if err != nil {
		return Worker{}, "", sendPolicySample{}, nil, err
	}
	if !harnesses.WorkspaceIDMatchesRoot(w.WorkspaceID, w.WorkspaceRoot, ws.ID) {
		return Worker{}, "", sendPolicySample{}, nil, automation.Fail("forbidden", "Worker workspace authorization changed")
	}
	resolvedArtifacts := make([]string, 0, len(in.ArtifactPaths))
	for _, ap := range in.ArtifactPaths {
		canonAP, err := harnesses.CheckArtifactPath(ws, ap)
		if err != nil {
			return Worker{}, "", sendPolicySample{}, nil, err
		}
		resolvedArtifacts = append(resolvedArtifacts, canonAP)
	}
	if w.AccessMode == harnesses.AccessWorkspaceWrite {
		curKey, _ := harnesses.WorktreeKey(w.WorkspaceRoot)
		if curKey != "" {
			w.WorktreeKey = curKey
		}
		for _, lk := range s.writeLocks {
			holderKey, _ := harnesses.WorktreeKey(lk.workspaceRoot)
			conflict := (curKey != "" && (curKey == lk.worktreeKey || curKey == holderKey)) ||
				harnesses.WithinRoot(lk.workspaceRoot, w.WorkspaceRoot) ||
				harnesses.WithinRoot(w.WorkspaceRoot, lk.workspaceRoot)
			if !conflict {
				continue
			}
			var msg string
			if lk.retained {
				msg = "Workspace worktree write lock is retained by turn " + lk.turnID + " (worker " + lk.workerID + ") awaiting stop verification/reconciliation; resolve it before starting another workspace_write turn"
			} else if lk.workerID != "" {
				msg = "Workspace worktree already has an active write turn (" + lk.turnID + " on worker " + lk.workerID + "); serialize workspace_write turns on the same worktree"
			} else {
				msg = "Workspace worktree already has an active write turn (" + lk.turnID + "); serialize workspace_write turns on the same worktree"
			}
			return Worker{}, "", sendPolicySample{}, nil, automation.Fail("worktree_busy", msg)
		}
	}
	return w, exe, sample, resolvedArtifacts, nil
}

func (s *Service) Send(ctx context.Context, in SendInput) (Turn, error) {
	if strings.TrimSpace(in.Prompt) == "" {
		return Turn{}, automation.Fail("invalid_parameters", "Prompt is required")
	}
	if len(in.Prompt) > 128<<10 {
		return Turn{}, automation.Fail("invalid_parameters", "Prompt exceeds 128 KiB limit")
	}
	turnEffort, err := validateReasoningEffort(in.ReasoningEffort)
	if err != nil {
		return Turn{}, err
	}
	if in.WallClockSeconds != 0 && (in.WallClockSeconds < MinWallClockSeconds || in.WallClockSeconds > MaxWallClockSeconds) {
		return Turn{}, automation.Fail("invalid_parameters", "wall_clock_seconds must be between 30 and 3600")
	}
	if err := s.flushPendingLateAcksForWorker(in.WorkerID); err != nil {
		return Turn{}, err
	}

	s.mu.Lock()
	if s.stopping || s.closed {
		s.mu.Unlock()
		return Turn{}, automation.Fail("unavailable", "Node is stopping")
	}
	opKey := dedupKey(in.OperationKey, in.OperationID)
	if opKey != "" {
		if existing, err := s.store.TurnByOperationID(opKey); err == nil {
			s.mu.Unlock()
			return existing, nil
		}
	}
	w, exe, policySample, resolvedArtifacts, err := s.validateSendLocked(in)
	if err != nil {
		s.mu.Unlock()
		return Turn{}, err
	}
	effectiveModel, turnEffort := resolveTurnSettings(w, in.Model, turnEffort)
	now := s.now().UTC()
	prompt := composePrompt(in.Prompt, resolvedArtifacts, strings.TrimSpace(in.GitRef), strings.TrimSpace(in.DiffBase), in.OutputContract)
	hasPendingSnap, contextNotice, err := s.validatePendingSendLocked(in, w, effectiveModel, turnEffort, prompt, now)
	if err != nil {
		s.mu.Unlock()
		return Turn{}, err
	}
	turnSeq, err := s.store.NextTurnSeq(w.ID, w.LastTurnSeq)
	if err != nil {
		s.mu.Unlock()
		return Turn{}, err
	}
	turnID := "turn_" + model.ID()[:16]
	t := Turn{
		ID:                  turnID,
		WorkerID:            w.ID,
		WorkspaceID:         w.WorkspaceID,
		HarnessID:           w.HarnessID,
		TurnSeq:             turnSeq,
		PromptPreview:       promptPreview(in.Prompt),
		PromptBytes:         len(in.Prompt),
		SessionEpoch:        w.SessionEpoch,
		OperationID:         in.OperationID,
		OperationKey:        opKey,
		ActorID:             in.ActorID,
		CallerID:            in.CallerID,
		ClientCorrelationID: "corr_" + turnID,
		NativeSessionID:     w.NativeSessionID,
		AccessMode:          w.AccessMode,
		Model:               effectiveModel,
		ReasoningEffort:     turnEffort,
		State:               TurnPrepared,
		GitRef:              strings.TrimSpace(in.GitRef),
		DiffBase:            strings.TrimSpace(in.DiffBase),
		ContextNotice:       contextNotice,
		StartedAt:           now,
		UpdatedAt:           now,
	}
	if w.AccessMode == harnesses.AccessWorkspaceWrite {
		t.WriteLockRoot = w.WorkspaceRoot
		t.WriteLockKey = w.WorktreeKey
	}
	w.State = WorkerRunning
	w.ActiveTurnID = t.ID
	w.LastTurnSeq = turnSeq
	w.UpdatedAt = now
	policy, err := s.savePreparedTurnLocked(ctx, in, &w, t, policySample, hasPendingSnap)
	if err != nil {
		s.mu.Unlock()
		return Turn{}, err
	}
	rt := s.registerRunningTurnLocked(w, t, in, policy)
	s.mu.Unlock()

	go s.runTurn(rt, w, t, exe, prompt)
	return t, nil
}

func resolveTurnSettings(w Worker, requestedModel, turnEffort string) (string, string) {
	effectiveModel := strings.TrimSpace(requestedModel)
	// agy model variants include a reasoning level. Preserve omitted overrides
	// until the live ACP session can resolve them against the worker defaults.
	if w.HarnessID != harnesses.HarnessAntigravity {
		if effectiveModel == "" {
			effectiveModel = w.Model
		}
		if turnEffort == "" {
			turnEffort = w.ReasoningEffort
		}
	}
	return effectiveModel, turnEffort
}

// Keep the policy check and the durable write in the same admission callback.
// Only the policy sampled at commit may be used to start the turn.
func (s *Service) savePreparedTurnLocked(ctx context.Context, in SendInput, w *Worker, t Turn, policySample sendPolicySample, hasPendingSnap bool) (sendPolicySample, error) {
	var err error
	saveTurnFn := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, _, sErr := s.store.SaveNewTurnWithSnapshotCheck(t, w, in.Prompt, t.StartedAt)
		return sErr
	}
	if s.harnesses != nil {
		err = s.harnesses.WithCollabPolicyAdmit(in.CallerID, w.HarnessID, func(snap harnesses.CollabPolicySnapshot) error {
			if err := validateCollabPolicySnapshot(snap, in.CallerID, in.CollabCallerEpoch, w.AccessMode, policySample.workerEpoch, policySample.writeEpoch, hasPendingSnap); err != nil {
				return err
			}
			if snap.WorkerManualPath != policySample.manualPath {
				return automation.Fail("authorization_revoked", "Target worker harness executable path changed during admission")
			}
			policySample.workerEpoch = snap.WorkerEpoch
			policySample.disableEpoch = snap.WorkerDisableEpoch
			policySample.writeEpoch = snap.WorkerWriteEpoch
			return saveTurnFn()
		})
	} else {
		err = saveTurnFn()
	}
	return policySample, err
}

// registerRunningTurnLocked publishes ownership after the transaction succeeds.
// The goroutine starts after Send releases s.mu.
func (s *Service) registerRunningTurnLocked(w Worker, t Turn, in SendInput, policy sendPolicySample) *runningTurn {
	turnCtx, turnCancel := context.WithCancel(context.Background())
	forceKillCtx, forceKillCancel := context.WithCancel(context.Background())
	rt := &runningTurn{
		turnID:             t.ID,
		workerID:           w.ID,
		workspaceID:        w.WorkspaceID,
		workspaceRoot:      w.WorkspaceRoot,
		worktreeKey:        w.WorktreeKey,
		harnessID:          w.HarnessID,
		accessMode:         w.AccessMode,
		callerID:           in.CallerID,
		callerEpoch:        in.CollabCallerEpoch,
		targetWorkerEpoch:  policy.workerEpoch,
		targetDisableEpoch: policy.disableEpoch,
		targetWriteEpoch:   policy.writeEpoch,
		turnCtx:            turnCtx,
		turnCancel:         turnCancel,
		cancelCh:           make(chan struct{}),
		forceKillCtx:       forceKillCtx,
		forceKillCancel:    forceKillCancel,
		forceKillCh:        make(chan struct{}),
		wallClock:          time.Duration(in.WallClockSeconds) * time.Second,
		lastEventAt:        t.StartedAt,
		doneCh:             make(chan struct{}),
	}
	s.activeTurns[t.ID] = rt
	s.workerTurn[w.ID] = t.ID
	if w.AccessMode == harnesses.AccessWorkspaceWrite {
		s.writeLocks[t.ID] = worktreeLock{
			turnID:        t.ID,
			workerID:      w.ID,
			workspaceRoot: w.WorkspaceRoot,
			worktreeKey:   w.WorktreeKey,
		}
	}
	s.wg.Add(1)
	return rt
}

func composePrompt(prompt string, artifacts []string, gitRef, diffBase, outputContract string) string {
	if len(artifacts) == 0 && gitRef == "" && diffBase == "" && outputContract == "" {
		return prompt
	}
	var b strings.Builder
	b.WriteString(prompt)
	b.WriteString("\n\n---\nStructured Handoff Context:")
	if len(artifacts) > 0 {
		b.WriteString("\nReferenced workspace files:")
		for _, p := range artifacts {
			b.WriteString("\n- ")
			b.WriteString(p)
		}
	}
	if gitRef != "" {
		b.WriteString("\nTarget git ref: ")
		b.WriteString(gitRef)
	}
	if diffBase != "" {
		b.WriteString("\nDiff base: ")
		b.WriteString(diffBase)
	}
	if outputContract != "" {
		b.WriteString("\nExpected output contract: ")
		b.WriteString(outputContract)
	}
	return b.String()
}
