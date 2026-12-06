package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestWebSearchPolicyDoesNotChangeChatFingerprint(t *testing.T) {
	var c config.Config
	c.LocalTools.Enabled, c.LocalTools.Revision = true, "tool-policy"
	before := chatFingerprint(c, openClawOptions{}, "model-key")
	c.LocalTools.WebSearch = config.WebSearchPolicy{Provider: "exa", Revision: "web-search-change", CredentialRefs: map[string]string{"exa": "web_search_exa_active"}}
	if after := chatFingerprint(c, openClawOptions{}, "model-key"); before != after {
		t.Fatal("provider or credential hot update changed the Gateway fingerprint")
	}
}

func TestNativeWorkspaceWebTools(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("requires explicit pinned Windows native runtime")
	}
	node, entry := resolvePinnedRuntimeForPreflight(t)
	var mu sync.Mutex
	var requests []nativeWebModelRequest
	var searches int
	var blockedFetches int
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/search":
			searches++
			if r.URL.Query().Get("q") != "中文 🐈" || r.URL.Query().Get("format") != "json" {
				t.Errorf("unexpected SearXNG query: %v", r.URL)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"results":[{"title":"External fixture","url":"https://example.com/reference","content":"synthetic search result"}]}`)
		case "/private":
			blockedFetches++
			w.WriteHeader(http.StatusForbidden)
		default:
			var modelRequest nativeWebModelRequest
			if err := json.NewDecoder(r.Body).Decode(&modelRequest); err != nil {
				http.Error(w, "bad fixture request", http.StatusBadRequest)
				return
			}
			requests = append(requests, modelRequest)
			writeNativeWebModelReply(w, len(requests), "http://"+r.Host+"/private?api_key=fixture-hidden")
		}
	}))
	defer fixture.Close()

	process, files := startNativeWorkspaceFixture(t, t.TempDir(), node, entry, fixture.URL)
	defer process.close()
	files.ConfigureWebSearch(config.WebSearchPolicy{Provider: "searxng", BaseURL: fixture.URL, Revision: "fixture-web"}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	binding := conversation.Binding{Runtime: "openclaw", Generation: strings.Repeat("a", 32), Key: model.ID()}
	if err := process.call(ctx, chatCommand{Action: "create", Binding: binding}, &binding); err != nil {
		t.Fatal(err)
	}
	run := model.ID()
	if err := files.AcquireTurnScope(workspace.Scope{Turn: run, Conversation: binding.Key, Policy: "fixture-policy"}); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UnixMilli()
	if err := process.call(ctx, chatCommand{Action: "submit", Binding: binding, Run: run, Text: "Run the web fixture"}, nil); err != nil {
		t.Fatal(err)
	}
	waitNativeTurn(t, ctx, process, binding, run, start)
	assertNativeWebToolCalls(t, files, run)
	if err := files.ReleaseTurn(run, true); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 || searches != 1 || blockedFetches != 0 {
		t.Fatalf("model calls=%d search calls=%d unsafe fetches=%d", len(requests), searches, blockedFetches)
	}
	for _, req := range requests {
		names := make([]string, 0, len(req.Tools))
		for _, tool := range req.Tools {
			names = append(names, tool.Function.Name)
		}
		slices.Sort(names)
		want := nativeWorkspaceTools()
		slices.Sort(want)
		if !slices.Equal(names, want) {
			t.Fatalf("model tool names=%v, want %v", names, want)
		}
	}
	found := slices.ContainsFunc(requests[1].Messages, func(message struct{ Role, Content string }) bool {
		return message.Role == "tool" && strings.Contains(message.Content, "synthetic search result") &&
			strings.Contains(message.Content, "EXTERNAL_UNTRUSTED_CONTENT")
	})
	if !found {
		t.Fatal("model did not receive the wrapped Go search result")
	}
}

type nativeWebModelRequest struct {
	Tools []struct {
		Function struct{ Name string } `json:"function"`
	} `json:"tools"`
	Messages []struct{ Role, Content string } `json:"messages"`
}

func writeNativeWebModelReply(w http.ResponseWriter, turn int, blockedURL string) {
	delta := map[string]any{"role": "assistant", "content": "Web fixture completed"}
	finish := "stop"
	if turn <= 2 {
		name, args := "web_search", map[string]any{"query": " 中文 🐈 ", "max_results": 1}
		if turn == 2 {
			name, args = "web_fetch", map[string]any{"url": blockedURL}
		}
		raw, _ := json.Marshal(args)
		delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("web-fixture-%d", turn), "type": "function",
			"function": map[string]any{"name": name, "arguments": string(raw)},
		}}}
		finish = "tool_calls"
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, choice := range []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil},
		map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}} {
		data, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "model": "chat", "choices": []any{choice}})
		fmt.Fprintf(w, "data: %s\n\n", data)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func assertNativeWebToolCalls(t *testing.T, files *workspace.Service, turn string) {
	t.Helper()
	ops, _ := files.Operations(turn, 0)
	if len(ops) != 2 {
		t.Fatalf("web operations: %+v", ops)
	}
	for _, op := range ops {
		switch op.Tool {
		case "web_search":
			if op.State != "completed" {
				t.Fatalf("search did not reach the Go provider: %+v", op)
			}
		case "web_fetch":
			if op.State != "failed" || op.Detail != "ssrf_blocked" || strings.Contains(op.Summary, "fixture-hidden") {
				t.Fatalf("fetch did not reach the Go SSRF gate with a redacted summary: %+v", op)
			}
		default:
			t.Fatal(op)
		}
	}
}
