package workers

import "encoding/json"

func (s *Store) AppendLog(turnID string, entry LogEntry) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return 0, ErrStoreClosed
	}
	return s.appendLogWithCapLocked(turnID, entry)
}

func (s *Store) ReadLogs(turnID string, afterSeq int64, limit int) ([]LogEntry, bool, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, ErrStoreClosed
	}
	rows, err := s.db.Query(
		"SELECT body FROM turn_logs WHERE turn_id=? AND seq>? ORDER BY seq ASC LIMIT ?",
		turnID, afterSeq, limit+1,
	)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []LogEntry{}
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, false, err
		}
		var e LogEntry
		if err := json.Unmarshal(b, &e); err != nil {
			return nil, false, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := false
	if len(out) > limit {
		hasMore = true
		out = out[:limit]
	}
	return out, hasMore, nil
}

func (s *Store) ReadLogsTail(turnID string, limit int) ([]LogEntry, bool, error) {
	return s.ReadLogsTailBefore(turnID, 0, limit)
}

func (s *Store) ReadLogsTailBefore(turnID string, beforeSeq int64, limit int) ([]LogEntry, bool, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, ErrStoreClosed
	}
	query := "SELECT body FROM turn_logs WHERE turn_id=?"
	args := []any{turnID}
	if beforeSeq > 0 {
		query += " AND seq<?"
		args = append(args, beforeSeq)
	}
	query += " ORDER BY seq DESC LIMIT ?"
	args = append(args, limit+1)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []LogEntry{}
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, false, err
		}
		var e LogEntry
		if err := json.Unmarshal(b, &e); err != nil {
			return nil, false, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := false
	if len(out) > limit {
		hasMore = true
		out = out[:limit]
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, hasMore, nil
}
