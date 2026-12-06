package conversation

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	TitleSourceFallback  = "fallback"
	TitleSourceGenerated = "generated"

	maxTitleRunes          = 48
	maxTitleBytes          = 160
	fallbackDisplayWidth   = 36
	maxSummaryInputRunes   = 500
	titleSummaryTimeout    = 15 * time.Second
	maxConcurrentTitles    = 2
	maxCachedTitleTexts    = 32
	maxAttemptedTitleOps   = 64
	maxQueuedTitleJobs     = 32
	maxLegacyBackfillPages = 20
	legacyBackfillTimeout  = 10 * time.Second
	maxConcurrentBackfills = 2
)

type titleSummaryJob struct {
	convID           string
	operation        string
	binding          Binding
	fallbackUserText string
	allowFallback    bool
}

type titleBackfillJob struct {
	convID      string
	binding     Binding
	initialPage Page
	startOffset int
}

type pendingOpCandidate struct {
	text          string
	allowFallback bool
}

type historyAnchor struct {
	userText  string
	messageID string
	turnID    string
}

type titleSample struct {
	input         TitleInput
	userMessageID string
	turnID        string
}

// Exempted in internal/i18n/guard-rules.json: sanitization rules for CJK/English LLM titles.
var (
	titleStripPrefixes   = []string{"对话标题：", "对话标题:", "标题：", "标题:", "主题：", "主题:", "title:", "topic:"}
	titleWrapPairs       = [][2]string{{"\"", "\""}, {"'", "'"}, {"“", "”"}, {"‘", "’"}, {"「", "」"}, {"『", "』"}, {"《", "》"}, {"【", "】"}, {"**", "**"}, {"`", "`"}}
	titleTrimSuffixRunes = "。.：:；;，,"
)

// TitleInput holds bounded plain-text excerpts from the first turn for background summarization.
type TitleInput struct {
	UserText      string
	AssistantText string
}

// TitleSummarizer is an optional runtime capability that generates a short topic title
// outside the conversation transcript and node generation slot.
type TitleSummarizer interface {
	SummarizeTitle(context.Context, TitleInput) (string, error)
}

// FallbackTitle builds a compact, single-line preview title from a user message.
func FallbackTitle(text string) string {
	cleaned := cleanMarkdownLineText(text)
	if cleaned == "" {
		return ""
	}
	return truncateDisplayWidth(cleaned, fallbackDisplayWidth, maxTitleBytes)
}

// SanitizeTitle normalizes a model-generated title into a bounded single-line display string.
func SanitizeTitle(raw string) string {
	line := firstMeaningfulLine(raw)
	if line == "" {
		return ""
	}
	line = stripControlAndCollapse(line)
	for {
		before := line
		lower := strings.ToLower(line)
		for _, prefix := range titleStripPrefixes {
			if strings.HasPrefix(lower, strings.ToLower(prefix)) {
				line = strings.TrimSpace(line[len(prefix):])
				break
			}
		}
		for _, pair := range titleWrapPairs {
			if len(line) > len(pair[0])+len(pair[1]) && strings.HasPrefix(line, pair[0]) && strings.HasSuffix(line, pair[1]) {
				line = strings.TrimSpace(line[len(pair[0]) : len(line)-len(pair[1])])
			}
		}
		line = strings.TrimRight(line, titleTrimSuffixRunes)
		if line == before {
			break
		}
	}
	line = stripControlAndCollapse(line)
	if line == "" || isPunctuationOnly(line) {
		return ""
	}
	return truncateRunesAndBytes(line, maxTitleRunes, maxTitleBytes)
}

func firstMeaningfulLine(raw string) string {
	for _, part := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" || strings.HasPrefix(trimmed, "```") || isPunctuationOnly(trimmed) {
			continue
		}
		return trimmed
	}
	return ""
}

func cleanMarkdownLineText(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "```") {
			continue
		}
		trimmed = stripMarkdownPrefix(trimmed)
		trimmed = strings.ReplaceAll(trimmed, "`", "")
		trimmed = strings.ReplaceAll(trimmed, "**", "")
		if trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return stripControlAndCollapse(strings.Join(parts, " "))
}

func stripMarkdownPrefix(line string) string {
	for {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "#"):
			rest := strings.TrimLeft(trimmed, "#")
			if rest != "" && unicode.IsSpace(rune(rest[0])) {
				line = rest
				continue
			}
		case strings.HasPrefix(trimmed, ">"):
			line = trimmed[1:]
			continue
		case len(trimmed) >= 2 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && trimmed[1] == ' ':
			line = trimmed[2:]
			continue
		}
		if dot := strings.IndexByte(trimmed, '.'); dot > 0 && dot <= 3 && dot+1 < len(trimmed) && trimmed[dot+1] == ' ' {
			digits := true
			for i := 0; i < dot; i++ {
				if trimmed[i] < '0' || trimmed[i] > '9' {
					digits = false
					break
				}
			}
			if digits {
				line = trimmed[dot+2:]
				continue
			}
		}
		return trimmed
	}
}

func stripControlAndCollapse(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if unicode.IsControl(r) || r == '\uFFFD' {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func isPunctuationOnly(text string) bool {
	for _, r := range text {
		if !unicode.IsPunct(r) && !unicode.IsSymbol(r) && !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func runeDisplayWidth(r rune) int {
	if r < 0x80 {
		return 1
	}
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
		(r >= 0xFF00 && r <= 0xFFEF) || (r >= 0x3000 && r <= 0x303F) {
		return 2
	}
	return 1
}

func truncateDisplayWidth(text string, maxWidth, maxBytes int) string {
	runes := []rune(text)
	width := 0
	bytes := 0
	cut := 0
	exceeded := false
	for i, r := range runes {
		w := runeDisplayWidth(r)
		rl := utf8.RuneLen(r)
		if width+w > maxWidth || bytes+rl > maxBytes {
			exceeded = true
			break
		}
		width += w
		bytes += rl
		cut = i + 1
	}
	if !exceeded {
		return text
	}
	ellipsisBytes := utf8.RuneLen('…')
	for cut > 0 && (width+1 > maxWidth || bytes+ellipsisBytes > maxBytes) {
		cut--
		width -= runeDisplayWidth(runes[cut])
		bytes -= utf8.RuneLen(runes[cut])
	}
	if cut > 0 && cut < len(runes) && runes[cut-1] < 0x80 && runes[cut] < 0x80 && !unicode.IsSpace(runes[cut]) {
		for space := cut - 1; space > 0 && cut-space <= 8; space-- {
			if unicode.IsSpace(runes[space]) {
				cut = space
				break
			}
		}
	}
	out := strings.TrimSpace(string(runes[:cut]))
	if out == "" && len(runes) > 0 {
		return string(runes[:1])
	}
	return out + "…"
}

func truncateRunesAndBytes(text string, maxRunes, maxBytes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes && len(text) <= maxBytes {
		return text
	}
	ellipsisBytes := utf8.RuneLen('…')
	limit := min(len(runes), max(1, maxRunes-1))
	bytes := 0
	cut := 0
	for i := 0; i < limit; i++ {
		rl := utf8.RuneLen(runes[i])
		if bytes+rl+ellipsisBytes > maxBytes {
			break
		}
		bytes += rl
		cut = i + 1
	}
	out := strings.TrimSpace(string(runes[:cut]))
	if out == "" {
		return string(runes[:1])
	}
	return out + "…"
}

func clipSummaryText(text string, maxRunes int) string {
	var b strings.Builder
	for _, r := range text {
		if r == '\r' {
			continue
		}
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	trimmed := strings.TrimSpace(b.String())
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed
	}
	return strings.TrimSpace(string(runes[:maxRunes]))
}

func messagePlainText(msg Message) string {
	var b strings.Builder
	for _, block := range msg.Blocks {
		if block.Type != "text" || strings.TrimSpace(block.Text) == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(block.Text)
	}
	return strings.TrimSpace(b.String())
}

func firstUserAnchorFromPage(page Page) historyAnchor {
	for _, msg := range page.Messages {
		if msg.Role != "user" {
			continue
		}
		if text := messagePlainText(msg); text != "" {
			return historyAnchor{
				userText:  clipSummaryText(text, maxSummaryInputRunes),
				messageID: msg.ID,
				turnID:    msg.Turn,
			}
		}
	}
	return historyAnchor{}
}

func firstUserTextFromPage(page Page) string {
	return firstUserAnchorFromPage(page).userText
}

func firstVisibleTextFromPage(page Page) string {
	for _, msg := range page.Messages {
		if text := messagePlainText(msg); text != "" {
			return text
		}
	}
	return ""
}

func extractTitleSample(page Page) TitleInput {
	return extractTitleSampleWithMeta(page).input
}

func extractTitleSampleWithMeta(page Page) titleSample {
	if sample := extractTurnMatchedSample(page); sample.input.UserText != "" {
		return sample
	}
	var out titleSample
	for _, msg := range page.Messages {
		text := messagePlainText(msg)
		if text == "" {
			continue
		}
		if msg.Role == "user" {
			if out.input.UserText != "" {
				break
			}
			out.input.UserText = clipSummaryText(text, maxSummaryInputRunes)
			out.userMessageID = msg.ID
			out.turnID = msg.Turn
		} else if msg.Role == "assistant" && out.input.UserText != "" && out.input.AssistantText == "" {
			out.input.AssistantText = clipSummaryText(text, maxSummaryInputRunes)
		}
	}
	return out
}

func extractTurnMatchedSample(page Page) titleSample {
	targetTurn := ""
	var userText, userMessageID string
	for _, msg := range page.Messages {
		if msg.Role != "user" || msg.Turn == "" {
			continue
		}
		if text := messagePlainText(msg); text != "" {
			targetTurn = msg.Turn
			userText = clipSummaryText(text, maxSummaryInputRunes)
			userMessageID = msg.ID
			break
		}
	}
	if targetTurn == "" {
		return titleSample{}
	}
	var assistantText string
	for _, msg := range page.Messages {
		if msg.Turn != targetTurn || msg.Role != "assistant" {
			continue
		}
		if text := messagePlainText(msg); text != "" {
			assistantText = clipSummaryText(text, maxSummaryInputRunes)
		}
	}
	return titleSample{
		input:         TitleInput{UserText: userText, AssistantText: assistantText},
		userMessageID: userMessageID,
		turnID:        targetTurn,
	}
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

func (s *Service) cachePendingOpTextLocked(operation, text string, allowFallback bool) {
	clipped := clipSummaryText(text, maxSummaryInputRunes)
	if operation == "" || clipped == "" {
		return
	}
	if _, exists := s.firstUserText[operation]; exists {
		return
	}
	capMapSize(s.firstUserText, maxCachedTitleTexts)
	s.firstUserText[operation] = pendingOpCandidate{text: clipped, allowFallback: allowFallback}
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

func (s *Service) hasQueuedOrActiveSendLocked(convID string) bool {
	if s.active != nil && s.active.Turn.Conversation == convID && s.active.Turn.Delivery != "rejected" {
		return true
	}
	for _, entry := range s.queue {
		if entry.item.Kind == "send" && entry.item.Conversation == convID {
			return true
		}
	}
	return false
}

func (s *Service) queuedFirstTextLocked(convID string) string {
	for _, entry := range s.queue {
		if entry.item.Kind == "send" && entry.item.Conversation == convID && entry.request.Text != "" {
			return entry.request.Text
		}
	}
	return ""
}

type listViewSnapshot struct {
	queuedSend    map[string]bool
	queuedPreview map[string]string
	titlePending  map[string]bool
}

func (s *Service) hasTitleJobLocked(convID string) bool {
	if s.titleInFlight[convID] || s.titleBackfillInFlight[convID] {
		return true
	}
	if _, ok := s.titleSummaryQueued[convID]; ok {
		return true
	}
	_, ok := s.titleBackfillQueued[convID]
	return ok
}

func (s *Service) conversationSnapshot(convID string) (Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.catalog.conversation(convID)
	if err != nil {
		return Conversation{}, err
	}
	conv := item.Conversation
	conv.TitlePending = s.hasTitleJobLocked(conv.ID)
	return conv, nil
}

func (s *Service) listSnapshotLocked() listViewSnapshot {
	snap := listViewSnapshot{
		queuedSend:    map[string]bool{},
		queuedPreview: map[string]string{},
		titlePending:  map[string]bool{},
	}
	for id := range s.titleInFlight {
		snap.titlePending[id] = true
	}
	for id := range s.titleSummaryQueued {
		snap.titlePending[id] = true
	}
	for id := range s.titleBackfillInFlight {
		snap.titlePending[id] = true
	}
	for id := range s.titleBackfillQueued {
		snap.titlePending[id] = true
	}
	if s.active != nil && s.active.Turn.Delivery != "rejected" {
		snap.queuedSend[s.active.Turn.Conversation] = true
	}
	for _, entry := range s.queue {
		if entry.item.Kind != "send" {
			continue
		}
		id := entry.item.Conversation
		snap.queuedSend[id] = true
		if _, exists := snap.queuedPreview[id]; !exists {
			if preview := FallbackTitle(entry.request.Text); preview != "" {
				snap.queuedPreview[id] = preview
			}
		}
	}
	return snap
}

func (snap listViewSnapshot) visible(record conversationRecord) bool {
	if snap.queuedSend[record.Conversation.ID] {
		return true
	}
	if record.ActivityTracked {
		return record.HasActivity
	}
	return record.LatestOperation != ""
}

func (snap listViewSnapshot) decorate(conv Conversation) Conversation {
	if conv.Title == "" {
		if preview := snap.queuedPreview[conv.ID]; preview != "" {
			conv.Title = preview
			conv.TitleSource = TitleSourceFallback
		}
	}
	if snap.titlePending[conv.ID] {
		conv.TitlePending = true
	}
	return conv
}

func (s *Service) reconcileLegacyActivity() error {
	records, err := s.catalog.turns()
	if err != nil {
		return err
	}
	hasNonRejected := make(map[string]bool)
	hasRejected := make(map[string]bool)
	for _, record := range records {
		if record.Turn.Delivery == "rejected" {
			hasRejected[record.Turn.Conversation] = true
		} else {
			hasNonRejected[record.Turn.Conversation] = true
		}
	}
	var intents []queueIntent
	if err := s.catalog.store.List("chat-intent", &intents); err != nil {
		return err
	}
	for _, intent := range intents {
		if intent.Turn.Delivery == "rejected" {
			hasRejected[intent.Turn.Conversation] = true
		}
	}
	var convs []conversationRecord
	if err := s.catalog.store.List("chat-conversation", &convs); err != nil {
		return err
	}
	for _, item := range convs {
		if item.Version != catalogVersion || item.Conversation.Target != s.Target() || item.ActivityTracked {
			continue
		}
		id := item.Conversation.ID
		switch {
		case hasNonRejected[id]:
			item.ActivityTracked = true
			item.HasActivity = true
		case hasRejected[id]:
			item.ActivityTracked = true
			item.HasActivity = false
		default:
			continue
		}
		if err := s.catalog.saveConversation(item); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) markConversationActivityLocked(convID string, accepted bool, userText string) {
	item, err := s.catalog.conversation(convID)
	if err != nil {
		return
	}
	changed := !item.ActivityTracked || !item.HasActivity
	item.ActivityTracked = true
	item.HasActivity = true
	if accepted && item.Conversation.Title == "" && userText != "" {
		if fb := FallbackTitle(userText); fb != "" {
			item.Conversation.Title = fb
			item.Conversation.TitleSource = TitleSourceFallback
			changed = true
		}
	}
	if changed {
		_ = s.catalog.saveConversation(item)
	}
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
	if len(s.titleBackfillInFlight) >= maxConcurrentBackfills {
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
		if s.stopping || s.ctx.Err() != nil {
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
