package conversation

import (
	"context"
	"time"
)

const (
	maxLegacyBackfillPages = 20
	legacyBackfillTimeout  = 10 * time.Second
	maxConcurrentBackfills = 2
)

type titleBackfillJob struct {
	convID      string
	binding     Binding
	initialPage Page
	startOffset int
}

func (s *Service) backfillHistoryConversation(item conversationRecord, page Page, startOffset int) Conversation {
	if len(page.Messages) == 0 && !page.HasMore {
		if snap, err := s.conversationSnapshot(item.Conversation.ID); err == nil {
			return snap
		}
		return item.Conversation
	}
	fb := ""
	var earliestAnchor historyAnchor
	if !page.HasMore {
		earliestAnchor = firstUserAnchorFromPage(page)
		if item.Conversation.Title == "" {
			raw := earliestAnchor.userText
			if raw == "" {
				raw = firstVisibleTextFromPage(page)
			}
			fb = FallbackTitle(raw)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if earliestAnchor.userText != "" {
		s.cacheEarliestHistoryAnchorLocked(item.Conversation.ID, earliestAnchor)
	}
	current, err := s.catalog.conversation(item.Conversation.ID)
	if err != nil {
		return item.Conversation
	}
	changed := false
	if len(page.Messages) > 0 && (!current.ActivityTracked || !current.HasActivity) {
		current.ActivityTracked = true
		current.HasActivity = true
		changed = true
	}
	if current.Conversation.Title == "" {
		if !page.HasMore && fb != "" {
			current.Conversation.Title = fb
			current.Conversation.TitleSource = TitleSourceFallback
			changed = true
		} else if page.HasMore {
			if changed {
				_ = s.catalog.saveConversation(current)
				changed = false
			}
			effectiveOffset := startOffset
			if page.Reset {
				effectiveOffset = 0
			}
			s.enqueueOrStartBackfillLocked(titleBackfillJob{
				convID:      current.Conversation.ID,
				binding:     current.Binding,
				initialPage: page,
				startOffset: effectiveOffset,
			})
		}
	}
	if changed {
		_ = s.catalog.saveConversation(current)
	}
	out := current.Conversation
	out.TitlePending = s.hasTitleJobLocked(out.ID)
	return out
}

func (s *Service) enqueueOrStartBackfillLocked(job titleBackfillJob) {
	convID := job.convID
	if s.stopping || s.ctx.Err() != nil || s.titleBackfillInFlight[convID] || s.titleBackfillDone[convID] {
		return
	}
	current, err := s.catalog.conversation(convID)
	if err != nil || current.Conversation.Title != "" {
		return
	}
	job.binding = current.Binding
	if s.configuring || len(s.titleBackfillInFlight) >= maxConcurrentBackfills {
		upsertBoundedJob(&s.titleBackfillQueue, s.titleBackfillQueued, convID, job, func(j titleBackfillJob) string { return j.convID })
		return
	}
	s.startBackfillLocked(job)
}

func (s *Service) startBackfillLocked(job titleBackfillJob) {
	s.titleBackfillInFlight[job.convID] = true
	s.wg.Add(1)
	go s.runLegacyTitleBackfill(job)
}

func (s *Service) drainNextBackfillLocked() {
	for len(s.titleBackfillQueue) > 0 && len(s.titleBackfillInFlight) < maxConcurrentBackfills {
		if s.stopping || s.configuring || s.ctx.Err() != nil {
			return
		}
		job := popBoundedJob(&s.titleBackfillQueue, s.titleBackfillQueued, func(j titleBackfillJob) string { return j.convID })
		if s.titleBackfillInFlight[job.convID] || s.titleBackfillDone[job.convID] {
			continue
		}
		current, err := s.catalog.conversation(job.convID)
		if err != nil || current.Conversation.Title != "" {
			continue
		}
		job.binding = current.Binding
		s.startBackfillLocked(job)
	}
}

func (s *Service) runLegacyTitleBackfill(job titleBackfillJob) {
	released := false
	defer func() {
		if !released {
			s.mu.Lock()
			if s.titleBackfillInFlight[job.convID] {
				delete(s.titleBackfillInFlight, job.convID)
				s.drainNextBackfillLocked()
			}
			s.mu.Unlock()
		}
		s.wg.Done()
	}()
	backfillCtx, cancel := context.WithTimeout(s.ctx, legacyBackfillTimeout)
	defer cancel()
	fb, anchor, completed, sawMessages := s.scanEarliestHistoryTitle(backfillCtx, job.binding, job.initialPage, job.startOffset)
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() {
		if !released {
			delete(s.titleBackfillInFlight, job.convID)
			released = true
			s.drainNextBackfillLocked()
		}
	}()
	if s.stopping || s.ctx.Err() != nil {
		return
	}
	if completed && anchor.userText != "" {
		s.cacheEarliestHistoryAnchorLocked(job.convID, anchor)
	}
	latest, err := s.catalog.conversation(job.convID)
	if err != nil {
		return
	}
	changed := false
	if sawMessages && (!latest.ActivityTracked || !latest.HasActivity) {
		latest.ActivityTracked = true
		latest.HasActivity = true
		changed = true
	}
	if latest.Conversation.Title == "" && fb != "" {
		latest.Conversation.Title = fb
		latest.Conversation.TitleSource = TitleSourceFallback
		changed = true
	}
	if changed {
		_ = s.catalog.saveConversation(latest)
	}
	if completed || latest.Conversation.Title != "" {
		capMapSize(s.titleBackfillDone, maxAttemptedTitleOps)
		s.titleBackfillDone[job.convID] = true
	}
}

func (s *Service) scanEarliestHistoryTitle(ctx context.Context, binding Binding, initialPage Page, startOffset int) (string, historyAnchor, bool, bool) {
	earliestAnchor := firstUserAnchorFromPage(initialPage)
	earliestAny := firstVisibleTextFromPage(initialPage)
	sawMessages := len(initialPage.Messages) > 0
	prevOffset := startOffset
	nextOffset := initialPage.Next
	cursor := initialPage.Cursor
	hasMore := initialPage.HasMore
	scanFailed := false
	scanReset := false

	for pages := 0; hasMore && pages < maxLegacyBackfillPages; pages++ {
		if nextOffset <= prevOffset {
			return "", historyAnchor{}, false, sawMessages
		}
		prevOffset = nextOffset
		older, err := s.runtime.History(ctx, binding, nextOffset, cursor)
		if err != nil {
			scanFailed = true
			break
		}
		if older.Reset {
			scanReset = true
			break
		}
		if len(older.Messages) > 0 {
			sawMessages = true
		}
		if anchor := firstUserAnchorFromPage(older); anchor.userText != "" {
			earliestAnchor = anchor
		}
		if a := firstVisibleTextFromPage(older); a != "" {
			earliestAny = a
		}
		hasMore = older.HasMore
		nextOffset = older.Next
		if older.Cursor != "" {
			cursor = older.Cursor
		}
	}

	if scanReset {
		return "", historyAnchor{}, false, sawMessages
	}
	raw := earliestAnchor.userText
	if raw == "" && !scanFailed {
		raw = earliestAny
	}
	return FallbackTitle(raw), earliestAnchor, !scanFailed, sawMessages
}
