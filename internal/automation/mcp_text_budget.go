package automation

import (
	"encoding/json"

	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
)

const maxMCPTextBytes = 48 << 10

func fitMCPText(opName string, payload, dataMap map[string]any, hasMap bool) string {
	// Preserve essential identification/pagination metadata when trimming oversized data.
	delete(payload, "data")
	payload["text_truncated"] = true
	if hasMap && (opName == "node_chat_read" || opName == "messages_list" || opName == "nodes_list" || opName == "conversation_results") {
		if compact := fitChatText(opName, payload, dataMap); compact != "" {
			return compact
		}
	}
	if hint := overBudgetNextStep(opName, dataMap); hint != "" {
		payload["next_step"] = hint
	}
	if opName == "harnesses_models" && hasMap {
		if b, ok := fitHarnessesModelsOverBudgetJSON(payload, dataMap); ok {
			return string(b)
		}
	}
	if hasMap {
		if compact := compactOverBudgetData(opName, dataMap); len(compact) > 0 {
			payload["data"] = compact
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "Completed"
	}
	return clampUTF8(string(raw), maxMCPTextBytes)
}

func compactOverBudgetData(opName string, dataMap map[string]any) map[string]any {
	if opName == "workers_get" {
		return compactWorkersGetOverBudget(dataMap)
	}
	if opName == "harnesses_models" {
		return compactHarnessesModelsOverBudget(dataMap)
	}
	keys := []string{"turn_id", "worker_id", "workspace_id", "alias", "state", "truncated", "expired", "result_truncated", "result_bytes", "next_cursor", "has_more", "next_after_seq", "earlier_before_seq", "triggered_turn_id", "error_code", "latest_commentary_seq", "delivered_commentary_seq", "commentaries_truncated", "details_omitted", "request_id", "delivery_mode", "context_notice"}
	if opName == "workers_result" {
		// Do not advertise next_cursor when the page text was omitted; preserve offset
		// so text-only clients retry the same page with a smaller max_bytes.
		keys = []string{"turn_id", "worker_id", "part", "state", "offset", "total_bytes", "complete", "expired", "partial", "result_truncated"}
	} else if opName == "workers_turns" {
		// Do not advertise next_cursor when items were omitted; preserve request
		// cursor so text-only clients retry this same page with a smaller limit.
		keys = []string{"worker_id", "workspace_id", "filter", "cursor", "has_more", "truncated"}
	}
	compact := map[string]any{}
	for _, k := range keys {
		if v, ok := dataMap[k]; ok && v != nil && v != "" {
			compact[k] = v
		}
	}
	if cs := compactContextSnapshotMap(dataMap["context_snapshot"]); len(cs) > 0 {
		compact["context_snapshot"] = cs
	}
	return compact
}

func overBudgetNextStep(opName string, dataMap map[string]any) string {
	if opName == "harnesses_models" {
		return modelsOverBudgetHint(dataMap)
	}
	return workerOverBudgetHint(opName, dataMap)
}

func clampUTF8(s string, maxBytes int) string {
	return textcodec.ClampUTF8String(s, maxBytes)
}
