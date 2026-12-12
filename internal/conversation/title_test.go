package conversation

import (
	"context"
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
	summaryMu         sync.Mutex
	historyPages      []Page
	historyByOffset   map[int]Page
	historyOffsets    []int
	historyGate       chan struct{}
	historyGateOffset int
	historyErr        error
	historyCalls      atomic.Int32
	summaryCalls      atomic.Int32
	lastInput         TitleInput
	summaryGate       chan struct{}
	summaryReply      string
	summaryErr        error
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
