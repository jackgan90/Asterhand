package workers

import (
	"strings"
	"time"
)

func (s *Service) recordCommentary(rt *runningTurn, text string, now time.Time) int64 {
	txt := truncateSummary(strings.TrimSpace(text), maxCommentaryBytes)
	if txt == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rt.commentarySeq++
	entry := CommentaryEntry{
		Seq:       rt.commentarySeq,
		Timestamp: now,
		Text:      txt,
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

func (s *Service) archiveTurnCommentaries(rt *runningTurn, finalAnswer string) {
	if rt == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(rt.commentaries) == 0 {
		return
	}
	cp := append([]CommentaryEntry(nil), rt.commentaries...)
	if normFinal := truncateSummary(strings.TrimSpace(finalAnswer), maxCommentaryBytes); normFinal != "" && len(cp) > 0 && cp[len(cp)-1].Text == normFinal {
		cp = cp[:len(cp)-1]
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
