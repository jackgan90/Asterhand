package workers

import (
	"slices"
	"strings"
	"time"
)

func (s *Service) recordCommentary(rt *runningTurn, itemID, text string, now time.Time) int64 {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	txt := truncateSummary(text, maxCommentaryBytes)
	s.mu.Lock()
	defer s.mu.Unlock()
	if rt.preview != nil {
		// Replace the live segment and append its commentary in one snapshot.
		rt.preview.clear()
	}
	rt.commentarySeq++
	entry := CommentaryEntry{
		itemID:          itemID,
		sourceTruncated: len(text) > maxCommentaryBytes,
		Seq:             rt.commentarySeq,
		Timestamp:       now,
		Text:            txt,
	}
	rt.commentaries = append(rt.commentaries, entry)
	if len(rt.commentaries) > maxBufferedComments {
		rt.commentaries = append([]CommentaryEntry(nil), rt.commentaries[len(rt.commentaries)-maxBufferedComments:]...)
	}
	return rt.commentarySeq
}

func (s *Service) turnCommentarySeq(rt *runningTurn) int64 {
	if rt == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return rt.commentarySeq
}

func (s *Service) archiveTurnCommentaries(rt *runningTurn, finalAnswer string, answerItemIDs []string) {
	if rt == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rt.preview != nil {
		rt.preview.clear()
	}
	if len(rt.commentaries) == 0 {
		return
	}
	cp := append([]CommentaryEntry(nil), rt.commentaries...)
	// Protocol adapters with tool-bounded commentary (ACP) separate commentaries
	// from the final segment even when their text matches. On panel-linked turns
	// with authoritative answer item IDs (Codex, Claude Code), dedupe strictly by
	// selected trailing item IDs so explicit commentaries with coincidentally
	// identical text stay intact, while non-panel turns keep text-equality dedup.
	if !rt.commentarySeparatedByTools {
		if rt.panelLinked && len(answerItemIDs) > 0 {
			for len(cp) > 0 {
				lastID := cp[len(cp)-1].itemID
				if lastID == "" || !slices.Contains(answerItemIDs, lastID) {
					break
				}
				cp = cp[:len(cp)-1]
			}
		} else if finalAnswer != "" && cp[len(cp)-1].Text == truncateSummary(finalAnswer, maxCommentaryBytes) {
			cp = cp[:len(cp)-1]
		}
	}
	if len(cp) == 0 {
		return
	}
	if _, exists := s.turnCommentaries[rt.turnID]; !exists {
		s.turnCommentaryOrder = append(s.turnCommentaryOrder, rt.turnID)
		if len(s.turnCommentaryOrder) > 64 {
			evict := s.turnCommentaryOrder[0]
			s.turnCommentaryOrder = s.turnCommentaryOrder[1:]
			delete(s.turnCommentaries, evict)
		}
	}
	s.turnCommentaries[rt.turnID] = cp
}

func (s *Service) selectCommentaries(turnID string, afterSeq int64, hasAfterSeq bool, defaultTail int) ([]CommentaryEntry, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var src []CommentaryEntry
	if rt, ok := s.activeTurns[turnID]; ok {
		src = rt.commentaries
	} else {
		src = s.turnCommentaries[turnID]
	}
	if len(src) == 0 {
		return nil, 0
	}
	latest := src[len(src)-1].Seq
	if hasAfterSeq || afterSeq > 0 {
		var out []CommentaryEntry
		for _, e := range src {
			if e.Seq > afterSeq {
				out = append(out, e)
			}
		}
		return out, latest
	}
	if defaultTail <= 0 || len(src) <= defaultTail {
		return append([]CommentaryEntry(nil), src...), latest
	}
	return append([]CommentaryEntry(nil), src[len(src)-defaultTail:]...), latest
}
