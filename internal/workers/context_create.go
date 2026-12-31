package workers

import (
	"context"
	"errors"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/model"
)

// CreateContextSummary returns the immutable creation-time snapshot summary for
// a worker (or nil when the worker was created without context sharing).
func (s *Service) CreateContextSummary(workerID string) (*CreateContextSummary, error) {
	return s.store.GetCreateContextSummary(workerID)
}

func (s *Service) createWorkerWithOptionalContext(
	ctx context.Context,
	in CreateInput,
	caps harnesses.Capabilities,
	wsID, canonRoot, wtKey, alias, reqApprovalMode, effApprovalMode, memoryMode, protLevel, effort string,
) (Worker, error) {
	hasContext := in.ContextSource != nil && in.ContextSource.Mode != "" && in.ContextSource.Mode != contexts.ModeNone
	if hasContext && !caps.SupportsContextReceive {
		return Worker{}, core.Fail("unsupported_context_receive", "Target harness does not support receiving shared context snapshots")
	}

	opKey := dedupKey(in.OperationKey, in.OperationID)
	s.mu.Lock()
	if s.stopping || s.closed {
		s.mu.Unlock()
		return Worker{}, core.Fail("unavailable", "Node is stopping")
	}
	if opKey != "" {
		if existing, err := s.store.WorkerByOperationID(opKey); err == nil {
			s.hydrateWorkerSnapshot(&existing)
			sum, sErr := s.store.GetCreateContextSummary(existing.ID)
			s.mu.Unlock()
			if sErr != nil {
				return Worker{}, sErr
			}
			existing.CreateContextSummary = sum
			return existing, nil
		}
	}
	if alias != "" {
		if _, err := s.store.FindActiveWorkerByAlias(wsID, alias); err == nil {
			s.mu.Unlock()
			return Worker{}, core.Fail("conflict", "An active worker with this alias already exists in this workspace")
		}
	}
	sampledWorkerEpoch, sampledWriteEpoch, err := s.checkCollabAdmit(in.CallerID, in.CollabCallerEpoch, in.HarnessID, in.AccessMode, 0, 0, hasContext)
	if err != nil {
		s.mu.Unlock()
		return Worker{}, err
	}
	extractBaseCtx := s.contextDelivery.extractCtx
	if hasContext {
		s.wg.Add(1)
	}
	s.mu.Unlock()

	var frozen contexts.FrozenSnapshot
	if hasContext {
		defer s.wg.Done()
		var exCancel context.CancelFunc
		ctx, exCancel = context.WithTimeout(ctx, contextExtractTimeout)
		defer exCancel()
		if extractBaseCtx != nil {
			stopWatch := context.AfterFunc(extractBaseCtx, exCancel)
			defer stopWatch()
		}
		frozen, err = s.extractContextSnapshotForCreate(ctx, in.ContextSource, wsID, canonRoot, extractBaseCtx)
		if err != nil {
			return Worker{}, err
		}
		if bErr := validateCreateSnapshotBudget(in.HarnessID, in.AccessMode, effApprovalMode, canonRoot, strings.TrimSpace(in.RoleHint), strings.TrimSpace(in.Model), effort, frozen.XMLBody); bErr != nil {
			return Worker{}, bErr
		}
		if err := checkExtractionDeadline(ctx, extractBaseCtx); err != nil {
			return Worker{}, err
		}
	}
	now := s.now().UTC()
	w := Worker{
		ID:                    "wkr_" + model.ID()[:16],
		WorkspaceID:           wsID,
		WorkspaceRoot:         canonRoot,
		WorktreeKey:           wtKey,
		Alias:                 alias,
		HarnessID:             in.HarnessID,
		AccessMode:            in.AccessMode,
		ApprovalMode:          reqApprovalMode,
		EffectiveApprovalMode: effApprovalMode,
		MemoryMode:            memoryMode,
		ProtectionLevel:       protLevel,
		RoleHint:              strings.TrimSpace(in.RoleHint),
		Model:                 strings.TrimSpace(in.Model),
		ReasoningEffort:       effort,
		ServiceTier:           in.ServiceTier,
		State:                 WorkerIdle,
		SessionEpoch:          1,
		OperationID:           in.OperationID,
		OperationKey:          opKey,
		ActorID:               in.ActorID,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	var snapRec *ContextSnapshotRecord
	if hasContext {
		rec := newSnapshotRecord("snap_"+model.ID()[:16], w.ID, in.ContextSource.Mode, frozen, now)
		snapRec = &rec
	}
	return s.commitCreatedWorker(ctx, extractBaseCtx, in, w, snapRec, sampledWorkerEpoch, sampledWriteEpoch)
}

func checkExtractionDeadline(ctx, extractBaseCtx context.Context) error {
	if err := ctx.Err(); err != nil {
		if extractBaseCtx != nil && extractBaseCtx.Err() != nil {
			return core.Fail("unavailable", "Node is stopping")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return core.Fail("context_extract_timeout", "Context extraction exceeded 10s timeout before commit")
		}
		return err
	}
	return nil
}

// The extraction deadline includes the final authorization check and write.
func (s *Service) commitCreatedWorker(ctx, extractBaseCtx context.Context, in CreateInput, w Worker, snapRec *ContextSnapshotRecord, sampledWorkerEpoch, sampledWriteEpoch uint64) (Worker, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.closed {
		return Worker{}, core.Fail("unavailable", "Node is stopping")
	}
	hasContext := snapRec != nil
	if hasContext {
		if err := checkExtractionDeadline(ctx, extractBaseCtx); err != nil {
			return Worker{}, err
		}
	}
	var err error
	protected := s.protectedSnapshotWorkersLocked()
	var (
		committed Worker
		snapView  *ContextSnapshotView
		createSum *CreateContextSummary
	)
	commitFn := func() error {
		var cErr error
		committed, snapView, createSum, _, cErr = s.store.CreateWorkerWithSnapshot(ctx, w, snapRec, w.CreatedAt, protected)
		return cErr
	}
	if s.harnesses != nil {
		err = s.harnesses.WithCollabPolicyAdmit(in.CallerID, in.HarnessID, func(snap harnesses.CollabPolicySnapshot) error {
			if err := validateCollabPolicySnapshot(snap, in.CallerID, in.CollabCallerEpoch, in.AccessMode, sampledWorkerEpoch, sampledWriteEpoch, hasContext); err != nil {
				return err
			}
			return commitFn()
		})
	} else {
		err = commitFn()
	}
	if err != nil {
		if hasContext {
			if extractBaseCtx != nil && extractBaseCtx.Err() != nil {
				return Worker{}, core.Fail("unavailable", "Node is stopping")
			}
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return Worker{}, core.Fail("context_extract_timeout", "Context extraction exceeded 10s timeout before commit")
			}
		}
		return Worker{}, err
	}
	committed.ContextSnapshot = snapView
	committed.CreateContextSummary = createSum
	if desc := s.descriptorFor(committed.HarnessID); desc.RequiresWorkspaceWriteDACCheck && desc.CheckWorkspaceACL != nil {
		committed.Warnings = desc.CheckWorkspaceACL(committed.WorkspaceRoot)
	}
	return committed, nil
}

func (s *Service) effectiveProtectionLevel(harnessID, accessMode string) string {
	caps, ok := harnesses.StaticCapabilities(harnessID)
	if !ok {
		return harnesses.ProtectionUnsupported
	}
	if accessMode == harnesses.AccessWorkspaceWrite {
		return caps.WorkspaceWriteLevel
	}
	protLevel := caps.ReadOnlyLevel
	if harnessNeedsReadOnlyMCP(harnessID, accessMode) && s.readOnlyMCP == nil && protLevel == harnesses.ProtectionOSSandbox {
		return harnesses.ProtectionHarnessRestrict
	}
	return protLevel
}

func (s *Service) applyEffectiveProtectionLevel(w *Worker) {
	if w == nil || w.State == WorkerClosed {
		return
	}
	if eff := s.effectiveProtectionLevel(w.HarnessID, w.AccessMode); eff != harnesses.ProtectionUnsupported {
		w.ProtectionLevel = eff
	}
}

func (s *Service) hydrateWorkerSnapshot(w *Worker) {
	if w == nil || w.ID == "" {
		return
	}
	s.applyEffectiveProtectionLevel(w)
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
		s.applyEffectiveProtectionLevel(&ws[i])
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
