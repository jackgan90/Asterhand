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
	answer, source, available, partialOutput, _ = selectFinalAnswerWithItems(status, items)
	return answer, source, available, partialOutput
}

func selectFinalAnswerWithItems(status string, items []NativeItem) (answer string, source string, available bool, partialOutput string, itemIDs []string) {
	dedup := dedupeItems(items)
	if status != TurnCompleted {
		for i := len(dedup) - 1; i >= 0; i-- {
			it := dedup[i]
			if it.Type != "agentMessage" || it.Phase == "commentary" {
				continue
			}
			if txt := strings.TrimSpace(it.Text); txt != "" {
				var ids []string
				if it.ItemID != "" {
					ids = []string{it.ItemID}
				}
				return "", AnswerSourceNone, false, txt, ids
			}
		}
		return "", AnswerSourceNone, false, "", nil
	}

	var finals []string
	var finalIDs []string
	for _, it := range dedup {
		if it.Type == "agentMessage" && it.Phase == "final_answer" {
			if txt := strings.TrimSpace(it.Text); txt != "" {
				finals = append(finals, txt)
				if it.ItemID != "" {
					finalIDs = append(finalIDs, it.ItemID)
				}
			}
		}
	}
	if len(finals) > 0 {
		return strings.Join(finals, "\n\n"), AnswerSourceFinal, true, "", finalIDs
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
				var ids []string
				if it.ItemID != "" {
					ids = []string{it.ItemID}
				}
				return txt, AnswerSourceFallback, true, "", ids
			}
		}
	}
	return "", AnswerSourceNone, false, "", nil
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
