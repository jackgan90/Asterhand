package automation

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// FormatMCPText renders the default MCP content[].text projection for opName
// while respecting the 48 KiB single-message text budget.
func FormatMCPText(opName string, response Response) string {
	return formatMCPText(opName, response)
}

// RichMCPText is a declarative TextProjector that always renders bounded,
// model-readable JSON/hints alongside StructuredContent within maxMCPTextBytes.
func RichMCPText(opName string, response Response) string {
	if response.Error != nil {
		return formatErrorMCPText(response)
	}
	return formatRichMCPText(opName, response)
}

// SimpleMCPText is a declarative TextProjector that renders only errors or
// compact terminal receipt state text.
func SimpleMCPText(_ string, response Response) string {
	if response.Error != nil {
		return formatErrorMCPText(response)
	}
	if response.Receipt != nil {
		return response.Receipt.State
	}
	return "Completed"
}

func formatErrorMCPText(response Response) string {
	var b strings.Builder
	b.WriteString(response.Error.Code)
	b.WriteString(": ")
	b.WriteString(response.Error.Message)
	if response.ID != "" {
		b.WriteString(" (operation_id=")
		b.WriteString(response.ID)
		b.WriteString(")")
	}
	return clampUTF8(b.String(), maxMCPTextBytes)
}

// formatMCPText builds a bounded, model-readable text projection alongside
// StructuredContent so clients that only forward content[].text to the LLM
// still receive operation IDs, receipts, worker/turn identifiers, review text,
// and next-step continuation guidance.
func formatMCPText(opName string, response Response) string {
	if response.Error != nil {
		return formatErrorMCPText(response)
	}
	if !needsRichMCPText(opName) {
		return SimpleMCPText(opName, response)
	}
	return formatRichMCPText(opName, response)
}

func formatRichMCPText(opName string, response Response) string {
	payload := map[string]any{"operation": opName}
	if response.ID != "" {
		payload["operation_id"] = response.ID
	}
	if response.Receipt != nil {
		payload["receipt_state"] = response.Receipt.State
		if response.Receipt.Accepted {
			payload["accepted"] = true
		}
		if len(response.Receipt.Result) > 0 {
			var summary any
			if json.Unmarshal(response.Receipt.Result, &summary) == nil {
				payload["receipt_summary"] = summary
			}
		}
	}
	if response.Data != nil {
		payload["data"] = response.Data
	}
	dataMap, hasMap := toStringMap(response.Data)
	if hasMap {
		// The binary result belongs in structuredContent, not a second copy
		// of the Base64 payload in a model's text context.
		if summary, ok := fileDownloadSummary(opName, dataMap); ok {
			payload["data"] = summary
			payload["next_step"] = "Decode the file bytes in structuredContent before continuing from next."
		}
	}
	if opName == "harnesses_models" && hasMap {
		annotated := annotateHarnessesModelsHiddenTags(dataMap)
		dataMap = annotated
		payload["data"] = annotated
	}
	hasEmbeddedNextStep := false
	if hasMap {
		if ns, _ := dataMap["next_step"].(string); ns != "" {
			hasEmbeddedNextStep = true
		}
	}
	if !hasEmbeddedNextStep {
		if hint := nextStepHint(opName, response); hint != "" {
			payload["next_step"] = hint
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "Completed"
	}
	if len(raw) <= maxMCPTextBytes {
		return string(raw)
	}
	if opName == "conversation_results" || opName == "node_chat_read" {
		// Text messages with code or markup can expand sixfold when encoded
		// for HTML. This payload is JSON inside a text content block.
		var b strings.Builder
		encoder := json.NewEncoder(&b)
		encoder.SetEscapeHTML(false)
		if encoder.Encode(payload) == nil && b.Len() <= maxMCPTextBytes {
			return strings.TrimSpace(b.String())
		}
	}
	return fitMCPText(opName, payload, dataMap, hasMap)
}

func needsRichMCPText(opName string) bool {
	if strings.HasPrefix(opName, "conversations_file_") || opName == "messages_list" || opName == "conversations_send" || opName == "conversations_create" {
		return true
	}
	if strings.HasPrefix(opName, "node_chat_") || opName == "conversation_results" {
		return true
	}
	switch opName {
	case "nodes_list", "nodes_get", "nodes_capabilities", "operations_new_id", "operations_get", "capabilities":
		return true
	}
	return strings.HasPrefix(opName, "workers_") || strings.HasPrefix(opName, "harnesses_")
}

func nextStepHint(opName string, response Response) string {
	dataMap, ok := toStringMap(response.Data)
	if !ok {
		return ""
	}
	if ns, _ := dataMap["next_step"].(string); ns != "" {
		return ns
	}
	if opName == "operations_new_id" {
		if id, _ := dataMap["operation_id"].(string); id != "" {
			return fmt.Sprintf("Pass operation_id=%q to the next write tool; reuse unchanged if disconnected.", id)
		}
	}
	return workerNextStepHint(opName, dataMap, response)
}

func toStringMap(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	if m, ok := v.(map[string]any); ok {
		return m, true
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil, false
	}
	return m, true
}

func toMapSlice(v any) []map[string]any {
	switch s := v.(type) {
	case []map[string]any:
		return s
	case []any:
		out := make([]map[string]any, 0, len(s))
		for _, item := range s {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

// prependMCPNextStep injects a one-time text-only next_step prefix into an MCP
// CallToolResult without modifying StructuredContent, receipts, or CLI output.
func prependMCPNextStep(result *mcp.CallToolResult, opName string, response Response, prefix string) {
	if result == nil || prefix == "" || len(result.Content) == 0 {
		return
	}
	tc, ok := result.Content[0].(*mcp.TextContent)
	if !ok || tc == nil || tc.Text == "" {
		return
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(tc.Text), &payload); err != nil || payload == nil {
		return
	}
	existing, _ := payload["next_step"].(string)
	if existing != "" {
		payload["next_step"] = prefix + existing
	} else {
		payload["next_step"] = strings.TrimRight(strings.TrimSpace(prefix), ", ") + "."
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if len(raw) <= maxMCPTextBytes {
		tc.Text = string(raw)
		return
	}
	dataMap, hasMap := toStringMap(response.Data)
	tc.Text = fitMCPText(opName, payload, dataMap, hasMap)
}
