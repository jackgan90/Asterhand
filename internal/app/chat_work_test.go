package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type backgroundRuntime struct {
	automationChatRuntime
}

func (*backgroundRuntime) SummarizeBackground(_ context.Context, facts string) (string, error) {
	if strings.Contains(facts, "fixture-answer") {
		return "worker summary", nil
	}
	return "command summary", nil
}

func backgroundFixture(t *testing.T, a *App) (string, *backgroundRuntime) {
	t.Helper()
	_ = a.Chat.Close()
	rt := &backgroundRuntime{}
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	res, err := a.Chat.Call(t.Context(), conversation.Request{Action: "create", Target: a.Chat.Target(), Operation: model.ID()})
	if err != nil {
		t.Fatal(err)
	}
	return res.Conversation.ID, rt
}

func TestChatBackgroundCommandOutOfOrderAndReceiptRecovery(t *testing.T) {
	a, backend, _, ids := preparePlatformCommands(t, "do-not-forward-raw-logs")
	if err := a.Commands.SetJournal(a.Store); err != nil {
		t.Fatal(err)
	}
	id, rt := backgroundFixture(t, a)
	// The fixture intentionally installs no desktop completion observer.
	launch := func(command string) (workspace.PlatformRequest, *platformCommandProcess) {
		req := workspace.PlatformRequest{Tool: "local_command_run", Conversation: id, Turn: model.ID(), OperationID: "chat_" + model.ID(), Started: time.Now(), Args: workspace.PlatformArgs{"command_id": command}}
		if _, err := a.chatCommandLaunch(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		select {
		case p := <-backend.started:
			return req, p
		case <-time.After(4 * time.Second):
			t.Fatal("command did not start")
		}
		return req, nil
	}
	first, slow := launch(ids[0])
	last, fast := launch(ids[1])
	var pending []chatWork
	if err := a.Store.List("chat-watch", &pending); err != nil || len(pending) != 2 {
		t.Fatalf("watched %d: %v", len(pending), err)
	}
	// Simulate restart between command publication and saving the run ID.
	for _, w := range pending {
		w.Execution = ""
		if err := a.Store.Put("chat-watch", w.ID, w); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.startChatResults(ctx)
	if err := fast.ForceStop(); err != nil {
		t.Fatal(err)
	}
	read := func(n int) conversation.ResultMessage {
		var got conversation.ResultMessage
		await(t, "background result", func() bool {
			page, err := a.Chat.Results(id, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Items) < n {
				return false
			}
			got = page.Items[n-1]
			return true
		})
		return got
	}
	if got := read(1); got.Turn != last.Turn || got.Kind != "command" || strings.Contains(got.Text, "do-not-forward") {
		t.Fatal(got)
	}
	if err := slow.ForceStop(); err != nil {
		t.Fatal(err)
	}
	if got := read(2); got.Turn != first.Turn {
		t.Fatal(got)
	}
	await(t, "removed watches", func() bool {
		var remaining []chatWork
		return a.Store.List("chat-watch", &remaining) == nil && len(remaining) == 0
	})
	if a.chatWorkFinished(&pending[0]) != nil {
		t.Fatal("stale snapshot re-created a published watch")
	}
	if _, err := a.chatCommandLaunch(t.Context(), last); err == nil {
		t.Fatal("replayed a completed tool invocation")
	}
	if rt.sends.Load() != 0 {
		t.Fatal("started a new user turn")
	}
	_, token := grantTestAutomation(t, a, []string{"read"}, map[string][]string{"conversations": {id}})
	reply := testAutomationCall(a, token, "conversation_results", "", conversationResultsInput{Conversation: id, After: 1})
	if reply.Error != nil {
		t.Fatal(reply.Error)
	}
	denied := testAutomationCall(a, token, "conversation_results", "", conversationResultsInput{Conversation: model.ID()})
	if denied.Error == nil || denied.Error.Code != "forbidden" {
		t.Fatalf("unauthorized results: %+v", denied)
	}
}

func TestChatBackgroundWorkerReportsTheExactTurn(t *testing.T) {
	adapter := &stubWorkerAdapter{startFn: func(_ context.Context, _ workers.ThreadHandle, _ workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
		ch := make(chan workers.TurnOutcome, 1)
		ch <- workers.TurnOutcome{State: workers.TurnCompleted, Items: []workers.NativeItem{{ItemID: "answer", Type: "agentMessage", Phase: "final_answer", Text: "fixture-answer"}}}
		return "native-worker-turn", ch, nil
	}}
	n, ws, _ := setupM1WorkerNode(t, adapter)
	a := n.app
	id, rt := backgroundFixture(t, a)
	worker := platformAppCall(t, a, "coding_worker_create", "", workspace.PlatformArgs{"harness_id": "codex", "workspace_root": ws.RootPath, "access_mode": "read_only", "approval_mode": "deny_escalation"})
	req := workspace.PlatformRequest{Tool: "coding_worker_send", Action: "send", Conversation: id, Turn: model.ID(), OperationID: "chat_" + model.ID(), Started: time.Now(), Args: workspace.PlatformArgs{"worker_id": worker["worker_id"], "prompt": "return fixture"}}
	if _, err := a.chatWorkerSend(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	await(t, "worker result", func() bool {
		page, err := a.Chat.Results(id, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) == 0 {
			return false
		}
		if len(page.Items) != 1 || page.Items[0].Turn != req.Turn || !strings.Contains(page.Items[0].Text, "worker summary") {
			t.Fatalf("%+v", page)
		}
		return true
	})
	if rt.sends.Load() != 0 {
		t.Fatal("worker report started a model turn")
	}
}

func TestTerminalWorkerResultReadRetriesAreDurableAndBounded(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{Store: db}
	id := model.ID()
	w := chatWork{ID: id, Kind: "worker", Execution: model.ID()}
	if err := db.Put("chat-watch", id, w); err != nil {
		t.Fatal(err)
	}
	facts := &chatWorkFacts{state: workers.TurnCompleted}
	now := time.Now()
	for attempt, seconds := range []int{2, 4, 8} {
		if a.unreadableWorkerResult(&w, facts, now) != nil {
			t.Fatal("published before the last retry")
		}
		w = chatWork{}
		now = now.Add(time.Duration(seconds) * time.Second)
		if err := db.Get("chat-watch", id, &w); err != nil || w.ResultAttempts != attempt+1 || w.RetryAfter != now.UnixMilli() {
			t.Fatalf("retry %d was not restored: %+v, %v", attempt+1, w, err)
		}
	}
	got := a.unreadableWorkerResult(&w, facts, now)
	if got == nil || got.state != workers.TurnCompleted || got.details == "" || got.answer != "" {
		t.Fatalf("expected terminal status without raw output: %+v", got)
	}
}

func TestChatBackgroundContextBoundedToConversation(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	id, _ := backgroundFixture(t, a)
	for _, label := range []string{"a", "b", "c", "d", "e"} {
		if err := a.Chat.AppendResult(conversation.ResultMessage{ID: model.ID(), Conversation: id, Kind: "peer", Text: label + strings.Repeat("界", 500)}); err != nil {
			t.Fatal(err)
		}
	}
	bridge := chatPlatformBridge{app: a}
	values, err := bridge.RecentChatResults(id)
	if err != nil || len(values) != 4 || !strings.HasPrefix(values[0], "b") || !strings.HasPrefix(values[3], "e") || len(values[0]) > 1024 {
		t.Fatal("tail of bounded reports", len(values), err)
	}
	if other, err := bridge.RecentChatResults(model.ID()); err != nil || len(other) != 0 {
		t.Fatal("other conversation", err)
	}
}
