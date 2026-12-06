package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

type summarizingRuntime struct {
	fixtureRuntime
	summaryMu       sync.Mutex
	historyPages    []Page
	historyByOffset   map[int]Page
	historyOffsets    []int
	historyGate       chan struct{}
	historyGateOffset int
	historyErr        error
	historyCalls    atomic.Int32
	summaryCalls    atomic.Int32
	lastInput       TitleInput
	summaryGate     chan struct{}
	summaryReply    string
	summaryErr      error
}

func (r *summarizingRuntime) History(ctx context.Context, _ Binding, offset int, _ string) (Page, error) {
	r.historyCalls.Add(1)
	r.summaryMu.Lock()
	r.historyOffsets = append(r.historyOffsets, offset)
	gate := r.historyGate
	gateOffset := r.historyGateOffset
	histErr := r.historyErr
	page, hasOffset := r.historyByOffset[offset]
	var fallback Page
	if len(r.historyPages) > 0 {
		fallback = r.historyPages[0]
	}
	r.summaryMu.Unlock()
	if gate != nil && ((gateOffset == 0 && offset > 0) || (gateOffset > 0 && offset == gateOffset)) {
		select {
		case <-gate:
		case <-ctx.Done():
			return Page{}, ctx.Err()
		}
	}
	if histErr != nil {
		return Page{}, histErr
	}
	if hasOffset {
		return page, nil
	}
	return fallback, nil
}

func (r *summarizingRuntime) SummarizeTitle(ctx context.Context, input TitleInput) (string, error) {
	r.summaryCalls.Add(1)
	r.summaryMu.Lock()
	r.lastInput = input
	gate := r.summaryGate
	reply := r.summaryReply
	err := r.summaryErr
	r.summaryMu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if err != nil {
		return "", err
	}
	return reply, nil
}

func TestFallbackAndSanitizeTitle(t *testing.T) {
	if got := FallbackTitle("   \n```go\n```\n  "); got != "" {
		t.Fatalf("expected empty fallback title, got %q", got)
	}
	md := "# 请帮我分析一下\n- `internal/conversation/title.go` 的**性能问题**与内存占用"
	got := FallbackTitle(md)
	if strings.Contains(got, "#") || strings.Contains(got, "`") || strings.Contains(got, "**") || strings.Contains(got, "\n") {
		t.Fatalf("markdown or newline leaked into fallback title: %q", got)
	}
	if !strings.HasSuffix(got, "…") || len(got) > maxTitleBytes {
		t.Fatalf("unexpected truncated fallback title: %q", got)
	}
	short := FallbackTitle("Check Go tests")
	if short != "Check Go tests" {
		t.Fatalf("short fallback altered: %q", short)
	}

	cases := []struct {
		raw  string
		want string
	}{
		{"标题：「优化聊天历史标题」\n补充说明", "优化聊天历史标题"},
		{"Title: **Fix SQLite Lock**.", "Fix SQLite Lock"},
		{"```text\n排查 WebSocket 断线重连。\n```", "排查 WebSocket 断线重连"},
		{"---", ""},
		{strings.Repeat("甲乙丙丁", 20), strings.Repeat("甲乙丙丁", 11) + "甲乙丙…"},
	}
	for _, tc := range cases {
		actual := SanitizeTitle(tc.raw)
		if actual != tc.want {
			t.Fatalf("SanitizeTitle(%q) = %q, want %q", tc.raw, actual, tc.want)
		}
		if len(actual) > maxTitleBytes {
			t.Fatalf("title exceeded max bytes: %d", len(actual))
		}
	}
}

func TestEmptyConversationsFilteredAndQueuedBodyNotPersisted(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &queuedRuntime{
		prepared: make(chan struct{}, 8),
		calls:    make(chan queuedSend, 8),
		cancels:  make(chan string, 8),
	}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	// 1. Newly created empty conversation is hidden from default list and ListPage.
	empty := queueCallOK(t, service, Request{Action: "create", Operation: model.ID()}).Conversation
	listed := queueCallOK(t, service, Request{Action: "list"}).Conversations
	if len(listed) != 0 {
		t.Fatalf("empty conversation leaked into list: %+v", listed)
	}
	allPages, _, err := service.ListPage(0, 50, true, func(string) bool { return true })
	if err != nil || len(allPages) != 1 || allPages[0].ID != empty.ID {
		t.Fatalf("includeEmpty=true missed empty conversation: %+v err=%v", allPages, err)
	}

	// 2. Rejected first direct submit leaves the conversation hidden.
	runtime.fixtureRuntime.submitError = Fail("rejected", "bad request")
	_, _ = service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: empty.ID, Operation: model.ID(), Text: "rejected text"})
	if listed = queueCallOK(t, service, Request{Action: "list"}).Conversations; len(listed) != 0 {
		t.Fatalf("rejected conversation appeared in list: %+v", listed)
	}
	runtime.fixtureRuntime.submitError = nil

	// 3. Legacy record without ActivityTracked respects LatestOperation.
	legacyEmpty := Conversation{ID: model.ID(), Target: service.Target(), Runtime: "fixture", State: "ready", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	legacyWithOp := Conversation{ID: model.ID(), Target: service.Target(), Runtime: "fixture", State: "ready", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := service.catalog.saveConversation(conversationRecord{Version: catalogVersion, Conversation: legacyEmpty, Binding: Binding{Runtime: "fixture", Generation: "fixture-v1", Key: legacyEmpty.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := service.catalog.saveConversation(conversationRecord{Version: catalogVersion, Conversation: legacyWithOp, Binding: Binding{Runtime: "fixture", Generation: "fixture-v1", Key: legacyWithOp.ID}, LatestOperation: model.ID()}); err != nil {
		t.Fatal(err)
	}
	listed = queueCallOK(t, service, Request{Action: "list"}).Conversations
	if len(listed) != 1 || listed[0].ID != legacyWithOp.ID {
		t.Fatalf("legacy filtering unexpected: %+v", listed)
	}

	// 4. Queued-only send is visible with transient RAM preview, without writing queued body to SQLite.
	runtime.createGate = make(chan struct{})
	prep := queueCallOK(t, service, Request{Action: "prepare", Operation: model.ID()}).Conversation
	queueCallOK(t, service, queuedRequest(prep.ID, "secret queued preview text"))
	listed = queueCallOK(t, service, Request{Action: "list"}).Conversations
	var found *Conversation
	for i := range listed {
		if listed[i].ID == prep.ID {
			found = &listed[i]
		}
	}
	if found == nil || found.Title != "secret queued preview text" || found.TitleSource != TitleSourceFallback {
		t.Fatalf("queued preview missing from RAM list response: %+v", listed)
	}
	var rawRecords []map[string]any
	if err := records.List("chat-conversation", &rawRecords); err != nil {
		t.Fatal(err)
	}
	serialized, _ := json.Marshal(rawRecords)
	if strings.Contains(string(serialized), "secret queued preview text") {
		t.Fatal("queued body persisted in SQLite conversation record")
	}
	close(runtime.createGate)
	waitQueueSend(t, runtime)
}

func TestTwoStageTitleSummaryLifecycleAndNonBlocking(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &summarizingRuntime{
		summaryGate:  make(chan struct{}),
		summaryReply: "「排查连接超时原因」。",
	}
	runtime.historyPages = []Page{{Messages: []Message{
		{ID: "u1", Role: "user", Blocks: []Block{{Type: "text", Text: "请帮我分析连接为什么一直超时？"}}},
		{ID: "a1", Role: "assistant", Blocks: []Block{
			{Type: "tool", Tool: &wire.ToolActivity{ID: "t1", Tool: "read_file", Summary: "secret-internal-tool"}},
			{Type: "text", Text: "我检查了日志，发现握手超时。"},
		}},
	}}}

	service := New(model.ID(), records, runtime)
	defer service.Close()

	conv := queueCallOK(t, service, Request{Action: "create", Operation: model.ID()}).Conversation
	// Empty select clears selection without error.
	if _, err := service.Call(context.Background(), Request{Action: "select", Target: service.Target(), Conversation: ""}); err != nil {
		t.Fatalf("empty select failed: %v", err)
	}

	op := model.ID()
	if _, err := service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: conv.ID, Operation: op, Text: "请帮我分析连接为什么一直超时？"}); err != nil {
		t.Fatal(err)
	}
	got := queueCallOK(t, service, Request{Action: "select", Conversation: conv.ID}).Conversation
	if got.Title == "" || got.TitleSource != TitleSourceFallback {
		t.Fatalf("missing stage-1 fallback title: %+v", got)
	}
	updatedBeforeSummary := got.UpdatedAt

	runtime.fixtureRuntime.mu.Lock()
	runtime.fixtureRuntime.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true, AssistantMessage: "a1"}
	runtime.fixtureRuntime.mu.Unlock()
	if _, _, err := service.reconcile(context.Background(), op); err != nil {
		t.Fatal(err)
	}

	inFlightView := queueCallOK(t, service, Request{Action: "select", Conversation: conv.ID}).Conversation
	if !inFlightView.TitlePending {
		t.Fatalf("expected TitlePending=true while background summary is blocked, got %+v", inFlightView)
	}

	// While title summarization is blocked in-flight, settings and stop-check must NOT block.
	release, err := service.BeginConfiguration()
	if err != nil {
		t.Fatalf("background title summary blocked configuration: %v", err)
	}
	release()
	if !service.BeginStop(false) {
		t.Fatal("background title summary blocked BeginStop(false)")
	}
	// Reset stopping flag for the remainder of the test so save completes.
	service.mu.Lock()
	service.stopping = false
	service.mu.Unlock()

	close(runtime.summaryGate)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur := queueCallOK(t, service, Request{Action: "select", Conversation: conv.ID}).Conversation
		if cur.TitleSource == TitleSourceGenerated {
			if cur.Title != "排查连接超时原因" {
				t.Fatalf("unexpected sanitized generated title: %q", cur.Title)
			}
			if !cur.UpdatedAt.Equal(updatedBeforeSummary) {
				t.Fatalf("generated title modified UpdatedAt: before=%v after=%v", updatedBeforeSummary, cur.UpdatedAt)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runtime.summaryCalls.Load() != 1 {
		t.Fatalf("expected 1 summary call, got %d", runtime.summaryCalls.Load())
	}
	if strings.Contains(runtime.lastInput.AssistantText, "secret-internal-tool") {
		t.Fatal("tool block leaked into title summarization input")
	}

	// Follow-up turn must not regenerate a locked generated title.
	op2 := model.ID()
	if _, err := service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: conv.ID, Operation: op2, Text: "第二个问题"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.reconcile(context.Background(), op2); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if runtime.summaryCalls.Load() != 1 {
		t.Fatalf("generated title was overwritten/re-queried: calls=%d", runtime.summaryCalls.Load())
	}
}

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

func TestRejectedTextDoesNotLeakIntoNextAcceptedTurnTitle(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &summarizingRuntime{}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	conv := queueCallOK(t, service, Request{Action: "create", Operation: model.ID()}).Conversation

	// Turn A is rejected before runtime custody.
	runtime.fixtureRuntime.submitError = Fail("rejected", "command rejected")
	_, _ = service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: conv.ID, Operation: model.ID(), Text: "被拒绝的敏感文本A"})

	// Turn B succeeds via reconcile with unknown initial submit receipt (e.g. lost reply).
	runtime.fixtureRuntime.submitError = nil
	runtime.fixtureRuntime.loseReply = true
	opB := model.ID()
	_, _ = service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: conv.ID, Operation: opB, Text: "正常接受的消息B"})

	runtime.fixtureRuntime.mu.Lock()
	runtime.fixtureRuntime.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true, AssistantMessage: "a1"}
	runtime.fixtureRuntime.mu.Unlock()
	if _, _, err := service.reconcile(context.Background(), opB); err != nil {
		t.Fatal(err)
	}
	got := queueCallOK(t, service, Request{Action: "select", Conversation: conv.ID}).Conversation
	if got.Title != "正常接受的消息B" {
		t.Fatalf("expected title from turn B, got %q", got.Title)
	}
}

func TestLegacyRejectedOnlyConversationsFilteredWhileEarlierAcceptedKept(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "records.db")
	records, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	nodeID := model.ID()
	rt := &summarizingRuntime{}
	s1 := New(nodeID, records, rt)
	target := s1.Target()

	// Legacy conversation 1: only a rejected turn (with LatestOperation set).
	idRejected := model.ID()
	opRejected := model.ID()
	_ = s1.catalog.saveConversation(conversationRecord{
		Version:         catalogVersion,
		Conversation:    Conversation{ID: idRejected, Target: target, Runtime: "fixture", State: "ready", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()},
		Binding:         Binding{Runtime: "fixture", Generation: "fixture-v1", Key: idRejected},
		LatestOperation: opRejected,
	})
	_ = s1.catalog.saveTurn(turnRecord{
		Version: catalogVersion, Target: target,
		Turn:    Turn{ID: model.ID(), Operation: opRejected, Conversation: idRejected, Delivery: "rejected", Run: "failed", Persistence: "unknown"},
		Binding: Binding{Runtime: "fixture", Generation: "fixture-v1", Key: idRejected},
	})

	// Legacy conversation 2: earlier accepted turn + latest rejected turn.
	idMixed := model.ID()
	opOldAcc := model.ID()
	opNewRej := model.ID()
	_ = s1.catalog.saveConversation(conversationRecord{
		Version:         catalogVersion,
		Conversation:    Conversation{ID: idMixed, Target: target, Runtime: "fixture", State: "ready", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()},
		Binding:         Binding{Runtime: "fixture", Generation: "fixture-v1", Key: idMixed},
		LatestOperation: opNewRej,
	})
	_ = s1.catalog.saveTurn(turnRecord{
		Version: catalogVersion, Target: target,
		Turn:    Turn{ID: model.ID(), Operation: opOldAcc, Conversation: idMixed, Delivery: "accepted", Run: "completed", Persistence: "saved"},
		Binding: Binding{Runtime: "fixture", Generation: "fixture-v1", Key: idMixed},
	})
	_ = s1.catalog.saveTurn(turnRecord{
		Version: catalogVersion, Target: target,
		Turn:    Turn{ID: model.ID(), Operation: opNewRej, Conversation: idMixed, Delivery: "rejected", Run: "failed", Persistence: "unknown"},
		Binding: Binding{Runtime: "fixture", Generation: "fixture-v1", Key: idMixed},
	})
	s1.Close()
	records.Close()

	reopened, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	s2 := New(nodeID, reopened, rt)
	defer s2.Close()

	listed := queueCallOK(t, s2, Request{Action: "list"}).Conversations
	if len(listed) != 1 || listed[0].ID != idMixed {
		t.Fatalf("expected only legacy conversation with accepted turn, got %+v", listed)
	}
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

func TestBoundedQueuesDrainThirdTitleSummaryAndLegacyBackfill(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &summarizingRuntime{
		summaryGate:  make(chan struct{}),
		summaryReply: "并发队列总结标题",
		historyByOffset: map[int]Page{
			0:  {Messages: []Message{{ID: "a-late", Role: "assistant", Blocks: []Block{{Type: "text", Text: "最近回复"}}}}, Cursor: "c1", Next: 50, HasMore: true},
			50: {Messages: []Message{{ID: "u-first", Role: "user", Blocks: []Block{{Type: "text", Text: "排队回填的第一句"}}}}, Cursor: "c1", Next: 100, HasMore: false},
		},
	}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	// Queue 3 summaries while summaryGate holds the first 2.
	var summaryConvs []string
	for range 3 {
		c := queueCallOK(t, service, Request{Action: "create", Operation: model.ID()}).Conversation
		op := model.ID()
		if _, err := service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: c.ID, Operation: op, Text: "新会话问题"}); err != nil {
			t.Fatal(err)
		}
		runtime.fixtureRuntime.mu.Lock()
		runtime.fixtureRuntime.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true, AssistantMessage: "a1"}
		runtime.fixtureRuntime.mu.Unlock()
		if _, _, err := service.reconcile(context.Background(), op); err != nil {
			t.Fatal(err)
		}
		summaryConvs = append(summaryConvs, c.ID)
	}
	close(runtime.summaryGate)
	for _, cid := range summaryConvs {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur := queueCallOK(t, service, Request{Action: "select", Conversation: cid}).Conversation
			if cur.TitleSource == TitleSourceGenerated {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if cur := queueCallOK(t, service, Request{Action: "select", Conversation: cid}).Conversation; cur.TitleSource != TitleSourceGenerated {
			t.Fatalf("queued summary %s never completed: %+v", cid, cur)
		}
	}

	// Queue 3 legacy backfills while historyGate holds the first 2.
	historyGate := make(chan struct{})
	runtime.summaryMu.Lock()
	runtime.historyGate = historyGate
	runtime.summaryMu.Unlock()
	var backfillConvs []string
	for range 3 {
		cid, _ := seedLegacyConversation(t, service)
		_ = queueCallOK(t, service, Request{Action: "history", Conversation: cid})
		backfillConvs = append(backfillConvs, cid)
	}
	close(historyGate)
	for _, cid := range backfillConvs {
		waitBackfilledTitle(t, service, cid, "排队回填的第一句")
	}
}

func TestExtractTitleSampleMatchesSameTurnAndUsesEarliestTopicAcrossPages(t *testing.T) {
	multiRound := Page{Messages: []Message{
		{ID: "u1", Turn: "t1", Role: "user", Blocks: []Block{{Type: "text", Text: "第一轮问题"}}},
		{ID: "a1", Turn: "t1", Role: "assistant", Blocks: []Block{{Type: "text", Text: "第一轮答复"}}},
		{ID: "u2", Turn: "t2", Role: "user", Blocks: []Block{{Type: "text", Text: "第二轮问题"}}},
		{ID: "a2", Turn: "t2", Role: "assistant", Blocks: []Block{{Type: "text", Text: "第二轮无关答复"}}},
	}}
	sample := extractTitleSample(multiRound)
	if sample.UserText != "第一轮问题" || sample.AssistantText != "第一轮答复" {
		t.Fatalf("mixed rounds in sample: %+v", sample)
	}

	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()
	runtime := &summarizingRuntime{
		summaryReply: "保持原始开场主题",
		historyByOffset: map[int]Page{
			0: {Messages: []Message{
				{ID: "u2", Turn: "t2", Role: "user", Blocks: []Block{{Type: "text", Text: "继续聊聊部署"}}},
				{ID: "a2", Turn: "t2", Role: "assistant", Blocks: []Block{{Type: "text", Text: "好的，部署细节如下"}}},
			}, Cursor: "c1", Next: 50, HasMore: true},
			50: {Messages: []Message{
				{ID: "u1", Turn: "t1", Role: "user", Blocks: []Block{{Type: "text", Text: "最初排查数据库连接池"}}},
				{ID: "a1", Turn: "t1", Role: "assistant", Blocks: []Block{{Type: "text", Text: "连接池初始建议"}}},
			}, Cursor: "c1", Next: 100, HasMore: false},
		},
	}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	convID, _ := seedLegacyConversation(t, service)
	op := model.ID()
	if _, err := service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: convID, Operation: op, Text: "继续聊聊部署"}); err != nil {
		t.Fatal(err)
	}
	runtime.fixtureRuntime.mu.Lock()
	runtime.fixtureRuntime.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true, AssistantMessage: "a2"}
	runtime.fixtureRuntime.mu.Unlock()
	if _, _, err := service.reconcile(context.Background(), op); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur := queueCallOK(t, service, Request{Action: "select", Conversation: convID}).Conversation
		if cur.TitleSource == TitleSourceGenerated {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	runtime.summaryMu.Lock()
	lastIn := runtime.lastInput
	runtime.summaryMu.Unlock()
	if lastIn.UserText != "最初排查数据库连接池" || lastIn.AssistantText != "" {
		t.Fatalf("expected earliest topic without cross-round assistant text, got %+v", lastIn)
	}

	// Duplicate user text across pages still clears assistant text by message ID, and scan Reset aborts summary without overwriting existing title.
	dupRuntime := &summarizingRuntime{
		summaryReply: "不应被重置覆盖",
		historyByOffset: map[int]Page{
			0: {Messages: []Message{
				{ID: "u-dup-new", Turn: "t9", Role: "user", Blocks: []Block{{Type: "text", Text: "继续"}}},
				{ID: "a-dup-new", Turn: "t9", Role: "assistant", Blocks: []Block{{Type: "text", Text: "第10轮无关助手长文本"}}},
			}, Cursor: "c1", Next: 50, HasMore: true},
			50: {Messages: []Message{
				{ID: "u-dup-old", Turn: "t1", Role: "user", Blocks: []Block{{Type: "text", Text: "继续"}}},
				{ID: "a-dup-old", Turn: "t1", Role: "assistant", Blocks: []Block{{Type: "text", Text: "第1轮真实助手回答"}}},
			}, Cursor: "c1", Next: 100, HasMore: false},
		},
	}
	dupRecords, err := store.Open(filepath.Join(t.TempDir(), "dup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dupRecords.Close()
	dupService := New(model.ID(), dupRecords, dupRuntime)
	defer dupService.Close()
	dupConvID, _ := seedLegacyConversation(t, dupService)
	opDup := model.ID()
	if _, err := dupService.Call(context.Background(), Request{Action: "submit", Target: dupService.Target(), Conversation: dupConvID, Operation: opDup, Text: "继续"}); err != nil {
		t.Fatal(err)
	}
	dupRuntime.fixtureRuntime.mu.Lock()
	dupRuntime.fixtureRuntime.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true, AssistantMessage: "a-dup-new"}
	dupRuntime.fixtureRuntime.mu.Unlock()
	if _, _, err := dupService.reconcile(context.Background(), opDup); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur := queueCallOK(t, dupService, Request{Action: "select", Conversation: dupConvID}).Conversation
		if cur.TitleSource == TitleSourceGenerated {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	dupRuntime.summaryMu.Lock()
	dupIn := dupRuntime.lastInput
	dupRuntime.summaryMu.Unlock()
	if dupIn.UserText != "继续" || dupIn.AssistantText != "" {
		t.Fatalf("duplicate user text across pages kept cross-round assistant text: %+v", dupIn)
	}

	// Reset during multi-page scan in summary aborts without calling LLM or overwriting existing fallback title.
	resetRuntime := &summarizingRuntime{
		summaryReply: "错误的尾页总结",
		historyByOffset: map[int]Page{
			0:  {Messages: []Message{{ID: "u-late", Turn: "t2", Role: "user", Blocks: []Block{{Type: "text", Text: "尾页问题"}}}, {ID: "a-late", Turn: "t2", Role: "assistant", Blocks: []Block{{Type: "text", Text: "尾页回答"}}}}, Cursor: "c1", Next: 50, HasMore: true},
			50: {Reset: true},
		},
	}
	resetRecords, err := store.Open(filepath.Join(t.TempDir(), "reset-sum.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer resetRecords.Close()
	resetService := New(model.ID(), resetRecords, resetRuntime)
	defer resetService.Close()
	resetConvID, _ := seedLegacyConversation(t, resetService)
	item, _ := resetService.catalog.conversation(resetConvID)
	item.HasActivity = true
	item.ActivityTracked = true
	item.Conversation.Title = "已回填的原开场白"
	item.Conversation.TitleSource = TitleSourceFallback
	_ = resetService.catalog.saveConversation(item)
	opReset := model.ID()
	if _, err := resetService.Call(context.Background(), Request{Action: "submit", Target: resetService.Target(), Conversation: resetConvID, Operation: opReset, Text: "尾页问题"}); err != nil {
		t.Fatal(err)
	}
	resetRuntime.fixtureRuntime.mu.Lock()
	resetRuntime.fixtureRuntime.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true, AssistantMessage: "a-late"}
	resetRuntime.fixtureRuntime.mu.Unlock()
	if _, _, err := resetService.reconcile(context.Background(), opReset); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	if resetRuntime.summaryCalls.Load() != 0 {
		t.Fatalf("reset scan during summary still called LLM: %d", resetRuntime.summaryCalls.Load())
	}
	afterReset := queueCallOK(t, resetService, Request{Action: "select", Conversation: resetConvID}).Conversation
	if afterReset.Title != "已回填的原开场白" || afterReset.TitleSource != TitleSourceFallback {
		t.Fatalf("reset scan overwrote existing fallback title: %+v", afterReset)
	}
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

func TestAtomicSnapshotNeverObservesStaleTitleWithTitlePendingFalse(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &summarizingRuntime{
		summaryGate:  make(chan struct{}),
		summaryReply: "原子快照总结标题",
		historyPages: []Page{{Messages: []Message{
			{ID: "u1", Role: "user", Blocks: []Block{{Type: "text", Text: "验证原子快照问题"}}},
			{ID: "a1", Role: "assistant", Blocks: []Block{{Type: "text", Text: "好的"}}},
		}}},
	}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	conv := queueCallOK(t, service, Request{Action: "create", Operation: model.ID()}).Conversation
	op := model.ID()
	if _, err := service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: conv.ID, Operation: op, Text: "验证原子快照问题"}); err != nil {
		t.Fatal(err)
	}
	runtime.fixtureRuntime.mu.Lock()
	runtime.fixtureRuntime.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true, AssistantMessage: "a1"}
	runtime.fixtureRuntime.mu.Unlock()
	if _, _, err := service.reconcile(context.Background(), op); err != nil {
		t.Fatal(err)
	}

	stopRead := make(chan struct{})
	var torn atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopRead:
				return
			default:
				snap, snapErr := service.conversationSnapshot(conv.ID)
				if snapErr == nil && snap.TitleSource != TitleSourceGenerated && !snap.TitlePending {
					torn.Store(true)
				}
			}
		}
	}()
	time.Sleep(10 * time.Millisecond)
	close(runtime.summaryGate)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if snap, snapErr := service.conversationSnapshot(conv.ID); snapErr == nil && snap.TitleSource == TitleSourceGenerated && !snap.TitlePending {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(stopRead)
	wg.Wait()
	if torn.Load() {
		t.Fatal("observed torn snapshot: fallback title with TitlePending=false during summary")
	}
}

func TestNewSessionSummaryRetainsAcceptedFallbackWhenHistoryFails(t *testing.T) {
	records, err := store.Open(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()

	runtime := &summarizingRuntime{
		historyErr:   errors.New("transient history timeout"),
		summaryReply: "靠已接收首句生成的标题",
	}
	service := New(model.ID(), records, runtime)
	defer service.Close()

	conv := queueCallOK(t, service, Request{Action: "create", Operation: model.ID()}).Conversation
	op := model.ID()
	if _, err := service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: conv.ID, Operation: op, Text: "帮我总结今天的问题"}); err != nil {
		t.Fatal(err)
	}
	runtime.fixtureRuntime.mu.Lock()
	runtime.fixtureRuntime.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true, AssistantMessage: "a1"}
	runtime.fixtureRuntime.mu.Unlock()
	if _, _, err := service.reconcile(context.Background(), op); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur := queueCallOK(t, service, Request{Action: "select", Conversation: conv.ID}).Conversation
		if cur.TitleSource == TitleSourceGenerated {
			if cur.Title != "靠已接收首句生成的标题" {
				t.Fatalf("unexpected generated title: %q", cur.Title)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for generated title using accepted fallback when history failed")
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

func TestTitleJobReleaseDoesNotClearSubsequentInFlightForSameConversation(t *testing.T) {
	// 1. Summary path: old job exits cleanly after unlocking s.mu; immediately started second job must retain titleInFlight & TitlePending.
	for i := range 20 {
		records, err := store.Open(filepath.Join(t.TempDir(), "summary.db"))
		if err != nil {
			t.Fatal(err)
		}
		runtime := &summarizingRuntime{
			historyPages: []Page{{Messages: []Message{
				{ID: "u1", Turn: "t1", Role: "user", Blocks: []Block{{Type: "text", Text: "排查总结竞态问题"}}},
			}}},
			summaryErr: errors.New("transient fail"),
		}
		service := New(model.ID(), records, runtime)
		conv := queueCallOK(t, service, Request{Action: "create", Operation: model.ID()}).Conversation
		op1 := model.ID()
		if _, err := service.Call(context.Background(), Request{Action: "submit", Target: service.Target(), Conversation: conv.ID, Operation: op1, Text: "排查总结竞态问题"}); err != nil {
			t.Fatal(err)
		}
		runtime.fixtureRuntime.mu.Lock()
		runtime.fixtureRuntime.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true, AssistantMessage: "a1"}
		runtime.fixtureRuntime.mu.Unlock()
		if _, _, err := service.reconcile(context.Background(), op1); err != nil {
			t.Fatal(err)
		}
		// Wait until job 1 calls SummarizeTitle and finishes inner unlock.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if runtime.summaryCalls.Load() >= 1 {
				service.mu.Lock()
				inFlight := service.titleInFlight[conv.ID]
				service.mu.Unlock()
				if !inFlight {
					break
				}
			}
			time.Sleep(time.Millisecond)
		}

		gate := make(chan struct{})
		runtime.summaryMu.Lock()
		runtime.summaryGate = gate
		runtime.summaryErr = nil
		runtime.summaryReply = "并发竞态回归标题"
		runtime.summaryMu.Unlock()

		service.mu.Lock()
		item, err := service.catalog.conversation(conv.ID)
		if err != nil {
			service.mu.Unlock()
			close(gate)
			service.Close()
			records.Close()
			t.Fatal(err)
		}
		service.enqueueOrStartSummaryLocked(runtime, titleSummaryJob{
			convID:    conv.ID,
			operation: model.ID(),
			binding:   item.Binding,
		})
		service.mu.Unlock()

		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && runtime.summaryCalls.Load() < 2 {
			time.Sleep(time.Millisecond)
		}
		if runtime.summaryCalls.Load() < 2 {
			close(gate)
			service.Close()
			records.Close()
			t.Fatalf("iter %d: second summary job never started", i)
		}
		// Give job 1 plenty of time to finish its outer defer.
		time.Sleep(2 * time.Millisecond)

		service.mu.Lock()
		stillInFlight := service.titleInFlight[conv.ID]
		service.mu.Unlock()
		cur := queueCallOK(t, service, Request{Action: "select", Conversation: conv.ID}).Conversation
		close(gate)
		if !stillInFlight || !cur.TitlePending {
			service.Close()
			records.Close()
			t.Fatalf("iter %d: first summary defer cleared active second job state (stillInFlight=%v, TitlePending=%v)", i, stillInFlight, cur.TitlePending)
		}
		service.Close()
		records.Close()
	}

	// 2. Backfill path: old job exits with incomplete scan; immediately started second job must retain titleBackfillInFlight & TitlePending.
	for i := range 20 {
		records, err := store.Open(filepath.Join(t.TempDir(), "backfill.db"))
		if err != nil {
			t.Fatal(err)
		}
		runtime := &summarizingRuntime{
			summaryErr: errors.New("must not call LLM"),
			historyByOffset: map[int]Page{
				0: {Messages: []Message{{ID: "a-tail", Role: "assistant", Blocks: []Block{{Type: "text", Text: "尾页消息"}}}}, Cursor: "c1", Next: 50, HasMore: true},
				// Offset 50 missing/empty or force stalled cursor so job 1 fails scan cleanly without marking done or setting title.
				50: {Messages: nil, Cursor: "c1", Next: 50, HasMore: true},
			},
		}
		service := New(model.ID(), records, runtime)
		cid, _ := seedLegacyConversation(t, service)
		_ = queueCallOK(t, service, Request{Action: "history", Conversation: cid})

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if runtime.historyCalls.Load() >= 2 {
				service.mu.Lock()
				inFlight := service.titleBackfillInFlight[cid]
				service.mu.Unlock()
				if !inFlight {
					break
				}
			}
			time.Sleep(time.Millisecond)
		}

		gate := make(chan struct{})
		runtime.summaryMu.Lock()
		runtime.historyGate = gate
		runtime.historyGateOffset = 50
		runtime.historyByOffset[50] = Page{Messages: []Message{{ID: "u-first", Role: "user", Blocks: []Block{{Type: "text", Text: "回填竞态首句"}}}}, Cursor: "c1", Next: 100, HasMore: false}
		runtime.summaryMu.Unlock()

		service.mu.Lock()
		item, err := service.catalog.conversation(cid)
		if err != nil {
			service.mu.Unlock()
			close(gate)
			service.Close()
			records.Close()
			t.Fatal(err)
		}
		service.enqueueOrStartBackfillLocked(titleBackfillJob{
			convID:      cid,
			binding:     item.Binding,
			initialPage: runtime.historyByOffset[0],
			startOffset: 0,
		})
		service.mu.Unlock()

		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && runtime.historyCalls.Load() < 3 {
			time.Sleep(time.Millisecond)
		}
		if runtime.historyCalls.Load() < 3 {
			close(gate)
			service.Close()
			records.Close()
			t.Fatalf("iter %d: second backfill job never started", i)
		}
		time.Sleep(2 * time.Millisecond)

		service.mu.Lock()
		stillInFlight := service.titleBackfillInFlight[cid]
		service.mu.Unlock()
		cur := queueCallOK(t, service, Request{Action: "select", Conversation: cid}).Conversation
		close(gate)
		if !stillInFlight || !cur.TitlePending {
			service.Close()
			records.Close()
			t.Fatalf("iter %d: first backfill defer cleared active second job state (stillInFlight=%v, TitlePending=%v)", i, stillInFlight, cur.TitlePending)
		}
		waitBackfilledTitle(t, service, cid, "回填竞态首句")
		service.Close()
		records.Close()
	}
}
