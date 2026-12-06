package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
)

const (
	deepSeekChatCompletionsURL = "https://api.deepseek.com/chat/completions"
	titleSummaryHTTPTimeout    = 15 * time.Second
	titleSummaryMaxRespBytes   = 64 * 1024
)

const titleSummarySystemPrompt = `Generate a concise conversation title from the user's message and assistant's reply.
Rules:
- Match the language of the user's message (Chinese for Chinese, English for English).
- Keep it short: 6-16 Chinese characters or 3-7 English words.
- Summarize the core topic or intent; omit greetings and filler.
- Output ONLY the plain title text with no quotes, prefixes, markdown, or trailing punctuation.`

func titleProviderEndpoint(c config.Config) (endpoint, modelID string, err error) {
	if c.AgentRuntime != "openclaw" {
		return "", "", errors.New("title summarization unsupported for current runtime")
	}
	if err := config.ValidateSelection(c); err != nil {
		return "", "", err
	}
	switch c.LLM.Provider {
	case "deepseek":
		if strings.TrimSpace(c.LLM.Endpoint) != "" {
			return "", "", errors.New("custom endpoint unsupported for title summarization")
		}
		modelID = strings.TrimSpace(strings.TrimPrefix(c.LLM.Model, "deepseek/"))
		if modelID == "" {
			return "", "", errors.New("missing deepseek model id")
		}
		return deepSeekChatCompletionsURL, modelID, nil
	default:
		return "", "", errors.New("title summarization unsupported for current provider")
	}
}

// SummarizeTitle runs a stateless, zero-tool completion using the node's
// configured model credential outside OpenClaw sessions and the node turn slot.
func (r *ConversationRuntime) SummarizeTitle(ctx context.Context, input conversation.TitleInput) (string, error) {
	if strings.TrimSpace(input.UserText) == "" && strings.TrimSpace(input.AssistantText) == "" {
		return "", errors.New("empty title input")
	}
	c := r.config.Get()
	endpoint, modelID, err := titleProviderEndpoint(c)
	if err != nil {
		return "", err
	}
	if r.titleEndpoint != "" {
		endpoint = r.titleEndpoint
	}
	key, err := r.config.Credential(c.LLM.CredentialRef)
	if err != nil || strings.TrimSpace(key) == "" {
		return "", errors.New("missing model credential")
	}
	var userPrompt strings.Builder
	if strings.TrimSpace(input.UserText) != "" {
		userPrompt.WriteString("User:\n")
		userPrompt.WriteString(strings.TrimSpace(input.UserText))
	}
	if strings.TrimSpace(input.AssistantText) != "" {
		if userPrompt.Len() > 0 {
			userPrompt.WriteString("\n\n")
		}
		userPrompt.WriteString("Assistant:\n")
		userPrompt.WriteString(strings.TrimSpace(input.AssistantText))
	}
	payload := map[string]any{
		"model": modelID,
		"messages": []map[string]string{
			{"role": "system", "content": titleSummarySystemPrompt},
			{"role": "user", "content": userPrompt.String()},
		},
		"stream":      false,
		"max_tokens":  64,
		"temperature": 0.2,
		"thinking":    map[string]string{"type": "disabled"},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	client := r.titleClient
	if client == nil {
		client = &http.Client{Timeout: titleSummaryHTTPTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("title request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("title request failed with status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, titleSummaryMaxRespBytes))
	if err != nil {
		return "", errors.New("failed to read title response")
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
		return "", errors.New("invalid title response")
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), nil
}

var _ conversation.TitleSummarizer = (*ConversationRuntime)(nil)
