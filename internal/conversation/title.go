package conversation

import (
	"context"
	"time"
)

const (
	TitleSourceFallback  = "fallback"
	TitleSourceGenerated = "generated"

	titleSummaryTimeout  = 15 * time.Second
	maxConcurrentTitles  = 2
	maxCachedTitleTexts  = 32
	maxAttemptedTitleOps = 64
	maxQueuedTitleJobs   = 32
)

type titleSummaryJob struct {
	convID           string
	operation        string
	binding          Binding
	fallbackUserText string
	allowFallback    bool
}

type pendingOpCandidate struct {
	// A local filename may stand in for an empty first message in the UI.
	// Only text typed by the user can become the model's summary input.
	localFallback string
	text          string
	allowFallback bool
}

// TitleSummarizer is an optional runtime capability that generates a short topic title
// outside the conversation transcript and node generation slot.
type TitleSummarizer interface {
	SummarizeTitle(context.Context, TitleInput) (string, error)
}

func (s *Service) isFirstMessageCandidateLocked(item conversationRecord, currentOp string) bool {
	if item.Conversation.Title != "" || item.HasActivity {
		return false
	}
	convID := item.Conversation.ID
	if s.titleBackfillInFlight[convID] {
		return false
	}
	if _, queued := s.titleBackfillQueued[convID]; queued {
		return false
	}
	if item.LatestOperation != "" && item.LatestOperation != currentOp {
		prev, err := s.catalog.turn(item.LatestOperation)
		if err != nil || prev.Turn.Delivery != "rejected" {
			return false
		}
	}
	return true
}

func capMapSize[V any](m map[string]V, limit int) {
	if len(m) < limit {
		return
	}
	for k := range m {
		delete(m, k)
		return
	}
}

func upsertBoundedJob[T any](queue *[]T, index map[string]int, key string, job T, keyOf func(T) string) {
	if idx, exists := index[key]; exists {
		(*queue)[idx] = job
		return
	}
	if len(*queue) >= maxQueuedTitleJobs {
		evicted := (*queue)[0]
		*queue = (*queue)[1:]
		delete(index, keyOf(evicted))
		for i, queued := range *queue {
			index[keyOf(queued)] = i
		}
	}
	index[key] = len(*queue)
	*queue = append(*queue, job)
}

func popBoundedJob[T any](queue *[]T, index map[string]int, keyOf func(T) string) T {
	job := (*queue)[0]
	*queue = (*queue)[1:]
	delete(index, keyOf(job))
	for i, queued := range *queue {
		index[keyOf(queued)] = i
	}
	return job
}

func (s *Service) cachePendingOpTextLocked(request Request, allowFallback bool) {
	operation := request.Operation
	clipped := clipSummaryText(request.Text, maxSummaryInputRunes)
	if operation == "" || clipped == "" && len(request.ImageIDs) == 0 {
		return
	}
	if _, exists := s.firstUserText[operation]; exists {
		return
	}
	capMapSize(s.firstUserText, maxCachedTitleTexts)
	candidate := pendingOpCandidate{text: clipped, allowFallback: allowFallback}
	if allowFallback {
		candidate.localFallback = clipSummaryText(s.imageTitle(request), maxSummaryInputRunes)
	}
	s.firstUserText[operation] = candidate
}

func (s *Service) peekPendingOpCandidateLocked(operation string) pendingOpCandidate {
	return s.firstUserText[operation]
}

func (s *Service) dropPendingOpTextLocked(operation string) {
	delete(s.firstUserText, operation)
}

func (s *Service) cacheEarliestHistoryAnchorLocked(convID string, anchor historyAnchor) {
	anchor.userText = clipSummaryText(anchor.userText, maxSummaryInputRunes)
	if convID == "" || anchor.userText == "" {
		return
	}
	if existing, exists := s.earliestHistoryUser[convID]; exists && existing.messageID != "" {
		return
	}
	capMapSize(s.earliestHistoryUser, maxCachedTitleTexts)
	s.earliestHistoryUser[convID] = anchor
}

func (s *Service) maybeStartTitleSummary(convID, operation string, binding Binding, candidate pendingOpCandidate) {
	summarizer, ok := s.runtime.(TitleSummarizer)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.catalog.conversation(convID)
	if err != nil || item.Conversation.TitleSource == TitleSourceGenerated {
		return
	}
	job := titleSummaryJob{
		convID:           convID,
		operation:        operation,
		binding:          binding,
		fallbackUserText: clipSummaryText(candidate.text, maxSummaryInputRunes),
		allowFallback:    candidate.allowFallback,
	}
	s.enqueueOrStartSummaryLocked(summarizer, job)
}

func (s *Service) enqueueOrStartSummaryLocked(summarizer TitleSummarizer, job titleSummaryJob) {
	convID := job.convID
	if s.stopping || s.ctx.Err() != nil || s.titleInFlight[convID] || s.titleAttemptedOp[convID] == job.operation {
		return
	}
	item, err := s.catalog.conversation(convID)
	if err != nil || item.Conversation.TitleSource == TitleSourceGenerated {
		return
	}
	if len(s.titleInFlight) >= maxConcurrentTitles {
		upsertBoundedJob(&s.titleSummaryQueue, s.titleSummaryQueued, convID, job, func(j titleSummaryJob) string { return j.convID })
		return
	}
	s.startTitleSummaryLocked(summarizer, job)
}

func (s *Service) startTitleSummaryLocked(summarizer TitleSummarizer, job titleSummaryJob) {
	capMapSize(s.titleAttemptedOp, maxAttemptedTitleOps)
	s.titleInFlight[job.convID] = true
	s.titleAttemptedOp[job.convID] = job.operation
	earliestUser := s.earliestHistoryUser[job.convID]
	s.wg.Add(1)
	go s.runTitleSummary(summarizer, job, earliestUser)
}

func (s *Service) drainNextSummaryLocked(summarizer TitleSummarizer) {
	for len(s.titleSummaryQueue) > 0 && len(s.titleInFlight) < maxConcurrentTitles {
		if s.stopping || s.ctx.Err() != nil {
			return
		}
		job := popBoundedJob(&s.titleSummaryQueue, s.titleSummaryQueued, func(j titleSummaryJob) string { return j.convID })
		if s.titleInFlight[job.convID] || s.titleAttemptedOp[job.convID] == job.operation {
			continue
		}
		item, err := s.catalog.conversation(job.convID)
		if err != nil || item.Conversation.TitleSource == TitleSourceGenerated {
			continue
		}
		s.startTitleSummaryLocked(summarizer, job)
	}
}

func (s *Service) runTitleSummary(summarizer TitleSummarizer, job titleSummaryJob, cachedAnchor historyAnchor) {
	released := false
	defer func() {
		if !released {
			s.mu.Lock()
			if s.titleInFlight[job.convID] {
				delete(s.titleInFlight, job.convID)
				s.drainNextSummaryLocked(summarizer)
			}
			s.mu.Unlock()
		}
		s.wg.Done()
	}()
	titleCtx, cancel := context.WithTimeout(s.ctx, titleSummaryTimeout)
	defer cancel()
	input, readyForSummary := s.buildTitleSummaryInput(titleCtx, job, cachedAnchor)
	if input.RoleID == "" {
		input.RoleID = job.binding.Role
		if input.RoleID == "" {
			input.RoleID = DefaultRole
		}
	}
	if !readyForSummary || (input.UserText == "" && input.AssistantText == "") {
		s.mu.Lock()
		if !readyForSummary && s.titleAttemptedOp[job.convID] == job.operation {
			delete(s.titleAttemptedOp, job.convID)
		}
		delete(s.titleInFlight, job.convID)
		released = true
		s.drainNextSummaryLocked(summarizer)
		s.mu.Unlock()
		return
	}
	clean := ""
	if raw, err := summarizer.SummarizeTitle(titleCtx, input); err == nil {
		clean = SanitizeTitle(raw)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() {
		if !released {
			delete(s.titleInFlight, job.convID)
			released = true
			s.drainNextSummaryLocked(summarizer)
		}
	}()
	if s.stopping || s.ctx.Err() != nil {
		return
	}
	latest, err := s.catalog.conversation(job.convID)
	if err != nil || latest.Conversation.TitleSource == TitleSourceGenerated {
		return
	}
	if clean != "" {
		latest.Conversation.Title = clean
		latest.Conversation.TitleSource = TitleSourceGenerated
		if s.catalog.saveConversation(latest) == nil {
			delete(s.earliestHistoryUser, job.convID)
		}
		return
	}
	if latest.Conversation.Title == "" && input.UserText != "" {
		if fb := FallbackTitle(input.UserText); fb != "" {
			latest.Conversation.Title = fb
			latest.Conversation.TitleSource = TitleSourceFallback
			_ = s.catalog.saveConversation(latest)
		}
	}
}

func (s *Service) buildTitleSummaryInput(ctx context.Context, job titleSummaryJob, cachedAnchor historyAnchor) (TitleInput, bool) {
	page, histErr := s.runtime.History(ctx, job.binding, 0, "")
	if histErr != nil {
		if cachedAnchor.userText != "" {
			return TitleInput{UserText: cachedAnchor.userText}, true
		}
		if job.allowFallback && job.fallbackUserText != "" {
			return TitleInput{UserText: job.fallbackUserText}, true
		}
		return TitleInput{}, false
	}

	sample := extractTitleSampleWithMeta(page)
	if !page.HasMore {
		if sample.input.UserText != "" {
			s.mu.Lock()
			s.cacheEarliestHistoryAnchorLocked(job.convID, historyAnchor{
				userText:  sample.input.UserText,
				messageID: sample.userMessageID,
				turnID:    sample.turnID,
			})
			s.mu.Unlock()
			return sample.input, true
		}
		if cachedAnchor.userText != "" {
			return TitleInput{UserText: cachedAnchor.userText}, true
		}
		if job.allowFallback && job.fallbackUserText != "" {
			return TitleInput{UserText: job.fallbackUserText}, true
		}
		return TitleInput{}, true
	}

	anchor := cachedAnchor
	if anchor.userText == "" {
		_, scanned, ok, _ := s.scanEarliestHistoryTitle(ctx, job.binding, page, 0)
		if !ok {
			return TitleInput{}, false
		}
		if scanned.userText != "" {
			anchor = scanned
			s.mu.Lock()
			s.cacheEarliestHistoryAnchorLocked(job.convID, anchor)
			s.mu.Unlock()
		}
	}
	if anchor.userText == "" {
		if job.allowFallback && job.fallbackUserText != "" {
			return TitleInput{UserText: job.fallbackUserText}, true
		}
		return TitleInput{}, false
	}
	if anchorsMatch(anchor, sample) {
		return sample.input, true
	}
	return TitleInput{UserText: anchor.userText}, true
}

func anchorsMatch(anchor historyAnchor, sample titleSample) bool {
	if anchor.messageID != "" && sample.userMessageID != "" {
		return anchor.messageID == sample.userMessageID
	}
	if anchor.turnID != "" && sample.turnID != "" {
		return anchor.turnID == sample.turnID
	}
	return false
}
