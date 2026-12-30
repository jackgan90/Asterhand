package automation

import (
	"encoding/json"
	"fmt"
	"strings"
)

func workerNextStepHint(opName string, dataMap map[string]any, response Response) string {
	switch opName {
	case "workers_create":
		if wid, _ := dataMap["worker_id"].(string); wid != "" {
			if cs, ok := dataMap["context_snapshot"].(map[string]any); ok {
				if st, _ := cs["status"].(string); st == "pending" {
					return fmt.Sprintf("Worker created with frozen context snapshot (pending); call workers_send(worker_id=%q, prompt=...) to deliver the snapshot with the first turn.", wid)
				}
			}
		}
	case "workers_send":
		if tid, _ := dataMap["turn_id"].(string); tid != "" {
			base := fmt.Sprintf("Turn accepted. Call workers_wait(turn_id=%q) in this conversation until terminal (or run the cli_path from capabilities with `wait %s` in a background shell for long turns).", tid, tid)
			notice, _ := dataMap["context_notice"].(string)
			if notice == "" && response.Receipt != nil && len(response.Receipt.Result) > 0 {
				var rm map[string]any
				if json.Unmarshal(response.Receipt.Result, &rm) == nil {
					notice, _ = rm["context_notice"].(string)
				}
			}
			if notice != "" {
				return notice + " " + base
			}
			return base
		}
	case "workers_wait", "workers_get":
		return workerTurnHint(dataMap)
	case "workers_wait_any":
		if trig, _ := dataMap["triggered_turn_id"].(string); trig != "" {
			return fmt.Sprintf("Turn %q requires attention (completed, waiting_input, or terminal/reconciliation). Inspect its state/preview, call workers_reply if waiting_input or workers_result if truncated, and continue monitoring remaining active turns with workers_wait_any.", trig)
		}
		return "All watched turns are still active (or waiting on human approval). Continue calling workers_wait_any with the active turn_ids."
	case "workers_steer":
		return "Steering message injected into the running turn. Continue calling workers_wait to observe worker progress and response."
	case "workers_reply":
		if esc, _ := dataMap["escalated"].(bool); esc {
			return "Question escalated to the human desktop/Web prompt. Continue calling workers_wait until the human responds."
		}
		if def, _ := dataMap["deferred"].(bool); def {
			return "Human escalation deferred while you verify. Call workers_reply with your answer (or escalate_to_human=true, or defer_seconds again) before escalate_at."
		}
		return "Reply delivered to worker. Continue calling workers_wait until the turn finishes."
	case "workers_result":
		part, _ := dataMap["part"].(string)
		isPartial, _ := dataMap["partial"].(bool)
		if next, _ := dataMap["next_cursor"].(string); next != "" {
			tid, _ := dataMap["turn_id"].(string)
			if part == "prompt" {
				return fmt.Sprintf("More prompt text available. Call workers_result(turn_id=%q, part=\"prompt\", cursor=%q).", tid, next)
			}
			if isPartial {
				return fmt.Sprintf("More partial output available (not a completed final answer). Call workers_result(turn_id=%q, cursor=%q).", tid, next)
			}
			return fmt.Sprintf("More result text available. Call workers_result(turn_id=%q, cursor=%q).", tid, next)
		}
		if rt, _ := dataMap["result_truncated"].(bool); rt {
			if isPartial {
				return "Reached end of retained partial output (not a completed final answer); the original partial output exceeded the 2 MiB storage cap and was truncated when saved."
			}
			return "Reached end of retained result text; the original final answer exceeded the 2 MiB storage cap and was truncated when saved."
		}
	}
	return ""
}

func workerTurnHint(dataMap map[string]any) string {
	state, _ := dataMap["state"].(string)
	tid, _ := dataMap["turn_id"].(string)
	switch state {
	case "running", "queued":
		if ev, ok := dataMap["stream_events"].(float64); ok && ev > 0 {
			elapsed, _ := dataMap["elapsed_seconds"].(float64)
			idle, _ := dataMap["idle_seconds"].(float64)
			return fmt.Sprintf("Turn is still %s (elapsed=%ds, idle=%ds, stream_events=%d). Continue calling workers_wait(turn_id=%q).", state, int(elapsed), int(idle), int64(ev), tid)
		}
		return fmt.Sprintf("Turn is still %s. Continue calling workers_wait(turn_id=%q).", state, tid)
	case "waiting_approval":
		return fmt.Sprintf("Turn is waiting for human permission approval in Asterhand desktop/Web UI. Caller cannot approve on the user's behalf; do not cancel—inform the user if helpful and continue calling workers_wait(turn_id=%q).", tid)
	case "waiting_input":
		if pi, ok := dataMap["pending_interaction"].(map[string]any); ok {
			if vis, _ := pi["visible_to_human"].(bool); vis {
				return fmt.Sprintf("Turn is waiting for human input in Asterhand desktop/Web UI (already escalated). Continue calling workers_wait(turn_id=%q).", tid)
			}
		}
		return fmt.Sprintf("Worker asked a business question (see pending_interaction.questions). Answer via workers_reply(turn_id=%q, text=...) or escalate via workers_reply(turn_id=%q, escalate_to_human=true).", tid, tid)
	case "completed":
		if trunc, _ := dataMap["truncated"].(bool); trunc {
			if cur, _ := dataMap["next_cursor"].(string); cur != "" {
				return fmt.Sprintf("Turn completed with truncated preview. Call workers_result(turn_id=%q, cursor=%q) to read the rest.", tid, cur)
			}
			return fmt.Sprintf("Turn completed with truncated preview. Call workers_result(turn_id=%q) with cursor to read the rest.", tid)
		}
		if avail, ok := dataMap["answer_available"].(bool); ok && !avail {
			return fmt.Sprintf("Turn completed without a candidate final answer; inspect workers_logs(turn_id=%q).", tid)
		}
	case "blocked_unsupported_approval", "blocked_unsupported_user_input":
		if dataMap["error_code"] == "read_only_permission_denied" {
			return appendChangedFilesNote(fmt.Sprintf("The read-only policy denied a tool and the worker returned no final answer. Check error_message and match the call ID in workers_logs(turn_id=%q, tail=true). No approval is pending.", tid), dataMap)
		}
		return appendChangedFilesNote("Worker requested an unsupported interactive approval or user question and stopped cleanly; report the reason to the user.", dataMap)
	case "interrupted", "cancelled", "cancelled_authorization_revoked", "failed":
		return appendChangedFilesNote(fmt.Sprintf("Turn ended with non-success state %q (partial output is not a completed review); inspect workers_logs(turn_id=%q).", state, tid), dataMap)
	case "reconciliation_required":
		return fmt.Sprintf("Turn requires reconciliation before continuing; do not resend automatically. Inspect workers_get or workers_logs(turn_id=%q).", tid)
	}
	return ""
}

func appendChangedFilesNote(base string, dataMap map[string]any) string {
	afterVCS, _ := dataMap["after_vcs"].(map[string]any)
	if afterVCS == nil {
		turnObj, _ := dataMap["turn"].(map[string]any)
		afterVCS, _ = turnObj["after_vcs"].(map[string]any)
	}
	filesAny, _ := afterVCS["changed_files"].([]any)
	if len(filesAny) == 0 {
		return base
	}
	var names []string
	for i, f := range filesAny {
		if i >= 8 {
			names = append(names, fmt.Sprintf("... (+%d more)", len(filesAny)-8))
			break
		}
		if s, ok := f.(string); ok && s != "" {
			names = append(names, s)
		}
	}
	if len(names) == 0 {
		return base
	}
	return base + " Worktree currently has changed files on disk: " + strings.Join(names, ", ") + "."
}

func workerOverBudgetHint(opName string, dataMap map[string]any) string {
	switch opName {
	case "workers_result":
		tid, _ := dataMap["turn_id"].(string)
		off := readInt64Value(dataMap["offset"])
		if tid != "" {
			if part, _ := dataMap["part"].(string); part == "prompt" {
				return fmt.Sprintf("Text projection exceeded single-message budget; retry this page with a smaller slice via workers_result(turn_id=%q, part=\"prompt\", cursor=\"%d\", max_bytes=8192).", tid, off)
			}
			return fmt.Sprintf("Text projection exceeded single-message budget; retry this page with a smaller slice via workers_result(turn_id=%q, cursor=\"%d\", max_bytes=8192).", tid, off)
		}
		return "Text projection exceeded single-message budget; retry this page with a smaller max_bytes."
	case "workers_get":
		if tid := workersGetFocusTurnID(dataMap); tid != "" {
			return fmt.Sprintf("Text projection exceeded single-message budget; omitted verbose turn histories while keeping worker and recent turn summaries. Call workers_wait(turn_id=%q, wait_seconds=1) (or pass any listed turn_id) to inspect a turn's summary and whether stored output is still available or expired.", tid)
		}
		return "Text projection exceeded single-message budget; omitted verbose worker details. Call workers_wait(turn_id=..., wait_seconds=1) to inspect a specific turn's summary and whether stored output is still available or expired."
	case "workers_wait":
		if exp, _ := dataMap["expired"].(bool); exp {
			return "Text projection exceeded single-message budget; stored body has expired under retention or capacity limits."
		}
		tid, _ := dataMap["turn_id"].(string)
		cur, _ := dataMap["next_cursor"].(string)
		if tid != "" && cur != "" {
			return fmt.Sprintf("Text projection exceeded single-message budget; call workers_result(turn_id=%q, cursor=%q) to read paginated output.", tid, cur)
		}
		if tid != "" {
			return fmt.Sprintf("Text projection exceeded single-message budget; call workers_result(turn_id=%q, cursor=\"0\") to read paginated output.", tid)
		}
		return "Text projection exceeded single-message budget; read full body with workers_result using cursor pagination."
	case "workers_wait_any":
		if trig, _ := dataMap["triggered_turn_id"].(string); trig != "" {
			return fmt.Sprintf("Text projection exceeded single-message budget; inspect turn %q via workers_wait(turn_id=%q) or workers_result(turn_id=%q, cursor=\"0\").", trig, trig, trig)
		}
		return "Text projection exceeded single-message budget; inspect individual turns via workers_wait(turn_id=...) or workers_result(turn_id=..., cursor=\"0\")."
	case "workers_list":
		if cur, _ := dataMap["next_cursor"].(string); cur != "" {
			return fmt.Sprintf("Text projection exceeded single-message budget; call workers_list(cursor=%q) with a smaller limit to read remaining workers.", cur)
		}
		return "Text projection exceeded single-message budget; call workers_list with a smaller limit or workspace_id filter."
	case "workers_turns":
		wid, _ := dataMap["worker_id"].(string)
		ws, _ := dataMap["workspace_id"].(string)
		flt, _ := dataMap["filter"].(string)
		cur, _ := dataMap["cursor"].(string)
		retryLimit := 10
		if items := toMapSlice(dataMap["items"]); len(items) > 0 {
			if half := len(items) / 2; half < retryLimit {
				if half < 1 {
					retryLimit = 1
				} else {
					retryLimit = half
				}
			}
		}
		if wid != "" {
			args := fmt.Sprintf("worker_id=%q", wid)
			if ws != "" {
				args += fmt.Sprintf(", workspace_id=%q", ws)
			}
			if flt != "" {
				args += fmt.Sprintf(", filter=%q", flt)
			}
			if cur != "" {
				args += fmt.Sprintf(", cursor=%q", cur)
			}
			return fmt.Sprintf("Text projection exceeded single-message budget; retry workers_turns(%s, limit=%d) with a smaller limit.", args, retryLimit)
		}
		return "Text projection exceeded single-message budget; retry workers_turns with a smaller limit."
	case "workers_logs":
		tid, _ := dataMap["turn_id"].(string)
		if nextSeq := readInt64Value(dataMap["next_after_seq"]); tid != "" && nextSeq > 0 {
			return fmt.Sprintf("Text projection exceeded single-message budget; call workers_logs(turn_id=%q, after_seq=%d, limit=10).", tid, nextSeq)
		}
		if beforeSeq := readInt64Value(dataMap["earlier_before_seq"]); tid != "" && beforeSeq > 0 {
			return fmt.Sprintf("Text projection exceeded single-message budget; call workers_logs(turn_id=%q, tail=true, before_seq=%d, limit=10).", tid, beforeSeq)
		}
		if tid != "" {
			return fmt.Sprintf("Text projection exceeded single-message budget; retry workers_logs(turn_id=%q, limit=10) with a smaller limit.", tid)
		}
		return "Text projection exceeded single-message budget; retry workers_logs with a smaller limit."
	}
	return ""
}

func compactContextSnapshotMap(raw any) map[string]any {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	out := map[string]any{}
	for _, k := range []string{"snapshot_id", "status", "source_harness", "source_windows", "byte_len", "body_purged", "truncated", "source_turns_expired", "hint"} {
		if v, exists := m[k]; exists && v != nil && v != "" {
			out[k] = v
		}
	}
	return out
}

func compactWorkersGetOverBudget(dataMap map[string]any) map[string]any {
	compact := map[string]any{}
	if summary, ok := dataMap["summary"].(map[string]any); ok && len(summary) > 0 {
		compact["summary"] = summary
	}
	if more, ok := dataMap["turns_has_more"].(bool); ok && more {
		compact["turns_has_more"] = true
	}
	if w, ok := dataMap["worker"].(map[string]any); ok {
		cw := map[string]any{}
		for _, k := range []string{"worker_id", "workspace_id", "alias", "harness_id", "state", "active_turn_id"} {
			if v, exists := w[k]; exists && v != nil && v != "" {
				cw[k] = v
			}
		}
		if cs := compactContextSnapshotMap(w["context_snapshot"]); len(cs) > 0 {
			cw["context_snapshot"] = cs
		}
		if len(cw) > 0 {
			compact["worker"] = cw
		}
	}
	if rawTurns := toMapSlice(dataMap["turns"]); len(rawTurns) > 0 {
		const maxCompactTurns = 50
		limit := len(rawTurns)
		if limit > maxCompactTurns {
			limit = maxCompactTurns
			compact["turns_total"] = len(rawTurns)
		}
		turns := make([]map[string]any, 0, limit)
		for _, tm := range rawTurns[:limit] {
			ct := map[string]any{}
			for _, k := range []string{"turn_id", "state", "error_code"} {
				if v, exists := tm[k]; exists && v != nil && v != "" {
					ct[k] = v
				}
			}
			if avail, ok := tm["answer_available"].(bool); ok {
				ct["answer_available"] = avail
			}
			if rb := readInt64Value(tm["result_bytes"]); rb > 0 {
				ct["result_bytes"] = rb
			}
			if rt, ok := tm["result_truncated"].(bool); ok && rt {
				ct["result_truncated"] = true
			}
			if len(ct) > 0 {
				turns = append(turns, ct)
			}
		}
		if len(turns) > 0 {
			compact["turns"] = turns
		}
	}
	return compact
}

func workersGetFocusTurnID(dataMap map[string]any) string {
	if w, ok := dataMap["worker"].(map[string]any); ok {
		if active, _ := w["active_turn_id"].(string); active != "" {
			return active
		}
	}
	for _, tm := range toMapSlice(dataMap["turns"]) {
		if tid, _ := tm["turn_id"].(string); tid != "" {
			return tid
		}
	}
	return ""
}
