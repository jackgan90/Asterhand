package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

// InsertChatResult allocates a sequence per conversation. The history cursor
// used by the model is independent of this durable stream.
func (s *Store) InsertChatResult(conversation, roleID, id, digest string, value any) (bool, error) {
	return s.InsertChatResultWithNotice(conversation, roleID, id, digest, value, true, true)
}

// InsertChatResultWithNotice records a durable background result and controls
// whether local/peer unread notices are raised (for example, suppressing a
// duplicate B-side local unread when a same-node delegation mirrors to A).
func (s *Store) InsertChatResultWithNotice(conversation, roleID, id, digest string, value any, notifyLocal, notifyPeer bool) (bool, error) {
	if roleID == "" {
		return false, ErrInvalidRoleID
	}
	body, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	added, err := insertChatResultWithNotice(tx, conversation, roleID, id, digest, body, notifyLocal, notifyPeer)
	if err != nil {
		return false, err
	}
	return added, tx.Commit()
}

type resultDB interface {
	queryer
	execer
}

func insertChatResult(db resultDB, conversation, roleID, id, digest string, body []byte) (bool, error) {
	return insertChatResultWithNotice(db, conversation, roleID, id, digest, body, true, true)
}

func insertChatResultWithNotice(db resultDB, conversation, roleID, id, digest string, body []byte, notifyLocal, notifyPeer bool) (bool, error) {
	if roleID == "" {
		return false, ErrInvalidRoleID
	}
	var previous string
	err := db.QueryRow("SELECT digest FROM chat_results WHERE conversation=? AND id=?", conversation, id).Scan(&previous)
	if err == nil {
		if digest != previous {
			return false, ErrConflict
		}
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	_, err = db.Exec("INSERT INTO chat_results(conversation,seq,id,digest,body) SELECT ?, COALESCE(MAX(seq),0)+1, ?, ?, ? FROM chat_results WHERE conversation=?",
		conversation, id, digest, body, conversation)
	if err != nil {
		return false, err
	}
	// Background results may contain command output and paths. Publish only
	// their arrival, in the same transaction as the message and bookmark.
	err = noteChatActivity(db, conversation, roleID, ChatEvent{Kind: "result", Local: notifyLocal, Peer: notifyPeer})
	return err == nil, err
}

type ChatResultRow struct {
	Sequence int64
	Body     json.RawMessage
}

// RecentChatResults reads the tail independently of result-page size. A
// large earlier message should not displace a newer result in model context.
func (s *Store) RecentChatResults(conversation string, limit int) ([]ChatResultRow, error) {
	return s.chatResultRows("SELECT seq,body FROM (SELECT seq,body FROM chat_results WHERE conversation=? ORDER BY seq DESC LIMIT ?) ORDER BY seq", conversation, limit)
}

func (s *Store) ChatResults(conversation string, after int64, limit int) ([]ChatResultRow, error) {
	return s.chatResultRows("SELECT seq,body FROM chat_results WHERE conversation=? AND seq>? ORDER BY seq LIMIT ?", conversation, after, limit)
}

func (s *Store) chatResultRows(query string, args ...any) ([]ChatResultRow, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatResultRow
	for rows.Next() {
		var item ChatResultRow
		if err = rows.Scan(&item.Sequence, &item.Body); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// Reserve the link before invoking the executor. Completed IDs remain
// reserved by chat_results after their pending rows have been removed.
func (s *Store) AddChatWatch(conversation, id string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec("INSERT OR IGNORE INTO records(kind,id,body) SELECT ?,?,? WHERE NOT EXISTS(SELECT 1 FROM chat_results WHERE conversation=? AND id=?)", BucketChatWatch, id, body, conversation, id)
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err == nil && count != 1 {
		return ErrConflict
	}
	return err
}

func (s *Store) RemoveChatWatch(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec("DELETE FROM records WHERE kind=? AND id=?", BucketChatWatch, id)
	return err
}
