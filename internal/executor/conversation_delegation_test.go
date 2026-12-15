package executor

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// Use the same Gateway for both turns to detect stale cached capabilities.
func TestNativeDelegationPrompt(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("requires pinned native runtime")
	}
	mock := &scriptedBatchMock{}
	server := newScriptedBatchServer(mock)
	defer server.Close()
	process, files := startNativeWorkspaceFixture(t, t.TempDir(), os.Getenv("ASTERHAND_CHAT_NODE"), os.Getenv("ASTERHAND_CHAT_ENTRY"), server.URL)
	defer process.close()
	files.SetTurnPolicy(func(source, grant string) (bool, bool) { return source == "sender", true })
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	for _, depth := range []uint8{0, 1} {
		requested := conversation.Binding{Role: conversation.DefaultRole, Runtime: "openclaw", Generation: strings.Repeat("b", 32), Key: model.ID()}
		var binding conversation.Binding
		if err := process.call(ctx, chatCommand{Action: "create", Binding: requested}, &binding); err != nil {
			t.Fatal(err)
		}
		if binding.Role != requested.Role || binding.Key != requested.Key {
			t.Fatal("native session creation changed the role or conversation key")
		}
		run := model.ID()
		scope := workspace.Scope{Source: "sender", Turn: run, Conversation: binding.Key, DelegationDepth: depth, Policy: "fixture-policy"}
		if err := files.AcquireTurnScope(scope); err != nil {
			t.Fatal(err)
		}
		started := time.Now().UnixMilli()
		if err := process.call(ctx, chatCommand{Action: "submit", Binding: binding, Run: run, Text: "Describe your capabilities"}, nil); err != nil {
			t.Fatal(err)
		}
		if obs := waitNativeTurn(t, ctx, process, binding, run, started); obs.Run != "completed" {
			t.Fatalf("turn failed at depth %d: %s", depth, obs.Run)
		}
		if err := files.ReleaseTurn(run, true); err != nil {
			t.Fatal(err)
		}
		mock.mu.Lock()
		requests := mock.requests
		mock.requests = nil
		mock.mu.Unlock()
		if len(requests) != 1 {
			t.Fatalf("unexpected request count %d", len(requests))
		}
		var req struct {
			Tools    json.RawMessage
			Messages json.RawMessage
		}
		if err := json.Unmarshal(requests[0], &req); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"nodes_list", "node_chat_send"} {
			allowed := depth == 0
			advertised := strings.Contains(string(req.Messages), name)
			inSchema := strings.Contains(string(req.Tools), name)
			if advertised != allowed || inSchema != allowed {
				t.Errorf("depth %d, %s: advertised %t, schema %t", depth, name, advertised, inSchema)
			}
		}
	}
}
