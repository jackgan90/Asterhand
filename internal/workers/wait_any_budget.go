package workers

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
)

const (
	waitAnyPerItemPreviewBytes = 4 << 10
	// Keep serialized workers_wait_any data comfortably inside both
	// automation.MaxResponse (64 KiB) and the MCP text projection cap (48 KiB)
	// after outer response / next_step wrappers.
	waitAnyMaxPayloadJSONBytes = 46 << 10
)

type waitAnyEnvelope struct {
	TriggeredTurnID string        `json:"triggered_turn_id,omitempty"`
	Items           []WaitAnyItem `json:"items"`
}

type waitAnyCandidate struct {
	previewChunk string
	totalBytes   int
	comments     []CommentaryEntry
}

type waitAnySlot struct {
	idx       int
	isPreview bool
	baseSize  int
	fullCap   string
	fullItem  WaitAnyItem
	fullNeed  int
}

func int64Ptr(v int64) *int64 {
	return &v
}

func interactionInspectHint(workerID, turnID, kind string) string {
	if kind == InteractionInput {
		return fmt.Sprintf("Full input details omitted to fit batch budget; call workers_wait(turn_id=%q, wait_seconds=1) or workers_get(worker_id=%q) to inspect all questions before replying.", turnID, workerID)
	}
	return fmt.Sprintf("Full approval details omitted to fit batch budget; call workers_get(worker_id=%q) or workers_wait(turn_id=%q, wait_seconds=1) to inspect full command/paths.", workerID, turnID)
}

func compactInteractionDetails(pi *InteractionView, workerID, turnID string, dropQuestions bool) {
	if pi == nil {
		return
	}
	changed := false
	if pi.Command != "" {
		pi.Command = ""
		changed = true
	}
	if len(pi.Paths) > 0 {
		pi.Paths = nil
		changed = true
	}
	if s := truncateSummary(pi.Summary, 200); s != pi.Summary {
		pi.Summary = s
		changed = true
	}
	if r := truncateSummary(pi.Reason, 200); r != pi.Reason {
		pi.Reason = r
		changed = true
	}
	if n := truncateSummary(pi.EscalationNote, 200); n != pi.EscalationNote {
		pi.EscalationNote = n
		changed = true
	}
	if dropQuestions && len(pi.Questions) > 0 {
		pi.Questions = nil
		changed = true
	}
	if changed {
		pi.DetailsTruncated = true
		pi.InspectHint = interactionInspectHint(workerID, turnID, pi.Kind)
	}
}

func waitAnyJSONSize(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return len(b)
}

func applyWaitAnyPreview(base WaitAnyItem, totalBytes int, preview string) WaitAnyItem {
	out := base
	out.AnswerPreview = preview
	if len(preview) < totalBytes {
		out.Truncated = true
		out.NextCursor = strconv.Itoa(len(preview))
	} else {
		out.Truncated = false
		out.NextCursor = ""
	}
	return out
}

// minimalWaitAnyItem constructs a strictly bounded WaitAnyItem from an empty
// struct using an explicit allowlist so extreme metadata or future fields can
// never push a workers_wait_any batch past budget.
func minimalWaitAnyItem(it WaitAnyItem) WaitAnyItem {
	var pi *InteractionView
	if it.PendingInteraction != nil {
		pi = &InteractionView{
			RequestID:        it.PendingInteraction.RequestID,
			Kind:             it.PendingInteraction.Kind,
			TurnID:           it.TurnID,
			WorkerID:         it.WorkerID,
			VisibleToHuman:   it.PendingInteraction.VisibleToHuman,
			ClaimedByCaller:  it.PendingInteraction.ClaimedByCaller,
			DetailsTruncated: true,
			InspectHint:      it.PendingInteraction.InspectHint,
		}
	}
	return WaitAnyItem{
		TurnID:                 it.TurnID,
		WorkerID:               it.WorkerID,
		WorkspaceID:            it.WorkspaceID,
		HarnessID:              it.HarnessID,
		State:                  it.State,
		AnswerAvailable:        it.AnswerAvailable,
		AnswerSource:           it.AnswerSource,
		Truncated:              it.Truncated,
		Expired:                it.Expired,
		ResultTruncated:        it.ResultTruncated,
		ResultBytes:            it.ResultBytes,
		NextCursor:             it.NextCursor,
		ElapsedSeconds:         it.ElapsedSeconds,
		IdleSeconds:            it.IdleSeconds,
		StreamEvents:           it.StreamEvents,
		StreamBytes:            it.StreamBytes,
		ErrorCode:              it.ErrorCode,
		LatestCommentarySeq:    it.LatestCommentarySeq,
		DeliveredCommentarySeq: it.DeliveredCommentarySeq,
		CommentariesTruncated:  it.CommentariesTruncated,
		PendingInteraction:     pi,
	}
}

func compactWaitAnyBaseItems(triggered string, items []WaitAnyItem, maxBytes int) int {
	size := func() int {
		return waitAnyJSONSize(waitAnyEnvelope{TriggeredTurnID: triggered, Items: items})
	}
	used := size()
	if used <= maxBytes {
		return used
	}
	apply := func(includeTriggered bool, fn func(*WaitAnyItem)) bool {
		for i := range items {
			if !includeTriggered && items[i].TurnID == triggered {
				continue
			}
			fn(&items[i])
		}
		used = size()
		return used <= maxBytes
	}
	if apply(false, func(it *WaitAnyItem) {
		if it.AfterVCS != nil {
			it.AfterVCS.ChangedFiles = nil
		}
	}) || apply(true, func(it *WaitAnyItem) {
		if it.AfterVCS != nil {
			it.AfterVCS.ChangedFiles = nil
		}
	}) || apply(false, func(it *WaitAnyItem) { it.AfterVCS = nil }) ||
		apply(true, func(it *WaitAnyItem) { it.AfterVCS = nil }) ||
		apply(true, func(it *WaitAnyItem) {
			it.ErrorMessage = truncateSummary(it.ErrorMessage, 256)
			it.Progress = truncateSummary(it.Progress, 120)
		}) {
		return used
	}
	// Compact heavy PendingInteraction payloads while preserving turn state,
	// request_id, kind, handler flags (visible_to_human/claimed_by_caller),
	// bounded summary, and single-turn inspection guidance.
	if apply(false, func(it *WaitAnyItem) {
		if it.PendingInteraction != nil && it.PendingInteraction.Kind == InteractionApproval {
			compactInteractionDetails(it.PendingInteraction, it.WorkerID, it.TurnID, true)
		}
	}) || apply(false, func(it *WaitAnyItem) {
		if it.PendingInteraction != nil && it.PendingInteraction.Kind != InteractionApproval {
			compactInteractionDetails(it.PendingInteraction, it.WorkerID, it.TurnID, false)
		}
	}) || apply(true, func(it *WaitAnyItem) {
		if it.PendingInteraction != nil {
			compactInteractionDetails(it.PendingInteraction, it.WorkerID, it.TurnID, it.PendingInteraction.Kind == InteractionApproval)
		}
	}) || apply(false, func(it *WaitAnyItem) {
		compactInteractionDetails(it.PendingInteraction, it.WorkerID, it.TurnID, true)
	}) || apply(true, func(it *WaitAnyItem) {
		compactInteractionDetails(it.PendingInteraction, it.WorkerID, it.TurnID, true)
	}) {
		return used
	}
	if apply(false, func(it *WaitAnyItem) {
		it.ErrorMessage = ""
		it.Progress = ""
	}) {
		return used
	}
	apply(true, func(it *WaitAnyItem) {
		if it.PendingInteraction != nil {
			it.PendingInteraction.WorkspaceRoot = ""
			it.PendingInteraction.WorkerAlias = ""
		}
	})
	if used > maxBytes {
		for i := range items {
			items[i] = minimalWaitAnyItem(items[i])
		}
		used = size()
	}
	return used
}

func fitWaitAnyPreviewSlot(base WaitAnyItem, previewChunk string, totalBytes int, fullCap string, baseSize, alloc int) (WaitAnyItem, int) {
	if alloc <= 0 || fullCap == "" {
		return base, 0
	}
	ends := utf8CursorBoundaries(fullCap, previewChunk)
	if len(fullCap) == totalBytes && len(ends) > 0 && ends[len(ends)-1] == totalBytes {
		ends = ends[:len(ends)-1]
	}
	if len(ends) == 0 {
		return base, 0
	}
	firstTooLarge := sort.Search(len(ends), func(i int) bool {
		cand := applyWaitAnyPreview(base, totalBytes, fullCap[:ends[i]])
		return waitAnyJSONSize(cand)-baseSize > alloc
	})
	if firstTooLarge == 0 {
		return base, 0
	}
	chosen := applyWaitAnyPreview(base, totalBytes, fullCap[:ends[firstTooLarge-1]])
	return chosen, waitAnyJSONSize(chosen) - baseSize
}

func fitWaitAnyCommentariesSlot(base WaitAnyItem, comments []CommentaryEntry, baseSize, alloc int) (WaitAnyItem, int) {
	if alloc <= 0 || len(comments) == 0 {
		return base, 0
	}
	for start := 0; start < len(comments); start++ {
		cand := base
		cand.Commentaries = comments[start:]
		if start == 0 {
			cand.CommentariesTruncated = false
			cand.DeliveredCommentarySeq = int64Ptr(comments[len(comments)-1].Seq)
		}
		if delta := waitAnyJSONSize(cand) - baseSize; delta <= alloc {
			return cand, delta
		}
	}
	latest := comments[len(comments)-1]
	ends := utf8CursorBoundaries(latest.Text, latest.Text)
	if len(ends) > 0 && ends[len(ends)-1] == len(latest.Text) {
		ends = ends[:len(ends)-1]
	}
	if len(ends) == 0 {
		return base, 0
	}
	firstTooLarge := sort.Search(len(ends), func(i int) bool {
		entry := latest
		entry.Text = latest.Text[:ends[i]]
		entry.Truncated = true
		cand := base
		cand.Commentaries = []CommentaryEntry{entry}
		return waitAnyJSONSize(cand)-baseSize > alloc
	})
	if firstTooLarge == 0 {
		return base, 0
	}
	entry := latest
	entry.Text = latest.Text[:ends[firstTooLarge-1]]
	entry.Truncated = true
	cand := base
	cand.Commentaries = []CommentaryEntry{entry}
	return cand, waitAnyJSONSize(cand) - baseSize
}

func buildWaitAnyTierSlots(items []WaitAnyItem, candidates []waitAnyCandidate, primary bool) []waitAnySlot {
	var slots []waitAnySlot
	for i := range items {
		if primary {
			if candidates[i].totalBytes > 0 {
				fullCap := candidates[i].previewChunk
				if candidates[i].totalBytes > waitAnyPerItemPreviewBytes {
					fullCap = fullCap[:clampUTF8String(fullCap, waitAnyPerItemPreviewBytes)]
				}
				baseSize := waitAnyJSONSize(items[i])
				fullItem := applyWaitAnyPreview(items[i], candidates[i].totalBytes, fullCap)
				slots = append(slots, waitAnySlot{
					idx:       i,
					isPreview: true,
					baseSize:  baseSize,
					fullCap:   fullCap,
					fullItem:  fullItem,
					fullNeed:  waitAnyJSONSize(fullItem) - baseSize,
				})
			} else if !IsTurnTerminal(items[i].State) && len(candidates[i].comments) > 0 {
				baseSize := waitAnyJSONSize(items[i])
				fullItem := items[i]
				fullItem.Commentaries = candidates[i].comments
				fullItem.CommentariesTruncated = false
				fullItem.DeliveredCommentarySeq = int64Ptr(candidates[i].comments[len(candidates[i].comments)-1].Seq)
				slots = append(slots, waitAnySlot{
					idx:      i,
					baseSize: baseSize,
					fullItem: fullItem,
					fullNeed: waitAnyJSONSize(fullItem) - baseSize,
				})
			}
		} else if IsTurnTerminal(items[i].State) && len(candidates[i].comments) > 0 {
			baseSize := waitAnyJSONSize(items[i])
			fullItem := items[i]
			fullItem.Commentaries = candidates[i].comments
			fullItem.CommentariesTruncated = false
			fullItem.DeliveredCommentarySeq = int64Ptr(candidates[i].comments[len(candidates[i].comments)-1].Seq)
			slots = append(slots, waitAnySlot{
				idx:      i,
				baseSize: baseSize,
				fullItem: fullItem,
				fullNeed: waitAnyJSONSize(fullItem) - baseSize,
			})
		}
	}
	return slots
}

func allocateWaitAnyTier(triggered string, items []WaitAnyItem, candidates []waitAnyCandidate, rem int, primary bool) int {
	pending := buildWaitAnyTierSlots(items, candidates, primary)
	for len(pending) > 0 {
		share := 0
		if rem > 0 {
			share = rem / len(pending)
		}
		progressed := false
		next := pending[:0]
		for _, sl := range pending {
			if sl.fullNeed <= share {
				items[sl.idx] = sl.fullItem
				rem -= sl.fullNeed
				progressed = true
			} else {
				next = append(next, sl)
			}
		}
		pending = next
		if !progressed {
			break
		}
	}
	if triggered != "" && len(pending) > 1 {
		for i := 1; i < len(pending); i++ {
			if items[pending[i].idx].TurnID == triggered {
				trigSlot := pending[i]
				copy(pending[1:i+1], pending[0:i])
				pending[0] = trigSlot
				break
			}
		}
	}
	for pos, sl := range pending {
		if rem <= 0 {
			break
		}
		alloc := rem / (len(pending) - pos)
		if sl.fullNeed <= alloc {
			items[sl.idx] = sl.fullItem
			rem -= sl.fullNeed
			continue
		}
		var updated WaitAnyItem
		var delta int
		if sl.isPreview {
			updated, delta = fitWaitAnyPreviewSlot(items[sl.idx], candidates[sl.idx].previewChunk, candidates[sl.idx].totalBytes, sl.fullCap, sl.baseSize, alloc)
		} else {
			updated, delta = fitWaitAnyCommentariesSlot(items[sl.idx], candidates[sl.idx].comments, sl.baseSize, alloc)
		}
		if delta <= alloc {
			items[sl.idx] = updated
			rem -= delta
		}
	}
	return rem
}

func fitWaitAnyBudget(triggered string, items []WaitAnyItem, candidates []waitAnyCandidate, maxBytes int) {
	for i := range items {
		if len(candidates[i].comments) > 0 && len(items[i].Commentaries) == 0 {
			items[i].CommentariesTruncated = true
			items[i].DeliveredCommentarySeq = int64Ptr(candidates[i].comments[0].Seq - 1)
		}
	}
	used := compactWaitAnyBaseItems(triggered, items, maxBytes)
	rem := allocateWaitAnyTier(triggered, items, candidates, maxBytes-used, true)
	if rem > 0 {
		allocateWaitAnyTier(triggered, items, candidates, rem, false)
	}
}
