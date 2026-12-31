package automation

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/operations"
)

func TestNodeChatMCPTextIncludesRemoteIdentitiesAndMessages(t *testing.T) {
	for _, name := range []string{"node_chat_send", "node_chat_stop", "nodes_list"} {
		text := formatMCPText(name, Response{Data: map[string]string{"target_node_id": "paired-node-0001"}})
		if !strings.Contains(text, "paired-node-0001") {
			t.Fatalf("%s: %s", name, text)
		}
	}
	for _, name := range []string{"conversation_results", "node_chat_read"} {
		code := strings.Repeat("<", 8192)
		out := formatMCPText(name, Response{Data: map[string]any{"items": []string{code}, "next": 1}})
		if len(out) > maxMCPTextBytes || !json.Valid([]byte(out)) || !strings.Contains(out, code) || !strings.Contains(out, `"next":1`) {
			t.Fatalf("%s: result not readable", name)
		}
	}
}

func TestFormatMCPTextHarnessesModelsOverBudget(t *testing.T) {
	models := make([]map[string]any, 0, 80)
	longDesc := strings.Repeat("x", 900)
	for i := 0; i < 80; i++ {
		item := map[string]any{
			"id":                          fmt.Sprintf("model-%02d", i),
			"display_name":                longDesc,
			"reasoning_efforts_known":     true,
			"supported_reasoning_efforts": []string{"low", "medium", "high"},
		}
		if i == 0 {
			item["is_default"] = true
			item["default_reasoning_effort"] = "high"
		}
		if i == 1 {
			item["hidden"] = true
		}
		models = append(models, item)
	}
	resp := Response{
		Version:  APIVersion,
		Node:     "node-1",
		Instance: "inst-1",
		Data: map[string]any{
			"harness_id":               "codex",
			"version":                  "0.171.0",
			"status":                   "ready",
			"source":                   "live_probe",
			"default_model":            "model-00",
			"default_model_source":     "catalog_default",
			"default_reasoning_effort": "high",
			"total_models":             80,
			"models":                   models,
		},
	}

	out := formatMCPText("harnesses_models", resp)
	if len(out) > maxMCPTextBytes {
		t.Fatalf("expected MCP text within %d bytes, got %d", maxMCPTextBytes, len(out))
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("expected valid compacted JSON, got err=%v raw=%s", err, out)
	}
	if decoded["text_truncated"] != true {
		t.Fatalf("expected text_truncated=true, got %+v", decoded)
	}
	data, ok := decoded["data"].(map[string]any)
	if !ok {
		t.Fatalf("expected compacted data object, got %T", decoded["data"])
	}
	if data["default_model"] != "model-00" || data["truncated"] != true {
		t.Fatalf("expected default_model and truncated=true preserved, got %+v", data)
	}
	if !strings.Contains(out, `"hidden":true`) || !strings.Contains(out, `[hidden]`) || !strings.Contains(out, `"model-01"`) {
		t.Fatalf("expected hidden item with [hidden] marker preserved in compacted preview, got %s", out)
	}
	nextStep, _ := decoded["next_step"].(string)
	if !strings.Contains(nextStep, "model-00") || !strings.Contains(nextStep, "codex") {
		t.Fatalf("expected overBudgetNextStep to mention default model and harness, got %q", nextStep)
	}

	// Medium-long default_model (3KB < 48KB) must NOT be corrupted/sliced to a 256-byte prefix;
	// either the full ID fits uncorrupted, or when >48KB it is omitted cleanly.
	hugeDefault := "huge-default-" + strings.Repeat("d", 3000) + "-END"
	medDefOut := formatMCPText("harnesses_models", Response{
		Version: APIVersion,
		Data: map[string]any{
			"harness_id":    "codex",
			"status":        "ready",
			"default_model": hugeDefault,
			"models":        models,
		},
	})
	if !json.Valid([]byte(medDefOut)) || !strings.Contains(medDefOut, hugeDefault) {
		t.Fatalf("expected 3KB default_model kept intact without prefix truncation, got len=%d", len(medDefOut))
	}

	overBudgetDefault := "huge-50k-" + strings.Repeat("d", 50000) + "-END"
	overDefOut := formatMCPText("harnesses_models", Response{
		Version: APIVersion,
		Data: map[string]any{
			"harness_id":    "codex",
			"status":        "ready",
			"default_model": overBudgetDefault,
			"models":        models,
		},
	})
	if len(overDefOut) > maxMCPTextBytes || !json.Valid([]byte(overDefOut)) {
		t.Fatalf("expected valid JSON <= 48 KiB for 50KB default_model, got len=%d valid=%v", len(overDefOut), json.Valid([]byte(overDefOut)))
	}
	if strings.Contains(overDefOut, "huge-50k-") {
		t.Fatalf("expected 50KB default_model omitted completely rather than prefix-sliced, got %s", overDefOut)
	}
}

func TestFormatMCPTextHarnessesModelsHiddenMarkerUnderBudget(t *testing.T) {
	smallOut := formatMCPText("harnesses_models", Response{
		Version: APIVersion,
		Data: map[string]any{
			"harness_id": "codex",
			"status":     "ready",
			"models": []map[string]any{
				{"id": "gpt-vis", "is_default": true},
				{"id": "gpt-hid", "hidden": true},
			},
		},
	})
	if !strings.Contains(smallOut, `[hidden]`) {
		t.Fatalf("expected [hidden] marker in normal harnesses_models MCP text, got %s", smallOut)
	}
}

func TestFormatMCPTextHarnessesModelsLoginRequiredLongVersionValidJSON(t *testing.T) {
	resp := Response{
		Version:  APIVersion,
		Node:     "node-1",
		Instance: "inst-1",
		Data: map[string]any{
			"harness_id": "claude-code",
			"version":    strings.Repeat("v", 50000),
			"status":     "login_required",
			"message":    "Claude Code is not signed in.",
			"next_step":  "Ask the user to run claude auth login, then retry harnesses_models.",
			"models":     []any{},
		},
	}

	out := formatMCPText("harnesses_models", resp)
	if len(out) > maxMCPTextBytes {
		t.Fatalf("expected MCP text within %d bytes, got %d", maxMCPTextBytes, len(out))
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("expected valid compacted JSON even with 50KB version, got err=%v raw=%s", err, out)
	}
	if decoded["text_truncated"] != true {
		t.Fatalf("expected text_truncated=true, got %+v", decoded)
	}
	nextStep, _ := decoded["next_step"].(string)
	if !strings.Contains(nextStep, "login") {
		t.Fatalf("expected login_required next_step preserved instead of model-selection text, got %q", nextStep)
	}
}

func TestFormatMCPTextWorkerHintFollowsVisiblePage(t *testing.T) {
	const hint = `Call workers_turns(worker_id="w1", cursor="older").`
	item := map[string]any{"turn_id": "t1", "state": "interrupted", "error_code": strings.Repeat("a", 10000)}
	data := map[string]any{
		"worker_id": "w1", "cursor": "current", "next_cursor": "older", "has_more": true,
		"next_step": hint, "items": []map[string]any{item},
	}
	format := func() map[string]any {
		t.Helper()
		text := formatMCPText("workers_turns", Response{Data: data})
		var payload map[string]any
		if err := json.Unmarshal([]byte(text), &payload); err != nil || len(text) > maxMCPTextBytes {
			t.Fatalf("invalid MCP text (%d bytes): %v", len(text), err)
		}
		return payload
	}
	page := format()
	if page["next_step"] != nil || page["data"].(map[string]any)["next_step"] != hint {
		t.Fatal("a visible page should carry only the original embedded hint")
	}

	// Escaping '<' makes the same size page exceed the text budget.
	item["error_code"] = strings.Repeat("<", 10000)
	page = format()
	retry, _ := page["next_step"].(string)
	if page["text_truncated"] != true || !strings.Contains(retry, `cursor="current"`) || strings.Contains(retry, "older") {
		t.Fatalf("expected a retry of the omitted page, got %q", retry)
	}
	if data["next_step"] != hint || data["next_cursor"] != "older" {
		t.Fatal("formatting the retry changed the structured response")
	}
}

func TestNextStepHintWorkersSendFallsBackToReceiptContextNotice(t *testing.T) {
	notice := "Previous context snapshot delivery was unconfirmed and has been discarded."
	resp := Response{
		Version: APIVersion,
		Data: map[string]any{
			"turn_id": "turn_fallback_1",
			"state":   "prepared",
		},
		Receipt: &operations.Receipt{
			State:  "completed",
			Result: json.RawMessage(`{"turn_id":"turn_fallback_1","context_notice":"` + notice + `"}`),
		},
	}
	hint := nextStepHint("workers_send", resp)
	if !strings.Contains(hint, notice) {
		t.Fatalf("expected nextStepHint to fall back to receipt context_notice, got %q", hint)
	}
}

func TestMCPTextHarnessesModelsOverBudgetPreservesDefaultServiceTier(t *testing.T) {
	models := make([]map[string]any, 0, 256)
	for i := range 256 {
		models = append(models, map[string]any{
			"id":                      "gpt-6.3-model-" + strings.Repeat("x", 80) + "-" + string(rune('a'+(i%26))),
			"hidden":                  true,
			"is_default":              i == 0,
			"supported_service_tiers": []string{"standard", "fast"},
			"default_service_tier":    "fast",
		})
	}
	resp := Response{
		Version: APIVersion,
		Data: map[string]any{
			"harness_id":    "codex",
			"status":        "ready",
			"default_model": models[0]["id"],
			"total_models":  len(models),
			"models":        models,
		},
	}
	text := FormatMCPText("harnesses_models", resp)
	if len(text) > maxMCPTextBytes {
		t.Fatalf("MCP text exceeded budget: %d > %d", len(text), maxMCPTextBytes)
	}
	var payload struct {
		Data struct {
			Truncated bool             `json:"truncated"`
			Models    []map[string]any `json:"models"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("unmarshal compact MCP text: %v raw=%s", err, text)
	}
	if !payload.Data.Truncated || len(payload.Data.Models) == 0 {
		t.Fatalf("expected truncated non-empty compact model list, got truncated=%v len=%d", payload.Data.Truncated, len(payload.Data.Models))
	}
	first := payload.Data.Models[0]
	if first["default_service_tier"] != "fast" {
		t.Fatalf("expected default_service_tier=fast in compact MCP text, got %#v", first)
	}
	tiers, _ := first["supported_service_tiers"].([]any)
	if len(tiers) != 2 || tiers[0] != "standard" || tiers[1] != "fast" {
		t.Fatalf("expected supported_service_tiers=[standard fast], got %#v", first["supported_service_tiers"])
	}
}
