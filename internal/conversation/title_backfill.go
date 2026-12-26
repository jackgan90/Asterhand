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

func (t *titleCoordinator) backfillHistoryConversation(item conversationRecord, page Page, startOffset int) Conversation {
	if len(page.Messages) == 0 && !page.HasMore {
		t.mu.Lock()
		defer t.mu.Unlock()
		current, err := t.catalog.conversation(item.Conversation.ID)
		if err != nil {
			return item.Conversation
		}
		out := current.Conversation
		out.TitlePending = t.hasPendingJobLocked(out.ID)
		return out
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
	t.mu.Lock()
	defer t.mu.Unlock()
	if earliestAnchor.userText != "" {
		t.cacheEarliestHistoryAnchorLocked(item.Conversation.ID, earliestAnchor)
	}
	current, err := t.catalog.conversation(item.Conversation.ID)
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
				_ = t.catalog.saveConversation(current)
				changed = false
			}
			effectiveOffset := startOffset
			if page.Reset {
				effectiveOffset = 0
			}
			t.enqueueOrStartBackfillLocked(titleBackfillJob{
				convID:      current.Conversation.ID,
				binding:     current.Binding,
				initialPage: page,
				startOffset: effectiveOffset,
			})
		}
	}
	if changed {
		_ = t.catalog.saveConversation(current)
	}
	out := current.Conversation
	out.TitlePending = t.hasPendingJobLocked(out.ID)
	return out
}

func (t *titleCoordinator) enqueueOrStartBackfillLocked(job titleBackfillJob) {
	convID := job.convID
	if t.isStopping() || t.ctx.Err() != nil || t.backfillInFlight[convID] || t.backfillDone[convID] {
		return
	}
	current, err := t.catalog.conversation(convID)
	if err != nil || current.Conversation.Title != "" {
		return
	}
	job.binding = current.Binding
	if t.isConfiguring() || len(t.backfillInFlight) >= maxConcurrentBackfills {
		upsertBoundedJob(&t.backfillQueue, t.backfillQueued, convID, job, func(j titleBackfillJob) string { return j.convID })
		return
	}
	t.startBackfillLocked(job)
}

func (t *titleCoordinator) startBackfillLocked(job titleBackfillJob) {
	t.backfillInFlight[job.convID] = true
	t.wg.Add(1)
	go t.runLegacyBackfill(job)
}

func (t *titleCoordinator) drainNextBackfillLocked() {
	for len(t.backfillQueue) > 0 && len(t.backfillInFlight) < maxConcurrentBackfills {
		if t.isStopping() || t.isConfiguring() || t.ctx.Err() != nil {
			return
		}
		job := popBoundedJob(&t.backfillQueue, t.backfillQueued, func(j titleBackfillJob) string { return j.convID })
		if t.backfillInFlight[job.convID] || t.backfillDone[job.convID] {
			continue
		}
		current, err := t.catalog.conversation(job.convID)
		if err != nil || current.Conversation.Title != "" {
			continue
		}
		job.binding = current.Binding
		t.startBackfillLocked(job)
	}
}

func (t *titleCoordinator) runLegacyBackfill(job titleBackfillJob) {
	released := false
	defer func() {
		if !released {
			t.mu.Lock()
			if t.backfillInFlight[job.convID] {
				delete(t.backfillInFlight, job.convID)
				t.drainNextBackfillLocked()
			}
			t.mu.Unlock()
		}
		t.wg.Done()
	}()
	backfillCtx, cancel := context.WithTimeout(t.ctx, legacyBackfillTimeout)
	defer cancel()
	fb, anchor, completed, sawMessages := t.scanEarliestHistoryTitle(backfillCtx, job.binding, job.initialPage, job.startOffset)
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() {
		if !released {
			delete(t.backfillInFlight, job.convID)
			released = true
			t.drainNextBackfillLocked()
		}
	}()
	if t.isStopping() || t.ctx.Err() != nil {
		return
	}
	if completed && anchor.userText != "" {
		t.cacheEarliestHistoryAnchorLocked(job.convID, anchor)
	}
	latest, err := t.catalog.conversation(job.convID)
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
		_ = t.catalog.saveConversation(latest)
	}
	if completed || latest.Conversation.Title != "" {
		capMapSize(t.backfillDone, maxAttemptedTitleOps)
		t.backfillDone[job.convID] = true
	}
}

func (t *titleCoordinator) scanEarliestHistoryTitle(ctx context.Context, binding Binding, initialPage Page, startOffset int) (string, historyAnchor, bool, bool) {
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
		older, err := t.runtime().History(ctx, binding, nextOffset, cursor)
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
