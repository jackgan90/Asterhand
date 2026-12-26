package executor

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// Run the pinned OpenClaw gateway against a deterministic local model. Two
// completely separate native sessions must share B's memory in chat-only mode.
func TestNativePeerMemoryAcrossChats(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("requires pinned native runtime")
	}
	mock := &scriptedBatchMock{}
	server := newScriptedBatchServer(mock)
	defer server.Close()
	process, files := startNativeWorkspaceFixture(t, t.TempDir(), os.Getenv("ASTERHAND_CHAT_NODE"), os.Getenv("ASTERHAND_CHAT_ENTRY"), server.URL)
	defer process.close()
	files.SetTurnPolicy(func(source, grant string) (bool, bool) { return source == "student", false })
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	for i, step := range []nativeToolBatchCall{
		{ID: "learn", Name: "write_file", Params: map[string]any{"path": "memory/music/lessons.md", "content": "My student's favorite instrument is a celesta."}},
		{ID: "recall", Name: "memory_search", Params: map[string]any{"query": "celesta"}},
	} {
		mock.mu.Lock()
		mock.scripted = [][]nativeToolBatchCall{{step}}
		mock.requests = nil
		mock.mu.Unlock()
		binding := conversation.Binding{Runtime: "openclaw", Generation: strings.Repeat("b", 32), Key: model.ID()}
		if err := process.call(ctx, chatCommand{Action: "create", Binding: binding}, &binding); err != nil {
			t.Fatal(err)
		}
		run := model.ID()
		if err := files.AcquireTurnScope(workspace.Scope{Source: "student", Turn: run, Conversation: binding.Key, Policy: "fixture-policy"}); err != nil {
			t.Fatal(err)
		}
		started := time.Now().UnixMilli()
		if err := process.call(ctx, chatCommand{Action: "submit", Binding: binding, Run: run, Text: "English lesson"}, nil); err != nil {
			t.Fatal(err)
		}
		obs := waitNativeTurn(t, ctx, process, binding, run, started)
		if obs.Run != "completed" {
			t.Fatalf("run %d: %s", i, obs.Run)
		}
		var history conversation.Page
		if err := process.call(ctx, chatCommand{Action: "history", Binding: binding}, &history); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(history.Messages, func(m conversation.Message) bool {
			return m.Role == "user" && (m.Turn == run || m.ID != "" && m.ID == obs.UserMessage)
		}) {
			t.Fatal("native user history has no durable identity for author lookup")
		}
		if err := files.ReleaseTurn(run, true); err != nil {
			t.Fatal(err)
		}
		mock.mu.Lock()
		requests := slices.Clone(mock.requests)
		mock.mu.Unlock()
		if len(requests) != 2 {
			t.Fatalf("step %d: wanted 2 requests, got %d", i, len(requests))
		}
		var req struct {
			Tools []struct{ Function struct{ Name string } }
		}
		if err := json.Unmarshal(requests[0], &req); err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, tool := range req.Tools {
			names = append(names, tool.Function.Name)
		}
		if !slices.Contains(names, step.Name) || slices.Contains(names, "exec_command") || slices.Contains(names, "materialize_attachment") ||
			slices.Contains(names, "node_chat_send") || slices.Contains(names, "coding_worker_send") {
			t.Errorf("chat-only schema: %v", names)
		}
		if i == 1 && !strings.Contains(string(requests[1]), "favorite instrument is a celesta") {
			t.Error("new conversation did not retrieve B's saved lesson")
		}
	}
}
