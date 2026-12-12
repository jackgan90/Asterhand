package conversation

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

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
