package workers

import (
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation"
)

// CanReadStoredResult reports whether a turn has a readable stored output body
// in turn_results (either a completed final answer or retained partial output
// on a non-success terminal turn).
func CanReadStoredResult(t Turn) (readable bool, partial bool) {
	return canReadStoredResult(t)
}

func canReadStoredResult(t Turn) (readable bool, partial bool) {
	if t.State == TurnCancelledRevoked {
		return false, false
	}
	if t.State == TurnCompleted && t.AnswerAvailable {
		return true, false
	}
	if IsTurnTerminal(t.State) && !t.AnswerAvailable && t.ResultBytes > 0 {
		return true, true
	}
	return false, false
}

func (s *Service) retainedPartialExpired(t Turn) (bool, error) {
	readable, isPartial := canReadStoredResult(t)
	if !readable || !isPartial {
		return false, nil
	}
	exists, err := s.store.HasResultText(t.ID)
	if err != nil {
		return false, err
	}
	return !exists, nil
}

func (s *Service) readPreviewCapped(t Turn, capBytes int) (string, bool, bool, error) {
	if !t.AnswerAvailable || t.State != TurnCompleted {
		expired, err := s.retainedPartialExpired(t)
		return "", false, expired, err
	}
	chunk, total, ok, err := s.store.ReadResultRange(t.ID, 0, capBytes+utf8.UTFMax)
	if err != nil {
		return "", false, false, err
	}
	if !ok {
		return "", false, t.ResultBytes > 0, nil
	}
	if total <= capBytes {
		return chunk, false, false, nil
	}
	return chunk[:clampUTF8String(chunk, capBytes)], true, false, nil
}

func (s *Service) readPreview(t Turn) (string, bool, bool, error) {
	return s.readPreviewCapped(t, 24<<10)
}

func (s *Service) readCompletedResultPreview(t Turn, capBytes int) (string, int, bool, error) {
	if !t.AnswerAvailable || t.State != TurnCompleted {
		expired, err := s.retainedPartialExpired(t)
		return "", 0, expired, err
	}
	chunk, total, ok, err := s.store.ReadResultRange(t.ID, 0, capBytes+utf8.UTFMax)
	if err != nil {
		return "", 0, false, err
	}
	if !ok {
		return "", 0, t.ResultBytes > 0, nil
	}
	return chunk, total, false, nil
}

func (s *Service) ReadResult(turnID, expectedWorkspaceID string, offset, maxBytes int) (ResultPage, error) {
	t, err := s.GetTurn(turnID, expectedWorkspaceID)
	if err != nil {
		return ResultPage{}, err
	}
	if maxBytes <= 0 || maxBytes > 32<<10 {
		maxBytes = 24 << 10
	}
	if offset < 0 {
		return ResultPage{}, automation.Fail("invalid_cursor", "Negative result offset")
	}
	readable, isPartial := canReadStoredResult(t)
	page := ResultPage{
		TurnID:          t.ID,
		WorkerID:        t.WorkerID,
		State:           t.State,
		AnswerAvailable: t.AnswerAvailable,
		AnswerSource:    t.AnswerSource,
		Partial:         isPartial,
		PartialOutput:   t.PartialOutput,
		Offset:          offset,
		TotalBytes:      t.ResultBytes,
		ResultTruncated: t.ResultTruncated,
	}
	if !readable {
		page.Complete = true
		return page, nil
	}
	chunk, total, ok, err := s.store.ReadResultRange(t.ID, offset, maxBytes+utf8.UTFMax)
	if err != nil {
		return ResultPage{}, err
	}
	if !ok {
		page.Expired = t.ResultBytes > 0
		page.Complete = true
		return page, nil
	}
	if err := fillResultPageFromRange(&page, chunk, offset, maxBytes, total); err != nil {
		return ResultPage{}, err
	}
	return page, nil
}

func (s *Service) ReadLogs(turnID, expectedWorkspaceID string, afterSeq int64, limit int) (Turn, []LogEntry, bool, error) {
	t, err := s.GetTurn(turnID, expectedWorkspaceID)
	if err != nil {
		return Turn{}, nil, false, err
	}
	entries, hasMore, err := s.store.ReadLogs(t.ID, afterSeq, limit)
	return t, entries, hasMore, err
}

func (s *Service) ReadLogsTail(turnID, expectedWorkspaceID string, limit int) (Turn, []LogEntry, bool, error) {
	t, err := s.GetTurn(turnID, expectedWorkspaceID)
	if err != nil {
		return Turn{}, nil, false, err
	}
	entries, hasMore, err := s.store.ReadLogsTail(t.ID, limit)
	return t, entries, hasMore, err
}

// ReadLogsBefore returns up to limit log entries with seq < beforeSeq (or the
// newest tail window when beforeSeq <= 0), ordered oldest-to-newest.
func (s *Service) ReadLogsBefore(turnID, expectedWorkspaceID string, beforeSeq int64, limit int) (Turn, []LogEntry, bool, error) {
	t, err := s.GetTurn(turnID, expectedWorkspaceID)
	if err != nil {
		return Turn{}, nil, false, err
	}
	entries, hasMore, err := s.store.ReadLogsTailBefore(t.ID, beforeSeq, limit)
	return t, entries, hasMore, err
}
