package conversation

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

func TestReadOnlyHistoryBackfillsLegacyTitleWithoutLLM(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &summarizingRuntime{summaryErr: errors.New("should not be called")}
	runtime.historyPages = []Page{{Messages: []Message{
		{ID: "u1", Role: "user", Blocks: []Block{{Type: "text", Text: "整理今天会议纪要"}}},
		{ID: "a1", Role: "assistant", Blocks: []Block{{Type: "text", Text: "好的，已整理如下"}}},
	}}}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	id := model.ID()
	op := model.ID()
	legacy := conversationRecord{
		Version:         catalogVersion,
		Conversation:    Conversation{ID: id, Target: service.Target(), Runtime: "fixture", State: "ready", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()},
		Binding:         Binding{Runtime: "fixture", Generation: "fixture-v1", Key: id},
		LatestOperation: op,
	}
	if err := service.catalog.saveConversation(legacy); err != nil {
		t.Fatal(err)
	}
	if err := service.catalog.saveTurn(turnRecord{
		Version: catalogVersion,
		Target:  service.Target(),
		Turn:    Turn{ID: model.ID(), Operation: op, Conversation: id, Delivery: "accepted", Run: "completed", Persistence: "saved"},
		Binding: legacy.Binding,
	}); err != nil {
		t.Fatal(err)
	}
	res := queueCallOK(t, service, Request{Action: "history", Conversation: id})
	if res.Conversation.Title != "整理今天会议纪要" || res.Conversation.TitleSource != TitleSourceFallback {
		t.Fatalf("legacy history backfill failed: %+v", res.Conversation)
	}
	if runtime.summaryCalls.Load() != 0 {
		t.Fatalf("read-only history called LLM summarizer: %d", runtime.summaryCalls.Load())
	}
}

func seedLegacyConversation(t *testing.T, service *Service) (string, time.Time) {
	t.Helper()
	id := model.ID()
	op := model.ID()
	updatedAt := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	legacy := conversationRecord{
		Version:         catalogVersion,
		Conversation:    Conversation{ID: id, Target: service.Target(), Runtime: "fixture", State: "ready", CreatedAt: updatedAt.Add(-time.Hour), UpdatedAt: updatedAt},
		Binding:         Binding{Runtime: "fixture", Generation: "fixture-v1", Key: id},
		LatestOperation: op,
	}
	if err := service.catalog.saveConversation(legacy); err != nil {
		t.Fatal(err)
	}
	if err := service.catalog.saveTurn(turnRecord{
		Version: catalogVersion,
		Target:  service.Target(),
		Turn:    Turn{ID: model.ID(), Operation: op, Conversation: id, Delivery: "accepted", Run: "completed", Persistence: "saved"},
		Binding: legacy.Binding,
	}); err != nil {
		t.Fatal(err)
	}
	return id, updatedAt
}

func waitBackfilledTitle(t *testing.T, service *Service, convID, want string) Conversation {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur := queueCallOK(t, service, Request{Action: "select", Conversation: convID}).Conversation
		if cur.Title == want {
			return *cur
		}
		time.Sleep(10 * time.Millisecond)
	}
	got := queueCallOK(t, service, Request{Action: "select", Conversation: convID}).Conversation
	t.Fatalf("timed out waiting for backfilled title %q, got %+v", want, got)
	return Conversation{}
}

func TestLegacyMultiPageBackfillFindsEarliestUserAndNonBlocking(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &summarizingRuntime{
		summaryErr:  errors.New("must not call LLM"),
		historyGate: make(chan struct{}),
		historyByOffset: map[int]Page{
			0: {
				Messages: []Message{{ID: "a-last", Role: "assistant", Blocks: []Block{{Type: "text", Text: "末尾大段总结输出"}}}},
				Cursor:   "c1", Next: 50, HasMore: true,
			},
			50: {
				Messages: []Message{
					{ID: "u-first", Role: "user", Blocks: []Block{{Type: "text", Text: "最初的开场需求"}}},
					{ID: "a-first", Role: "assistant", Blocks: []Block{{Type: "text", Text: "收到，开始处理"}}},
				},
				Cursor: "c1", Next: 100, HasMore: false,
			},
		},
	}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	convID, updatedAt := seedLegacyConversation(t, service)

	// Opening history returns immediately without blocking on older pages or calling LLM.
	res := queueCallOK(t, service, Request{Action: "history", Conversation: convID})
	if res.Conversation.Title != "" {
		t.Fatalf("expected immediate response without waiting for async backfill, got %q", res.Conversation.Title)
	}

	// In-flight legacy backfill must not block configuration or stop checks.
	release, err := service.BeginConfiguration()
	if err != nil {
		t.Fatalf("legacy backfill blocked BeginConfiguration: %v", err)
	}
	release()
	if !service.BeginStop(false) {
		t.Fatal("legacy backfill blocked BeginStop(false)")
	}
	service.mu.Lock()
	service.stopping = false
	service.mu.Unlock()

	close(runtime.historyGate)
	got := waitBackfilledTitle(t, service, convID, "最初的开场需求")
	if got.TitleSource != TitleSourceFallback {
		t.Fatalf("unexpected title source: %q", got.TitleSource)
	}
	if !got.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("legacy backfill modified UpdatedAt: before=%v after=%v", updatedAt, got.UpdatedAt)
	}
	if runtime.summaryCalls.Load() != 0 {
		t.Fatalf("legacy backfill called LLM summarizer: %d", runtime.summaryCalls.Load())
	}

	// Re-opening history after title is persisted does not scan older pages again.
	callsBefore := runtime.historyCalls.Load()
	_ = queueCallOK(t, service, Request{Action: "history", Conversation: convID})
	time.Sleep(30 * time.Millisecond)
	if delta := runtime.historyCalls.Load() - callsBefore; delta != 1 {
		t.Fatalf("expected only 1 history read after backfill, got %d", delta)
	}
}

func TestLegacyMultiRoundBackfillPrefersEarliestTurnOverLatestUser(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &summarizingRuntime{
		summaryErr: errors.New("must not call LLM"),
		historyByOffset: map[int]Page{
			0: {
				Messages: []Message{
					{ID: "u-late", Role: "user", Blocks: []Block{{Type: "text", Text: "继续"}}},
					{ID: "a-late", Role: "assistant", Blocks: []Block{{Type: "text", Text: "好的，继续执行"}}},
				},
				Cursor: "c1", Next: 50, HasMore: true,
			},
			50: {
				Messages: []Message{
					{ID: "u-early", Role: "user", Blocks: []Block{{Type: "text", Text: "第一轮分析报告"}}},
					{ID: "a-early", Role: "assistant", Blocks: []Block{{Type: "text", Text: "分析完成"}}},
				},
				Cursor: "c1", Next: 100, HasMore: true,
			},
			100: {
				Messages: []Message{
					{ID: "a-only", Role: "assistant", Blocks: []Block{{Type: "text", Text: "欢迎使用"}}},
				},
				Cursor: "c1", Next: 150, HasMore: false,
			},
		},
	}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	convID, _ := seedLegacyConversation(t, service)
	res := queueCallOK(t, service, Request{Action: "history", Conversation: convID})
	if res.Conversation.Title != "" {
		t.Fatalf("multi-page open locked trailing user message early: %q", res.Conversation.Title)
	}
	got := waitBackfilledTitle(t, service, convID, "第一轮分析报告")
	if got.TitleSource != TitleSourceFallback {
		t.Fatalf("unexpected title source: %q", got.TitleSource)
	}
}

func TestLegacyBackfillPageBoundResetAndAssistantFallback(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	// 1. Bounded at maxLegacyBackfillPages (20 older pages after offset 0).
	pages := make(map[int]Page, 25)
	for i := 0; i < 25; i++ {
		off := i * 50
		var msgs []Message
		switch i {
		case 10:
			msgs = []Message{{ID: "u-10", Role: "user", Blocks: []Block{{Type: "text", Text: "第11页的用户提问"}}}}
		case 22:
			msgs = []Message{{ID: "u-22", Role: "user", Blocks: []Block{{Type: "text", Text: "超出上限页的提问"}}}}
		default:
			msgs = []Message{{ID: "a-msg", Role: "assistant", Blocks: []Block{{Type: "text", Text: "助手输出"}}}}
		}
		pages[off] = Page{Messages: msgs, Cursor: "c1", Next: off + 50, HasMore: i < 24}
	}
	runtime := &summarizingRuntime{summaryErr: errors.New("must not call LLM"), historyByOffset: pages}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	convID, _ := seedLegacyConversation(t, service)
	_ = queueCallOK(t, service, Request{Action: "history", Conversation: convID})
	waitBackfilledTitle(t, service, convID, "第11页的用户提问")
	if got := runtime.historyCalls.Load(); got != int32(1+maxLegacyBackfillPages) {
		t.Fatalf("expected 1 + %d history calls, got %d", maxLegacyBackfillPages, got)
	}

	// 2. Reset aborts scan cleanly without poisoning backfillDone; next scan succeeds and falls back to earliest assistant text when no user message exists.
	runtime.summaryMu.Lock()
	runtime.historyByOffset = map[int]Page{
		0:  {Messages: []Message{{ID: "a-new", Role: "assistant", Blocks: []Block{{Type: "text", Text: "最新助手回复"}}}}, Cursor: "c1", Next: 50, HasMore: true},
		50: {Reset: true},
	}
	runtime.summaryMu.Unlock()

	convResetID, _ := seedLegacyConversation(t, service)
	_ = queueCallOK(t, service, Request{Action: "history", Conversation: convResetID})
	time.Sleep(50 * time.Millisecond)
	cur := queueCallOK(t, service, Request{Action: "select", Conversation: convResetID}).Conversation
	if cur.Title != "" {
		t.Fatalf("reset scan unexpectedly saved title: %q", cur.Title)
	}

	runtime.summaryMu.Lock()
	runtime.historyByOffset = map[int]Page{
		0:  {Messages: []Message{{ID: "a-new", Role: "assistant", Blocks: []Block{{Type: "text", Text: "最新助手回复"}}}}, Cursor: "c2", Next: 50, HasMore: true},
		50: {Messages: []Message{{ID: "a-old", Role: "assistant", Blocks: []Block{{Type: "text", Text: "最早助手可见内容"}}}}, Cursor: "c2", Next: 100, HasMore: false},
	}
	runtime.summaryMu.Unlock()

	_ = queueCallOK(t, service, Request{Action: "history", Conversation: convResetID})
	waitBackfilledTitle(t, service, convResetID, "最早助手可见内容")
}

func TestLegacyBackfillResetWithUserMessageOnFirstPageDiscardsStaleScan(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &summarizingRuntime{
		summaryErr: errors.New("must not call LLM"),
		historyByOffset: map[int]Page{
			0:  {Messages: []Message{{ID: "u-late", Role: "user", Blocks: []Block{{Type: "text", Text: "后续提问"}}}}, Cursor: "c1", Next: 50, HasMore: true},
			50: {Reset: true},
		},
	}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	convID, _ := seedLegacyConversation(t, service)
	_ = queueCallOK(t, service, Request{Action: "history", Conversation: convID})
	time.Sleep(50 * time.Millisecond)
	cur := queueCallOK(t, service, Request{Action: "select", Conversation: convID}).Conversation
	if cur.Title != "" {
		t.Fatalf("reset scan must discard partial title from page 0, got %q", cur.Title)
	}

	runtime.summaryMu.Lock()
	runtime.historyByOffset = map[int]Page{
		0:  {Messages: []Message{{ID: "u-late", Role: "user", Blocks: []Block{{Type: "text", Text: "后续提问"}}}}, Cursor: "c2", Next: 50, HasMore: true},
		50: {Messages: []Message{{ID: "u-first", Role: "user", Blocks: []Block{{Type: "text", Text: "真正的开场提问"}}}}, Cursor: "c2", Next: 100, HasMore: false},
	}
	runtime.summaryMu.Unlock()

	_ = queueCallOK(t, service, Request{Action: "history", Conversation: convID})
	waitBackfilledTitle(t, service, convID, "真正的开场提问")
}

func TestFollowUpInUntitledLegacyConversationDoesNotStealTitleFromBackfill(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &summarizingRuntime{
		summaryErr:  errors.New("summary timeout"),
		historyGate: make(chan struct{}),
		historyByOffset: map[int]Page{
			0:  {Messages: []Message{{ID: "a-tail", Role: "assistant", Blocks: []Block{{Type: "text", Text: "末尾输出"}}}}, Cursor: "c1", Next: 50, HasMore: true},
			50: {Messages: []Message{{ID: "u-first", Role: "user", Blocks: []Block{{Type: "text", Text: "真正的老会话开场白"}}}}, Cursor: "c1", Next: 100, HasMore: false},
		},
	}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	convID, _ := seedLegacyConversation(t, service)
	// Open history -> starts async backfill paused at historyGate.
	_ = queueCallOK(t, service, Request{Action: "history", Conversation: convID})

	// Send follow-up turn before backfill finishes; follow-up must NOT steal fallback title.
	opFollow := model.ID()
	if _, err := service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: convID, Operation: opFollow, Text: "继续看看这个报错"}); err != nil {
		t.Fatal(err)
	}
	midView := queueCallOK(t, service, Request{Action: "select", Conversation: convID}).Conversation
	if midView.Title != "" {
		t.Fatalf("follow-up turn stole untitled legacy conversation title: %+v", midView)
	}

	// Releasing backfill populates the true opening user message even if follow-up summary fails.
	close(runtime.historyGate)
	got := waitBackfilledTitle(t, service, convID, "真正的老会话开场白")
	if got.TitleSource != TitleSourceFallback {
		t.Fatalf("expected fallback source after backfill, got %+v", got)
	}
}

func TestBackfillQueueResetResetsStartOffsetAndRejectsStalledCursor(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	gate := make(chan struct{})
	runtime := &summarizingRuntime{
		summaryErr:        errors.New("must not call LLM"),
		historyGate:       gate,
		historyGateOffset: 250,
		historyByOffset: map[int]Page{
			0:   {Messages: []Message{{ID: "a-hold", Role: "assistant", Blocks: []Block{{Type: "text", Text: "占槽消息"}}}}, Cursor: "c1", Next: 250, HasMore: true},
			250: {Messages: []Message{{ID: "u-hold", Role: "user", Blocks: []Block{{Type: "text", Text: "占槽开场"}}}}, Cursor: "c1", Next: 300, HasMore: false},
			100: {Messages: []Message{{ID: "u-earliest", Role: "user", Blocks: []Block{{Type: "text", Text: "真正第一页开场白"}}}}, Cursor: "c2", Next: 150, HasMore: false},
		},
	}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	// Occupy both backfill slots at historyGate.
	c1, _ := seedLegacyConversation(t, service)
	c2, _ := seedLegacyConversation(t, service)
	_ = queueCallOK(t, service, Request{Action: "history", Conversation: c1})
	_ = queueCallOK(t, service, Request{Action: "history", Conversation: c2})

	// Enqueue c3 via offset=0, then simulate manual older-page read (offset=50) receiving a Reset latest page with Next=50.
	c3, _ := seedLegacyConversation(t, service)
	runtime.summaryMu.Lock()
	runtime.historyByOffset[0] = Page{Messages: []Message{{ID: "u-tail", Role: "user", Blocks: []Block{{Type: "text", Text: "最新尾页问题"}}}}, Cursor: "c2", Next: 50, HasMore: true}
	runtime.summaryMu.Unlock()
	_ = queueCallOK(t, service, Request{Action: "history", Conversation: c3})

	runtime.summaryMu.Lock()
	runtime.historyByOffset[50] = Page{Messages: []Message{{ID: "u-reset-tail", Role: "user", Blocks: []Block{{Type: "text", Text: "重置返回的最新页问题"}}}}, Cursor: "c2", Next: 50, HasMore: true, Reset: true}
	runtime.summaryMu.Unlock()
	_ = queueCallOK(t, service, Request{Action: "history", Conversation: c3, Offset: 50, Cursor: "c1"})

	// Update offset=50 to normal older page returning Next=100 so async scan can progress cleanly from Reset startOffset=0 -> 50 -> 100.
	runtime.summaryMu.Lock()
	runtime.historyByOffset[50] = Page{Messages: []Message{{ID: "u-mid", Role: "user", Blocks: []Block{{Type: "text", Text: "中间轮次"}}}}, Cursor: "c2", Next: 100, HasMore: true}
	runtime.summaryMu.Unlock()
	close(gate)
	waitBackfilledTitle(t, service, c3, "真正第一页开场白")

	// Also verify stalled cursor (HasMore: true with Next <= prevOffset) fails scan without persisting tail page title.
	stalledRuntime := &summarizingRuntime{
		summaryErr: errors.New("must not call LLM"),
		historyByOffset: map[int]Page{
			0:  {Messages: []Message{{ID: "u-tail", Role: "user", Blocks: []Block{{Type: "text", Text: "最新尾页"}}}}, Cursor: "c1", Next: 50, HasMore: true},
			50: {Messages: []Message{{ID: "u-stall", Role: "user", Blocks: []Block{{Type: "text", Text: "停滞页"}}}}, Cursor: "c1", Next: 50, HasMore: true},
		},
	}
	stalledRecords, err := store.Open(filepath.Join(t.TempDir(), "stalled.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stalledRecords.Close()
	stalledService := New(model.ID(), stalledRecords, stalledRuntime)
	defer stalledService.Close()
	cStall, _ := seedLegacyConversation(t, stalledService)
	_ = queueCallOK(t, stalledService, Request{Action: "history", Conversation: cStall})
	time.Sleep(50 * time.Millisecond)
	curStall := queueCallOK(t, stalledService, Request{Action: "select", Conversation: cStall}).Conversation
	if curStall.Title != "" {
		t.Fatalf("stalled cursor unexpectedly persisted title: %q", curStall.Title)
	}
}
