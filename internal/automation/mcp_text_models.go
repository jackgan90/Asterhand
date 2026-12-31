package automation

import (
	"encoding/json"
	"fmt"
	"strings"
)

func modelsOverBudgetHint(dataMap map[string]any) string {
	hid, _ := dataMap["harness_id"].(string)
	status, _ := dataMap["status"].(string)
	if status == "login_required" {
		if ns, _ := dataMap["next_step"].(string); strings.TrimSpace(ns) != "" {
			return clampUTF8(strings.TrimSpace(ns), 512)
		}
		return fmt.Sprintf("Text projection exceeded single-message budget; authenticate %s natively on this machine, then retry harnesses_models with refresh=true.", hid)
	}
	def, _ := dataMap["default_model"].(string)
	hid = clampUTF8(hid, 64)
	if def != "" && len(def) <= 2048 {
		return fmt.Sprintf("Text projection exceeded single-message budget; use listed model ids or omit model for default (%s) on %s.", def, hid)
	}
	return "Text projection exceeded single-message budget; default_model was omitted or compact list shown—use listed model ids or omit model in workers_create."
}

func annotateHarnessesModelsHiddenTags(dataMap map[string]any) map[string]any {
	rawModels := toMapSlice(dataMap["models"])
	if len(rawModels) == 0 {
		return dataMap
	}
	outMap := make(map[string]any, len(dataMap))
	for k, v := range dataMap {
		outMap[k] = v
	}
	tagged := make([]map[string]any, 0, len(rawModels))
	for _, m := range rawModels {
		item := make(map[string]any, len(m)+1)
		for k, v := range m {
			item[k] = v
		}
		if hid, _ := item["hidden"].(bool); hid {
			item["tag"] = "[hidden]"
		}
		tagged = append(tagged, item)
	}
	outMap["models"] = tagged
	return outMap
}

func compactHarnessesModelsBase(dataMap map[string]any) map[string]any {
	compact := map[string]any{}
	strCaps := map[string]int{
		"harness_id":               64,
		"version":                  128,
		"status":                   32,
		"message":                  512,
		"source":                   32,
		"default_model_source":     64,
		"default_reasoning_effort": 64,
	}
	for k, maxLen := range strCaps {
		if s, ok := dataMap[k].(string); ok && s != "" {
			compact[k] = clampUTF8(s, maxLen)
		}
	}
	if def, ok := dataMap["default_model"].(string); ok && def != "" {
		compact["default_model"] = def
	}
	for _, k := range []string{"cached", "may_be_incomplete", "upstream_truncated", "truncated", "total_models"} {
		if v, ok := dataMap[k]; ok && v != nil {
			compact[k] = v
		}
	}
	return compact
}

func compactModelSummaryItem(m map[string]any) map[string]any {
	item := map[string]any{}
	if id, _ := m["id"].(string); id != "" {
		item["id"] = id
	}
	if tiers, ok := m["supported_service_tiers"]; ok {
		item["supported_service_tiers"] = tiers
	}
	if defTier, _ := m["default_service_tier"].(string); defTier != "" {
		item["default_service_tier"] = defTier
	}
	if def, _ := m["is_default"].(bool); def {
		item["is_default"] = true
	}
	if hid, _ := m["hidden"].(bool); hid {
		item["hidden"] = true
		item["tag"] = "[hidden]"
	}
	return item
}

func compactHarnessesModelsOverBudget(dataMap map[string]any) map[string]any {
	compact := compactHarnessesModelsBase(dataMap)
	if def, _ := compact["default_model"].(string); len(def) > 2048 {
		delete(compact, "default_model")
		delete(compact, "default_model_source")
		delete(compact, "default_reasoning_effort")
	}
	rawModels := toMapSlice(dataMap["models"])
	if len(rawModels) > 0 {
		if len(rawModels) > 32 {
			compact["truncated"] = true
		}
		preview := make([]map[string]any, 0, min(len(rawModels), 32))
		for i, m := range rawModels {
			if i >= 32 {
				break
			}
			item := compactModelSummaryItem(m)
			if len(item) > 0 {
				preview = append(preview, item)
			}
		}
		if len(preview) > 0 {
			compact["models"] = preview
		}
	}
	return compact
}

func fitHarnessesModelsOverBudgetJSON(payload, dataMap map[string]any) ([]byte, bool) {
	compact := compactHarnessesModelsBase(dataMap)
	rawModels := toMapSlice(dataMap["models"])
	payload["data"] = compact
	baseBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, false
	}
	if len(baseBytes) > maxMCPTextBytes {
		delete(compact, "default_model")
		delete(compact, "default_model_source")
		delete(compact, "default_reasoning_effort")
		if status, _ := dataMap["status"].(string); status != "login_required" {
			payload["next_step"] = "Text projection exceeded single-message budget; default_model was omitted to fit budget—use listed model ids or omit model in workers_create."
		}
		baseBytes, err = json.Marshal(payload)
	}
	if err != nil || len(baseBytes) > maxMCPTextBytes {
		delete(compact, "message")
		delete(compact, "version")
		baseBytes, err = json.Marshal(payload)
		if err != nil || len(baseBytes) > maxMCPTextBytes {
			return nil, false
		}
	}

	preview := make([]map[string]any, 0, len(rawModels))
	for _, m := range rawModels {
		item := compactModelSummaryItem(m)
		if len(item) == 0 {
			continue
		}
		candidate := append(preview, item)
		compact["models"] = candidate
		if len(candidate) < len(rawModels) {
			compact["truncated"] = true
		}
		b, mErr := json.Marshal(payload)
		if mErr == nil && len(b) <= maxMCPTextBytes {
			preview = candidate
			continue
		}
		// Mark truncated and finalize with the largest prefix that fits maxMCPTextBytes.
		compact["truncated"] = true
		if len(preview) > 0 {
			compact["models"] = preview
		} else {
			delete(compact, "models")
		}
		if finalB, fErr := json.Marshal(payload); fErr == nil && len(finalB) <= maxMCPTextBytes {
			return finalB, true
		}
		// If setting truncated:true slightly crossed budget, pop one preview item.
		if len(preview) > 0 {
			preview = preview[:len(preview)-1]
			if len(preview) > 0 {
				compact["models"] = preview
			} else {
				delete(compact, "models")
			}
		}
		if finalB, fErr := json.Marshal(payload); fErr == nil && len(finalB) <= maxMCPTextBytes {
			return finalB, true
		}
		return baseBytes, true
	}

	if len(preview) > 0 {
		compact["models"] = preview
	}
	if finalB, fErr := json.Marshal(payload); fErr == nil && len(finalB) <= maxMCPTextBytes {
		return finalB, true
	}
	return baseBytes, true
}
