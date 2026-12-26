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
				inFlight := service.titles.summaryInFlight[conv.ID]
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
		service.titles.enqueueOrStartSummaryLocked(runtime, titleSummaryJob{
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
		stillInFlight := service.titles.summaryInFlight[conv.ID]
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
				inFlight := service.titles.backfillInFlight[cid]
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
		service.titles.enqueueOrStartBackfillLocked(titleBackfillJob{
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
		stillInFlight := service.titles.backfillInFlight[cid]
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
