package workers

import (
	"database/sql"
	"errors"
	"time"
)

func (s *Store) SaveResultText(turnID, text string, now time.Time) (int, bool, error) {
	truncated := false
	raw := []byte(text)
	if len(raw) > MaxResultBytes {
		raw = raw[:clampUTF8Bytes(raw, MaxResultBytes)]
		truncated = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return 0, false, ErrStoreClosed
	}
	if err := s.saveResultWithCapLocked(turnID, raw, now); err != nil {
		return 0, truncated, err
	}
	return len(raw), truncated, nil
}

// HasResultText checks only the turn_results metadata row without touching
// turn_result_chunks or inline payload bytes.
func (s *Store) HasResultText(turnID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return false, ErrStoreClosed
	}
	var exists int
	err := s.db.QueryRow("SELECT 1 FROM turn_results WHERE turn_id=?", turnID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) ReadResultText(turnID string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return "", false, ErrStoreClosed
	}
	var (
		total int
		b     []byte
	)
	err := s.db.QueryRow("SELECT byte_len, body FROM turn_results WHERE turn_id=?", turnID).Scan(&total, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if len(b) > 0 || total <= 0 {
		return string(b), true, nil
	}
	rows, err := s.db.Query(
		"SELECT body FROM turn_result_chunks WHERE turn_id=? ORDER BY chunk_idx ASC",
		turnID,
	)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	out := make([]byte, 0, total)
	for rows.Next() {
		var chunk []byte
		if err := rows.Scan(&chunk); err != nil {
			return "", false, err
		}
		out = append(out, chunk...)
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	return string(out), true, nil
}

// ReadResultRange reads up to maxBytes raw bytes starting at byte offset from
// turn_result_chunks (with inline fallback for legacy turn_results rows) so
// both SQLite page I/O and Go allocations scale with maxBytes rather than the
// full stored result size.
func (s *Store) ReadResultRange(turnID string, offset, maxBytes int) (string, int, bool, error) {
	if offset < 0 {
		offset = 0
	}
	if maxBytes < 0 {
		maxBytes = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return "", 0, false, ErrStoreClosed
	}
	var (
		total     int
		inlineLen int
	)
	err := s.db.QueryRow(
		"SELECT byte_len, LENGTH(body) FROM turn_results WHERE turn_id=?",
		turnID,
	).Scan(&total, &inlineLen)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	if total <= 0 || offset >= total || maxBytes == 0 {
		return "", total, true, nil
	}
	if inlineLen > 0 {
		var b []byte
		if err := s.db.QueryRow(
			"SELECT SUBSTR(CAST(body AS BLOB), ?, ?) FROM turn_results WHERE turn_id=?",
			offset+1, maxBytes, turnID,
		).Scan(&b); err != nil {
			return "", 0, false, err
		}
		return string(b), total, true, nil
	}

	rem := total - offset
	want := maxBytes
	if want > rem {
		want = rem
	}
	end := offset + want
	firstChunk := offset / resultChunkBytes
	lastChunk := (end - 1) / resultChunkBytes
	rows, err := s.db.Query(
		`SELECT chunk_idx, body FROM turn_result_chunks
		 WHERE turn_id=? AND chunk_idx>=? AND chunk_idx<=?
		 ORDER BY chunk_idx ASC`,
		turnID, firstChunk, lastChunk,
	)
	if err != nil {
		return "", 0, false, err
	}
	defer rows.Close()

	out := make([]byte, 0, want)
	for rows.Next() {
		var (
			chunkIdx int
			chunk    []byte
		)
		if err := rows.Scan(&chunkIdx, &chunk); err != nil {
			return "", 0, false, err
		}
		chunkStart := chunkIdx * resultChunkBytes
		lo := 0
		if offset > chunkStart {
			lo = offset - chunkStart
		}
		hi := len(chunk)
		if end-chunkStart < hi {
			hi = end - chunkStart
		}
		if lo < hi && lo < len(chunk) {
			out = append(out, chunk[lo:hi]...)
		}
	}
	if err := rows.Err(); err != nil {
		return "", 0, false, err
	}
	return string(out), total, true, nil
}
