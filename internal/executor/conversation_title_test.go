package executor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
)

func TestSummarizeTitleDeepSeekPathA(t *testing.T) {
	home := t.TempDir()
	manager, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	c := manager.Get()
	c.AgentRuntime = "openclaw"
	c.LLM.Provider = "deepseek"
	c.LLM.Model = "deepseek/deepseek-v4-flash"
	c.LLM.CredentialRef = "deepseek"
	if err := manager.Save(c); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	var seenAuth, seenModel string
	var seenStream bool
	var seenMaxTokens float64
	var seenThinkingType string
	var seenTools any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		seenAuth = r.Header.Get("Authorization")
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		seenModel, _ = body["model"].(string)
		seenStream, _ = body["stream"].(bool)
		seenMaxTokens, _ = body["max_tokens"].(float64)
		if thinking, ok := body["thinking"].(map[string]any); ok {
			seenThinkingType, _ = thinking["type"].(string)
		}
		seenTools = body["tools"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"  优化聊天历史标题  "}}]}`))
	}))
	defer server.Close()

	rt := NewConversationRuntime(manager)
	defer rt.Close()
	rt.titleEndpoint = server.URL
	rt.titleClient = server.Client()

	// Missing credential must not issue any HTTP call.
	if _, err := rt.SummarizeTitle(context.Background(), conversation.TitleInput{UserText: "hello"}); err == nil {
		t.Fatal("expected error when credential is missing")
	}
	if calls.Load() != 0 {
		t.Fatalf("unexpected HTTP call without credential: %d", calls.Load())
	}

	secret := "sk-test-secret-do-not-leak"
	if err := manager.SetCredential("deepseek", secret); err != nil {
		t.Fatal(err)
	}

	title, err := rt.SummarizeTitle(context.Background(), conversation.TitleInput{
		UserText:      "帮我优化聊天历史标题",
		AssistantText: "可以采用两阶段策略生成。",
	})
	if err != nil {
		t.Fatalf("SummarizeTitle failed: %v", err)
	}
	if title != "优化聊天历史标题" {
		t.Fatalf("unexpected title: %q", title)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 HTTP call, got %d", calls.Load())
	}
	if seenAuth != "Bearer "+secret || seenModel != "deepseek-v4-flash" || seenStream || seenMaxTokens != 64 || seenThinkingType != "disabled" || seenTools != nil {
		t.Fatalf("unexpected payload: auth=%q model=%q stream=%v max=%v thinking=%q tools=%v",
			seenAuth, seenModel, seenStream, seenMaxTokens, seenThinkingType, seenTools)
	}

	if _, err = rt.SummarizeBackground(t.Context(), "CI finished. 1 step succeeded."); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || seenMaxTokens != 240 || seenStream || seenThinkingType != "disabled" || seenTools != nil {
		t.Fatal("background summaries must use a small tool-free request")
	}
	if _, err = rt.SummarizeBackground(t.Context(), strings.Repeat("X", 8193)); err == nil || calls.Load() != 2 {
		t.Fatal("oversize facts sent to provider")
	}

	// Upstream error must not leak credential in returned error.
	badServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid api key "+secret, http.StatusUnauthorized)
	}))
	defer badServer.Close()
	rt.titleEndpoint = badServer.URL
	_, err = rt.SummarizeTitle(context.Background(), conversation.TitleInput{UserText: "hello"})
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("expected sanitized error without secret, got %v", err)
	}
}
