package automation

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNodeDetailsAreAvailableToTextOnlyClients(t *testing.T) {
	for _, op := range []string{"nodes_get", "nodes_capabilities"} {
		text := formatMCPText(op, Response{Data: map[string]any{"node_id": "B", "allow_chat": true}})
		if !strings.Contains(text, `"node_id":"B"`) || !strings.Contains(text, `"allow_chat":true`) {
			t.Errorf("%s: %s", op, text)
		}
	}
}

func TestChatMCPBudgetKeepsReferencesAndNeverSkipsResults(t *testing.T) {
	huge := strings.Repeat("行", 21000)
	read := func(name string, data any) map[string]any {
		t.Helper()
		text := formatMCPText(name, Response{Data: data})
		var p struct {
			Data      map[string]any
			Truncated bool `json:"text_truncated"`
		}
		if len(text) > maxMCPTextBytes || json.Unmarshal([]byte(text), &p) != nil || !p.Truncated {
			t.Fatalf("%s invalid compact text", name)
		}
		return p.Data
	}
	data := map[string]any{"target_node_id": "B", "conversation_id": "c", "page": map[string]any{"next_offset": 7, "cursor": "page2", "messages": []any{map[string]any{"id": "id1", "blocks": huge}}}}
	got := read("node_chat_read", data)
	page := got["page"].(map[string]any)
	if got["target_node_id"] != "B" || got["conversation_id"] != "c" || page["cursor"] != "page2" || page["messages"].([]any)[0].(map[string]any)["id"] != "id1" {
		t.Fatal(got)
	}
	got = read("nodes_list", map[string]any{"items": []any{map[string]any{"node_id": "B", "capabilities": huge}}, "next": "more"})
	if got["next"] != "more" || got["items"].([]any)[0].(map[string]any)["node_id"] != "B" {
		t.Fatal(got)
	}
	var messages []any
	const next = int64(9007199254740993)
	data = map[string]any{
		"target_node_id": "B", "conversation_id": "c", "turn_operation_id": "op",
		"turn": map[string]any{"id": "turn", "run": "running"}, "live": map[string]any{"blocks": huge},
		"activities": map[string]any{"next": next, "items": []any{
			map[string]any{"id": "tool1", "tool": "read", "state": "completed", "sequence": next},
		}},
	}
	got = read("node_chat_read", data)
	activities, ok := got["activities"].(map[string]any)
	if !ok || got["turn_operation_id"] != "op" || got["turn"].(map[string]any)["id"] != "turn" ||
		activities["items"].([]any)[0].(map[string]any)["id"] != "tool1" ||
		!strings.Contains(formatMCPText("node_chat_read", Response{Data: data}), `"next":9007199254740993`) {
		t.Fatal("lost reconcile progress", got)
	}
	for i := range 10 {
		messages = append(messages, map[string]any{"id": i, "sequence": i + 51, "text": strings.Repeat("v", 8192)})
	}
	results := map[string]any{"items": messages, "next": 60}
	for _, op := range []string{"conversation_results", "node_chat_read"} {
		if op == "node_chat_read" {
			got = read(op, map[string]any{"results": results})["results"].(map[string]any)
		} else {
			got = read(op, results)
		}
		n := len(got["items"].([]any))
		if n < 1 || n >= 10 || got["next"] != float64(50+n) || got["has_more"] != true {
			t.Fatalf("unsafe next %v for %d items", got["next"], n)
		}
	}
}
