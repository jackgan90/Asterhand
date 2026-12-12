package workers

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

const (
	maxGlobalContextExtracts = 2
	contextExtractTimeout    = 10 * time.Second
)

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
