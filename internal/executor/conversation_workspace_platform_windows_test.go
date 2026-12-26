//go:build windows

package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type gatewayPlatformFixture struct {
	mu    sync.Mutex
	calls []workspace.PlatformRequest
}

func (f *gatewayPlatformFixture) Capabilities() workspace.PlatformCapabilities {
	return workspace.PlatformCapabilities{Commands: true, Workers: true, Nodes: true}
}

func (f *gatewayPlatformFixture) RecentChatResults(string) ([]string, error) {
	return []string{"prior-background-CI-result"}, nil
}

func (f *gatewayPlatformFixture) Call(_ context.Context, r workspace.PlatformRequest) (workspace.PlatformResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, r)
	f.mu.Unlock()
	return workspace.PlatformResult{Outcome: workspace.PlatformCommitted, Value: map[string]any{"run_id": "fixture-platform-run", "phase": "running"}}, nil
}

func TestNativeWorkspacePlatformBridge(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("requires explicit pinned Windows runtime")
	}
	node, entry := resolvePinnedRuntimeForPreflight(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	t.Run("enabled", func(t *testing.T) {
		modelFixture := &mediaModelFixture{}
		modelFixture.setSteps([]nativeToolStep{
			{"local_command_run", map[string]any{"command_id": "fixture-command"}},
			{"coding_worker_send", map[string]any{"action": "reply", "turn_id": "fixture-turn", "text": "x", "defer_seconds": 60}},
			{"list_dir", map[string]any{"path": "."}},
			{"node_chat_send", map[string]any{"target_node_id": "fixture-node-0001", "text": "check CI"}},
		})
		var contextVisible atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			_ = r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(body))
			var request mediaModelRequest
			_ = json.Unmarshal(body, &request)
			for _, msg := range request.Messages {
				if bytes.Contains(msg.Content, []byte("prior-background-CI-result")) {
					if msg.Role != "user" {
						t.Errorf("background report entered %s context", msg.Role)
					}
					contextVisible.Store(true)
				}
			}
			modelFixture.ServeHTTP(w, r)
		}))
		defer server.Close()
		process, files := startNativeWorkspaceFixture(t, t.TempDir(), node, entry, server.URL)
		defer process.close()
		bridge := &gatewayPlatformFixture{}
		files.ConfigurePlatformBridge(bridge)
		scope := conversation.Binding{Runtime: "openclaw", Generation: strings.Repeat("a", 32), Key: model.ID()}
		if err := process.call(ctx, chatCommand{Action: "create", Binding: scope}, &scope); err != nil {
			t.Fatal(err)
		}
		run, started := submitMediaTurn(t, ctx, process, files, scope, "Run the platform fixture")
		waitNativeTurn(t, ctx, process, scope, run, started)
		modelFixture.mu.Lock()
		names, text := slices.Clone(modelFixture.tools), modelFixture.results[0].toolText
		modelFixture.mu.Unlock()
		if len(names) != len(workspace.AssistantToolNames()) || !strings.Contains(text, "fixture-platform-run") {
			t.Fatalf("tools=%v result=%q", names, text)
		}
		bridge.mu.Lock()
		calls := slices.Clone(bridge.calls)
		bridge.mu.Unlock()
		if len(calls) != 2 || calls[0].Tool != "local_command_run" || calls[0].Args.String("command_id") != "fixture-command" ||
			calls[1].Tool != "node_chat_send" || calls[1].Conversation != scope.Key || calls[1].Turn != run || calls[1].Args.String("text") != "check CI" {
			t.Fatalf("sealed bridge calls: %+v", calls)
		}
		if !contextVisible.Load() {
			t.Fatal("same-conversation background result not visible in user context")
		}
		ops, _ := files.Operations(run, 0)
		state := map[string]string{}
		for _, o := range ops {
			state[o.Tool] = o.State
		}
		if state["local_command_run"] != "completed" || state["coding_worker_send"] != "failed" || state["list_dir"] != "completed" || state["node_chat_send"] != "completed" {
			t.Fatalf("activity states: %v", state)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		modelFixture := &mediaModelFixture{}
		server := httptest.NewServer(modelFixture)
		defer server.Close()
		process := startNativeChatFixture(t, t.TempDir(), node, entry, server.URL, true)
		defer process.close()
		binding := conversation.Binding{Runtime: "openclaw", Generation: strings.Repeat("b", 32), Key: model.ID()}
		if err := process.call(ctx, chatCommand{Action: "create", Binding: binding}, &binding); err != nil {
			t.Fatal(err)
		}
		run, started := model.ID(), time.Now().UnixMilli()
		if err := process.call(ctx, chatCommand{Action: "submit", Binding: binding, Run: run, Text: "Check disabled tools"}, nil); err != nil {
			t.Fatal(err)
		}
		waitNativeTurn(t, ctx, process, binding, run, started)
		modelFixture.mu.Lock()
		defer modelFixture.mu.Unlock()
		for _, name := range workspace.AssistantToolNames() {
			if slices.Contains(modelFixture.tools, name) {
				t.Fatalf("disabled runtime exposed %s", name)
			}
		}
	})
}
