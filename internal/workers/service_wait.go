package workers

import (
	"context"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
)

func shouldWakeCaller(t Turn) bool {
	if IsTurnTerminal(t.State) || t.State == TurnReconcile {
		return true
	}
	if t.State == TurnWaitingInput {
		return t.PendingInteraction != nil && !t.PendingInteraction.VisibleToHuman
	}
	return false
}

func shouldWakeCallerWithOpts(t Turn, opts WaitOptions) bool {
	if shouldWakeCaller(t) || opts.WakeOnApproval && t.State == TurnWaitingApproval {
		return true
	}
	if opts.WakeOnCommentary && t.LatestCommentarySeq > opts.AfterCommentarySeq {
		return true
	}
	return false
}

func (s *Service) Wait(ctx context.Context, turnID, expectedWorkspaceID string, waitDur time.Duration) (Turn, string, bool, error) {
	res, err := s.WaitSnapshot(ctx, turnID, expectedWorkspaceID, WaitOptions{WaitDuration: waitDur})
	return res.Turn, res.Preview, res.Truncated, err
}

func (s *Service) WaitWithOptions(ctx context.Context, turnID, expectedWorkspaceID string, opts WaitOptions) (Turn, string, bool, []CommentaryEntry, error) {
	res, err := s.WaitSnapshot(ctx, turnID, expectedWorkspaceID, opts)
	return res.Turn, res.Preview, res.Truncated, res.Commentaries, err
}

func (s *Service) WaitSnapshot(ctx context.Context, turnID, expectedWorkspaceID string, opts WaitOptions) (WaitResult, error) {
	waitDur := opts.WaitDuration
	if waitDur <= 0 || waitDur > automation.MaxWait {
		waitDur = automation.MaxWait
	}
	finish := func(t Turn) (WaitResult, error) {
		if opts.ReturnOnCancel && ctx.Err() != nil {
			return WaitResult{}, ctx.Err()
		}
		if t.State == TurnWaitingInput && t.PendingInteraction != nil && !t.PendingInteraction.VisibleToHuman {
			var check func() error
			if opts.ReturnOnCancel {
				check = ctx.Err
			}
			s.markInputObservedByCaller(t.ID, t.PendingInteraction.RequestID, check)
			if opts.ReturnOnCancel && ctx.Err() != nil {
				return WaitResult{}, ctx.Err()
			}
			if refreshed, gErr := s.GetTurn(t.ID, expectedWorkspaceID); gErr == nil {
				t = refreshed
			}
		}
		preview, trunc, expired, err := s.readPreview(t)
		if err != nil {
			return WaitResult{}, err
		}
		comments, latestSeq := s.selectCommentaries(t.ID, opts.AfterCommentarySeq, opts.HasAfterCommentarySeq, 2)
		if latestSeq > t.LatestCommentarySeq {
			t.LatestCommentarySeq = latestSeq
		}
		return WaitResult{
			Turn:         t,
			Preview:      preview,
			Truncated:    trunc,
			Expired:      expired,
			Commentaries: comments,
		}, nil
	}

	t, err := s.GetTurn(turnID, expectedWorkspaceID)
	if err != nil {
		return WaitResult{}, err
	}
	if shouldWakeCallerWithOpts(t, opts) {
		return finish(t)
	}
	ch := s.subscribeWaiter(turnID)
	defer s.unsubscribeWaiter(turnID, ch)

	t, err = s.GetTurn(turnID, expectedWorkspaceID)
	if err != nil {
		return WaitResult{}, err
	}
	if shouldWakeCallerWithOpts(t, opts) {
		return finish(t)
	}

	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			if opts.ReturnOnCancel {
				return WaitResult{}, ctx.Err()
			}
			latest, gErr := s.GetTurn(turnID, expectedWorkspaceID)
			if gErr != nil {
				return WaitResult{}, gErr
			}
			return finish(latest)
		case <-timer.C:
			latest, gErr := s.GetTurn(turnID, expectedWorkspaceID)
			if gErr != nil {
				return WaitResult{}, gErr
			}
			return finish(latest)
		case <-ch:
			t, err = s.GetTurn(turnID, expectedWorkspaceID)
			if err != nil {
				return WaitResult{}, err
			}
			if shouldWakeCallerWithOpts(t, opts) {
				return finish(t)
			}
		}
	}
}

func cloneVCSSnapshot(v *VCSSnapshot) *VCSSnapshot {
	if v == nil {
		return nil
	}
	cp := *v
	if len(v.ChangedFiles) > 0 {
		cp.ChangedFiles = append([]string(nil), v.ChangedFiles...)
	}
	return &cp
}

func cloneInteractionView(v *InteractionView) *InteractionView {
	if v == nil {
		return nil
	}
	cp := *v
	if len(v.Paths) > 0 {
		cp.Paths = append([]string(nil), v.Paths...)
	}
	if len(v.Questions) > 0 {
		qs := make([]InteractionQuestion, len(v.Questions))
		for i, q := range v.Questions {
			if len(q.Options) > 0 {
				q.Options = append([]InteractionOption(nil), q.Options...)
			}
			qs[i] = q
		}
		cp.Questions = qs
	}
	if v.EscalateAt != nil {
		t := *v.EscalateAt
		cp.EscalateAt = &t
	}
	return &cp
}

func (s *Service) buildWaitAnyItems(turnIDs []string, expectedWorkspaceID string) ([]WaitAnyItem, string, error) {
	items := make([]WaitAnyItem, 0, len(turnIDs))
	candidates := make([]waitAnyCandidate, 0, len(turnIDs))
	triggered := ""
	for _, id := range turnIDs {
		t, err := s.GetTurn(id, expectedWorkspaceID)
		if err != nil {
			return nil, "", err
		}
		if triggered == "" && shouldWakeCaller(t) {
			triggered = t.ID
		}
		if t.State == TurnWaitingInput && t.PendingInteraction != nil && !t.PendingInteraction.VisibleToHuman {
			s.markInputObservedByCaller(t.ID, t.PendingInteraction.RequestID, nil)
			if refreshed, gErr := s.GetTurn(t.ID, expectedWorkspaceID); gErr == nil {
				t = refreshed
			}
		}
		previewChunk, totalBytes, expired, err := s.readCompletedResultPreview(t, waitAnyPerItemPreviewBytes)
		if err != nil {
			return nil, "", err
		}
		comments, latestSeq := s.selectCommentaries(t.ID, 0, false, 2)
		if latestSeq > t.LatestCommentarySeq {
			t.LatestCommentarySeq = latestSeq
		}
		trunc := totalBytes > 0
		nextCursor := ""
		if trunc {
			nextCursor = "0"
		}
		items = append(items, WaitAnyItem{
			TurnID:              t.ID,
			WorkerID:            t.WorkerID,
			WorkspaceID:         t.WorkspaceID,
			HarnessID:           t.HarnessID,
			State:               t.State,
			Progress:            t.Progress,
			AnswerAvailable:     t.AnswerAvailable,
			AnswerSource:        t.AnswerSource,
			Truncated:           trunc,
			Expired:             expired,
			ResultTruncated:     t.ResultTruncated,
			ResultBytes:         t.ResultBytes,
			NextCursor:          nextCursor,
			ElapsedSeconds:      t.ElapsedSeconds,
			IdleSeconds:         t.IdleSeconds,
			StreamEvents:        t.StreamEvents,
			StreamBytes:         t.StreamBytes,
			ErrorCode:           t.ErrorCode,
			ErrorMessage:        t.ErrorMessage,
			AfterVCS:            cloneVCSSnapshot(t.AfterVCS),
			PendingInteraction:  cloneInteractionView(t.PendingInteraction),
			LatestCommentarySeq: t.LatestCommentarySeq,
		})
		candidates = append(candidates, waitAnyCandidate{
			previewChunk: previewChunk,
			totalBytes:   totalBytes,
			comments:     comments,
		})
	}
	fitWaitAnyBudget(triggered, items, candidates, waitAnyMaxPayloadJSONBytes)
	return items, triggered, nil
}

// WaitAny monitors up to 16 turns concurrently in a single bounded call and
// returns immediately when any watched turn reaches a terminal or reconciliation
// state, or when waitDur expires.
func (s *Service) WaitAny(ctx context.Context, turnIDs []string, expectedWorkspaceID string, waitDur time.Duration) ([]WaitAnyItem, string, error) {
	if waitDur <= 0 || waitDur > automation.MaxWait {
		waitDur = automation.MaxWait
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(turnIDs))
	for _, raw := range turnIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			return nil, "", automation.Fail("invalid_parameters", "turn_ids entries must be non-empty")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > 16 {
		return nil, "", automation.Fail("invalid_parameters", "turn_ids must contain between 1 and 16 turn identifiers")
	}

	items, triggered, err := s.buildWaitAnyItems(ids, expectedWorkspaceID)
	if err != nil || triggered != "" {
		return items, triggered, err
	}

	type sub struct {
		id string
		ch chan struct{}
	}
	subs := make([]sub, 0, len(ids))
	for _, id := range ids {
		subs = append(subs, sub{id: id, ch: s.subscribeWaiter(id)})
	}
	stopFwd := make(chan struct{})
	defer func() {
		close(stopFwd)
		for _, sb := range subs {
			s.unsubscribeWaiter(sb.id, sb.ch)
		}
	}()

	items, triggered, err = s.buildWaitAnyItems(ids, expectedWorkspaceID)
	if err != nil || triggered != "" {
		return items, triggered, err
	}

	anyCh := make(chan string, len(subs))
	for _, sb := range subs {
		go func(id string, ch chan struct{}) {
			for {
				select {
				case <-stopFwd:
					return
				case <-ch:
					select {
					case anyCh <- id:
					default:
					}
				}
			}
		}(sb.id, sb.ch)
	}

	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return s.buildWaitAnyItems(ids, expectedWorkspaceID)
		case <-timer.C:
			return s.buildWaitAnyItems(ids, expectedWorkspaceID)
		case id := <-anyCh:
			t, gErr := s.GetTurn(id, expectedWorkspaceID)
			if gErr != nil {
				return nil, "", gErr
			}
			if shouldWakeCaller(t) {
				return s.buildWaitAnyItems(ids, expectedWorkspaceID)
			}
		}
	}
}

func (s *Service) subscribeWaiter(turnID string) chan struct{} {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.waiters[turnID] = append(s.waiters[turnID], ch)
	s.mu.Unlock()
	return ch
}

func (s *Service) unsubscribeWaiter(turnID string, target chan struct{}) {
	s.mu.Lock()
	list := s.waiters[turnID]
	for i, ch := range list {
		if ch == target {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(s.waiters, turnID)
	} else {
		s.waiters[turnID] = list
	}
	s.mu.Unlock()
}

func (s *Service) notifyWaiters(turnID string) {
	s.mu.Lock()
	list := append([]chan struct{}(nil), s.waiters[turnID]...)
	s.mu.Unlock()
	for _, ch := range list {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
