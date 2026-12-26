package conversation

import (
	"context"
	"sync"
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

// titleCoordinator owns the two-stage title summary and legacy history backfill
// schedulers. It shares Service's mu, wg, ctx, and catalog so admission,
// configuration switches, and shutdown remain strictly atomic.
type titleCoordinator struct {
	mu               *sync.Mutex
	wg               *sync.WaitGroup
	ctx              context.Context
	catalog          *catalog
	runtime          func() Runtime
	isStopping       func() bool
	isConfiguring    func() bool
	imageTitle       func(Request) string
	firstUserText    map[string]pendingOpCandidate
	earliestHistory  map[string]historyAnchor
	summaryInFlight  map[string]bool
	attemptedOp      map[string]string
	summaryQueue     []titleSummaryJob
	summaryQueued    map[string]int
	backfillInFlight map[string]bool
	backfillDone     map[string]bool
	backfillQueue    []titleBackfillJob
	backfillQueued   map[string]int
}

func newTitleCoordinator(s *Service) *titleCoordinator {
	return &titleCoordinator{
		mu:               &s.mu,
		wg:               &s.wg,
		ctx:              s.ctx,
		catalog:          &s.catalog,
		runtime:          func() Runtime { return s.runtime },
		isStopping:       func() bool { return s.stopping },
		isConfiguring:    func() bool { return s.configuring },
		imageTitle:       func(r Request) string { return s.mediaDrafts.imageTitle(r) },
		firstUserText:    map[string]pendingOpCandidate{},
		earliestHistory:  map[string]historyAnchor{},
		summaryInFlight:  map[string]bool{},
		attemptedOp:      map[string]string{},
		summaryQueued:    map[string]int{},
		backfillInFlight: map[string]bool{},
		backfillDone:     map[string]bool{},
		backfillQueued:   map[string]int{},
	}
}

func (t *titleCoordinator) hasPendingJobLocked(convID string) bool {
	if t.summaryInFlight[convID] || t.backfillInFlight[convID] {
		return true
	}
	if _, ok := t.summaryQueued[convID]; ok {
		return true
	}
	_, ok := t.backfillQueued[convID]
	return ok
}

func (t *titleCoordinator) markPendingLocked(dst map[string]bool) {
	for id := range t.summaryInFlight {
		dst[id] = true
	}
	for id := range t.summaryQueued {
		dst[id] = true
	}
	for id := range t.backfillInFlight {
		dst[id] = true
	}
	for id := range t.backfillQueued {
		dst[id] = true
	}
}

func (t *titleCoordinator) isFirstMessageCandidateLocked(item conversationRecord, currentOp string) bool {
	if item.Conversation.Title != "" || item.HasActivity {
		return false
	}
	convID := item.Conversation.ID
	if t.backfillInFlight[convID] {
		return false
	}
	if _, queued := t.backfillQueued[convID]; queued {
		return false
	}
	if item.LatestOperation != "" && item.LatestOperation != currentOp {
		prev, err := t.catalog.turn(item.LatestOperation)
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

func (t *titleCoordinator) cachePendingOpTextLocked(request Request, allowFallback bool) {
	operation := request.Operation
	clipped := clipSummaryText(request.Text, maxSummaryInputRunes)
	if operation == "" || clipped == "" && len(request.ImageIDs) == 0 {
		return
	}
	if _, exists := t.firstUserText[operation]; exists {
		return
	}
	capMapSize(t.firstUserText, maxCachedTitleTexts)
	candidate := pendingOpCandidate{text: clipped, allowFallback: allowFallback}
	if allowFallback {
		candidate.localFallback = clipSummaryText(t.imageTitle(request), maxSummaryInputRunes)
	}
	t.firstUserText[operation] = candidate
}

func (t *titleCoordinator) peekPendingOpCandidateLocked(operation string) pendingOpCandidate {
	return t.firstUserText[operation]
}

func (t *titleCoordinator) dropPendingOpTextLocked(operation string) {
	delete(t.firstUserText, operation)
}

func (t *titleCoordinator) cacheEarliestHistoryAnchorLocked(convID string, anchor historyAnchor) {
	anchor.userText = clipSummaryText(anchor.userText, maxSummaryInputRunes)
	if convID == "" || anchor.userText == "" {
		return
	}
	if existing, exists := t.earliestHistory[convID]; exists && existing.messageID != "" {
		return
	}
	capMapSize(t.earliestHistory, maxCachedTitleTexts)
	t.earliestHistory[convID] = anchor
}

func (t *titleCoordinator) maybeStartSummary(convID, operation string, binding Binding, candidate pendingOpCandidate) {
	summarizer, ok := asTitleSummarizer(t.runtime())
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	item, err := t.catalog.conversation(convID)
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
	t.enqueueOrStartSummaryLocked(summarizer, job)
}

func (t *titleCoordinator) enqueueOrStartSummaryLocked(summarizer TitleSummarizer, job titleSummaryJob) {
	convID := job.convID
	if t.isStopping() || t.ctx.Err() != nil || t.summaryInFlight[convID] || t.attemptedOp[convID] == job.operation {
		return
	}
	item, err := t.catalog.conversation(convID)
	if err != nil || item.Conversation.TitleSource == TitleSourceGenerated {
		return
	}
	if len(t.summaryInFlight) >= maxConcurrentTitles {
		upsertBoundedJob(&t.summaryQueue, t.summaryQueued, convID, job, func(j titleSummaryJob) string { return j.convID })
		return
	}
	t.startSummaryLocked(summarizer, job)
}

func (t *titleCoordinator) startSummaryLocked(summarizer TitleSummarizer, job titleSummaryJob) {
	capMapSize(t.attemptedOp, maxAttemptedTitleOps)
	t.summaryInFlight[job.convID] = true
	t.attemptedOp[job.convID] = job.operation
	earliestUser := t.earliestHistory[job.convID]
	t.wg.Add(1)
	go t.runSummary(summarizer, job, earliestUser)
}

func (t *titleCoordinator) drainNextSummaryLocked(summarizer TitleSummarizer) {
	for len(t.summaryQueue) > 0 && len(t.summaryInFlight) < maxConcurrentTitles {
		if t.isStopping() || t.ctx.Err() != nil {
			return
		}
		job := popBoundedJob(&t.summaryQueue, t.summaryQueued, func(j titleSummaryJob) string { return j.convID })
		if t.summaryInFlight[job.convID] || t.attemptedOp[job.convID] == job.operation {
			continue
		}
		item, err := t.catalog.conversation(job.convID)
		if err != nil || item.Conversation.TitleSource == TitleSourceGenerated {
			continue
		}
		t.startSummaryLocked(summarizer, job)
	}
}

func (t *titleCoordinator) runSummary(summarizer TitleSummarizer, job titleSummaryJob, cachedAnchor historyAnchor) {
	released := false
	defer func() {
		if !released {
			t.mu.Lock()
			if t.summaryInFlight[job.convID] {
				delete(t.summaryInFlight, job.convID)
				t.drainNextSummaryLocked(summarizer)
			}
			t.mu.Unlock()
		}
		t.wg.Done()
	}()
	titleCtx, cancel := context.WithTimeout(t.ctx, titleSummaryTimeout)
	defer cancel()
	input, readyForSummary := t.buildSummaryInput(titleCtx, job, cachedAnchor)
	if input.RoleID == "" {
		input.RoleID = job.binding.Role
		if input.RoleID == "" {
			input.RoleID = DefaultRole
		}
	}
	if !readyForSummary || (input.UserText == "" && input.AssistantText == "") {
		t.mu.Lock()
		if !readyForSummary && t.attemptedOp[job.convID] == job.operation {
			delete(t.attemptedOp, job.convID)
		}
		delete(t.summaryInFlight, job.convID)
		released = true
		t.drainNextSummaryLocked(summarizer)
		t.mu.Unlock()
		return
	}
	clean := ""
	if raw, err := summarizer.SummarizeTitle(titleCtx, input); err == nil {
		clean = SanitizeTitle(raw)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() {
		if !released {
			delete(t.summaryInFlight, job.convID)
			released = true
			t.drainNextSummaryLocked(summarizer)
		}
	}()
	if t.isStopping() || t.ctx.Err() != nil {
		return
	}
	latest, err := t.catalog.conversation(job.convID)
	if err != nil || latest.Conversation.TitleSource == TitleSourceGenerated {
		return
	}
	if clean != "" {
		latest.Conversation.Title = clean
		latest.Conversation.TitleSource = TitleSourceGenerated
		if t.catalog.saveConversation(latest) == nil {
			delete(t.earliestHistory, job.convID)
		}
		return
	}
	if latest.Conversation.Title == "" && input.UserText != "" {
		if fb := FallbackTitle(input.UserText); fb != "" {
			latest.Conversation.Title = fb
			latest.Conversation.TitleSource = TitleSourceFallback
			_ = t.catalog.saveConversation(latest)
		}
	}
}

func (t *titleCoordinator) buildSummaryInput(ctx context.Context, job titleSummaryJob, cachedAnchor historyAnchor) (TitleInput, bool) {
	page, histErr := t.runtime().History(ctx, job.binding, 0, "")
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
			t.mu.Lock()
			t.cacheEarliestHistoryAnchorLocked(job.convID, historyAnchor{
				userText:  sample.input.UserText,
				messageID: sample.userMessageID,
				turnID:    sample.turnID,
			})
			t.mu.Unlock()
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
		_, scanned, ok, _ := t.scanEarliestHistoryTitle(ctx, job.binding, page, 0)
		if !ok {
			return TitleInput{}, false
		}
		if scanned.userText != "" {
			anchor = scanned
			t.mu.Lock()
			t.cacheEarliestHistoryAnchorLocked(job.convID, anchor)
			t.mu.Unlock()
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
