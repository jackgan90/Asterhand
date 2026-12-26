package store

import "encoding/json"

func (s *Store) AddPeerReply(conversation, id string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec("INSERT OR IGNORE INTO records(kind,id,body) SELECT ?,?,? WHERE NOT EXISTS(SELECT 1 FROM chat_results WHERE conversation=? AND id=?)", BucketChatReply, id, body, conversation, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return ErrConflict
	}
	return err
}

type PeerResult struct {
	ID, Digest string
	Value      any
}

// CommitPeerReply advances the cursor only if all messages have been written.
// A nil next bookmark closes the stream. A concurrently removed bookmark
// (unpair, cleanup) must never be recreated by a late response.
func (s *Store) CommitPeerReply(conversation, roleID, id string, next any, results []PeerResult) (bool, error) {
	if len(results) > 0 && roleID == "" {
		return false, ErrInvalidRoleID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRow("SELECT 1 FROM records WHERE kind=? AND id=?", BucketChatReply, id).Scan(&exists); err != nil {
		return false, err
	}
	added := false
	for _, item := range results {
		body, err := json.Marshal(item.Value)
		if err != nil {
			return false, err
		}
		ok, err := insertChatResult(tx, conversation, roleID, item.ID, item.Digest, body)
		if err != nil {
			return false, err
		}
		added = added || ok
	}
	if next == nil {
		_, err = tx.Exec("DELETE FROM records WHERE kind=? AND id=?", BucketChatReply, id)
	} else {
		err = put(tx, BucketChatReply, id, next)
	}
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return added, nil
}

// ConversationIDsForPeer builds the filter for a single listing. Pair ownership
// is immutable, including on re-pairing with the same device.
func (s *Store) ConversationIDsForPeer(source string) (map[string]bool, error) {
	body, err := json.Marshal(source)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query("SELECT id FROM records WHERE kind=? AND body=?", BucketChatPeerOwner, body)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owned := make(map[string]bool)
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		owned[id] = true
	}
	return owned, rows.Err()
}

func (s *Store) RemovePeerReply(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec("DELETE FROM records WHERE kind=? AND id=?", BucketChatReply, id)
	return err
}
