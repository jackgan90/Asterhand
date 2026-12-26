package automation

import (
	"bytes"
	"encoding/json"
)

// Normalize typed pages as well as maps without modifying structuredContent.
// Do not round int64 result positions through float64.
func fitChatText(name string, payload, data map[string]any) string {
	raw, err := json.Marshal(data)
	if err != nil {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var page map[string]any
	if dec.Decode(&page) != nil {
		return ""
	}
	out := pickFields(page, "target_node_id", "conversation_id", "turn_operation_id")
	switch name {
	case "nodes_list":
		out["items"] = chatReferences(page["items"], "node_id", "name", "online")
		out["next"] = page["next"]
		payload["next_step"] = "Use nodes_get for node details. Continue with next after these items."
	case "conversation_results":
		out = sequencePrefix(page)
		payload["next_step"] = "Resume after the last returned sequence."
	case "node_chat_read", "messages_list":
		switch {
		case page["page"] != nil:
			history, _ := page["page"].(map[string]any)
			h := pickFields(history, "cursor", "next_offset", "has_more", "reset")
			h["messages"] = messageReferences(history["messages"])
			out["page"] = h
			payload["next_step"] = "Read omitted text with node_chat_read action=message and each message_id before advancing the history page."
			if name == "messages_list" {
				payload["next_step"] = "Read omitted text with messages_get before advancing the history page."
			}
		case page["results"] != nil:
			results, _ := page["results"].(map[string]any)
			out["results"] = sequencePrefix(results)
			payload["next_step"] = "Continue results with offset set to the last returned sequence."
		case page["conversations"] != nil:
			out["conversations"] = chatReferences(page["conversations"], "id", "title")
			out["next_offset"] = page["next_offset"]
		case page["fragment"] != nil:
			f, _ := page["fragment"].(map[string]any)
			out["fragment"] = pickFields(f, "message_id", "offset")
			payload["next_step"] = "Read this fragment from structuredContent before advancing."
		default:
			for _, field := range []string{"turn", "queue_item", "live"} {
				if v, ok := page[field].(map[string]any); ok {
					out[field] = pickFields(v, "id", "turn_id", "conversation_id", "operation_id", "state", "run", "delivery")
				}
			}
			payload["next_step"] = "Read structuredContent before advancing the current offset."
			if activities, ok := page["activities"].(map[string]any); ok {
				out["activities"] = sequencePrefix(activities)
				payload["next_step"] = "For tool updates, reconcile with offset set to activities.next. Read omitted live text from structuredContent."
			}
		}
	default:
		return ""
	}
	payload["data"] = out
	b, err := json.Marshal(payload)
	if err != nil || len(b) > maxMCPTextBytes {
		payload["data"] = pickFields(page, "target_node_id", "conversation_id", "turn_operation_id")
		payload["next_step"] = "Use structuredContent for this page. Do not advance the cursor."
		b, _ = json.Marshal(payload)
	}
	if len(b) > maxMCPTextBytes {
		return ""
	}
	return string(b)
}

func pickFields(v map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, key := range keys {
		if val, ok := v[key]; ok {
			out[key] = val
		}
	}
	return out
}

func fileDownloadSummary(name string, data map[string]any) (map[string]any, bool) {
	fields := []string{"id", "next", "done", "image"}
	switch name {
	case "conversations_file_read":
		return pickFields(data, fields...), true
	case "node_chat_read":
		if media, ok := toStringMap(data["media"]); ok {
			if meta, ok := toStringMap(media["image"]); ok && meta["kind"] == "file" {
				out := pickFields(data, "target_node_id", "conversation_id")
				out["media"] = pickFields(media, fields...)
				return out, true
			}
		}
	}
	return nil, false
}

func messageReferences(messages any) []map[string]any {
	items, _ := messages.([]any)
	refs := chatReferences(messages, "id", "role", "turn_id")
	for i, raw := range items {
		item, _ := raw.(map[string]any)
		blocks, _ := item["blocks"].([]any)
		var ids []string
		for _, rawBlock := range blocks {
			block, _ := rawBlock.(map[string]any)
			file, _ := block["image"].(map[string]any)
			if id, ok := file["id"].(string); ok && block["type"] == "file" {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			refs[i]["file_ids"] = ids
		}
	}
	return refs
}

func chatReferences(data any, fields ...string) []map[string]any {
	items, _ := data.([]any)
	refs := make([]map[string]any, 0, len(items))
	for _, v := range items {
		item, _ := v.(map[string]any)
		refs = append(refs, pickFields(item, fields...))
	}
	return refs
}

// Both tool updates and results are ordered by sequence. When only a prefix
// fits, continue after the last returned item, never after the entire page.
func sequencePrefix(page map[string]any) map[string]any {
	out := pickFields(page, "next", "has_more")
	items, _ := page["items"].([]any)
	remaining := maxMCPTextBytes - 2048
	for i, v := range items {
		b, _ := json.Marshal(v)
		remaining -= len(b) + 1
		if remaining >= 0 {
			continue
		}
		out["has_more"] = true
		delete(out, "next")
		if i > 0 {
			last, _ := items[i-1].(map[string]any)
			out["next"] = last["sequence"]
		}
		items = items[:i]
		break
	}
	out["items"] = items
	return out
}
