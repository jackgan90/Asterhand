package workers

import "strings"

const (
	AnswerSourceFinal    = "final_answer"
	AnswerSourceFallback = "fallback_last_candidate_assistant_message"
	AnswerSourceNone     = "none"
)

// SelectFinalAnswer applies the strict M1 candidate selection rule:
//   - Only status == "completed" may publish an authoritative final answer.
//   - On "completed": collect all agentMessage items with phase == "final_answer"
//     in deduplicated order; if none exist, exclude known commentary/tool items
//     and pick the LAST remaining agentMessage with empty phase or partial_answer.
//   - On any non-completed state (interrupted, cancelled, failed, reconciliation_required):
//     never publish a final answer (available=false), returning any assistant text
//     strictly as explicit partialOutput.
func SelectFinalAnswer(status string, items []NativeItem) (answer string, source string, available bool, partialOutput string) {
	dedup := dedupeItems(items)
	if status != TurnCompleted {
		for i := len(dedup) - 1; i >= 0; i-- {
			it := dedup[i]
			if it.Type != "agentMessage" || it.Phase == "commentary" {
				continue
			}
			if txt := strings.TrimSpace(it.Text); txt != "" {
				return "", AnswerSourceNone, false, txt
			}
		}
		return "", AnswerSourceNone, false, ""
	}

	var finals []string
	for _, it := range dedup {
		if it.Type == "agentMessage" && it.Phase == "final_answer" {
			if txt := strings.TrimSpace(it.Text); txt != "" {
				finals = append(finals, txt)
			}
		}
	}
	if len(finals) > 0 {
		return strings.Join(finals, "\n\n"), AnswerSourceFinal, true, ""
	}

	for i := len(dedup) - 1; i >= 0; i-- {
		it := dedup[i]
		if it.Type != "agentMessage" {
			continue
		}
		if it.Phase == "commentary" {
			continue
		}
		if it.Phase == "" || it.Phase == "partial_answer" {
			if txt := strings.TrimSpace(it.Text); txt != "" {
				return txt, AnswerSourceFallback, true, ""
			}
		}
	}
	return "", AnswerSourceNone, false, ""
}

func dedupeItems(items []NativeItem) []NativeItem {
	out := make([]NativeItem, 0, len(items))
	idxByID := map[string]int{}
	for _, it := range items {
		if it.ItemID != "" {
			if idx, ok := idxByID[it.ItemID]; ok {
				out[idx] = it
				continue
			}
			idxByID[it.ItemID] = len(out)
		}
		out = append(out, it)
	}
	return out
}
