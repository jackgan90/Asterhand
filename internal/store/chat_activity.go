package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type ChatActivity struct {
	ID            string
	Seq           int64
	At            time.Time
	Kind, Preview string
	Unread        bool
}

type ChatEvent struct {
	Kind, Preview string
	Local, Peer   bool
}

// Readers use the same representation as the immutable chat-peer-owner
// record. A replacement pairing on the same device cannot inherit a cursor.
func chatReader(source string) []byte {
	reader, _ := json.Marshal(source)
	return reader
}

// Only two readers can see a conversation: its host and, for a shared chat,
// the originating pairing. An outgoing message updates the directory without
// hiding or re-announcing earlier unread messages to the sender.
func noteChatActivity(db execer, conversation string, a ChatEvent) error {
	_, err := db.Exec(`INSERT INTO chat_activity(conversation,seq,at,kind,preview)
		VALUES(?,1,?,?,?)
		ON CONFLICT(conversation) DO UPDATE SET seq=seq+1, at=excluded.at, kind=excluded.kind, preview=excluded.preview`,
		conversation, time.Now().UTC().UnixNano(), a.Kind, a.Preview)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO chat_notice(conversation,reader,seq,at,kind)
		SELECT conversation,reader,seq,at,kind FROM chat_activity CROSS JOIN (
			SELECT ? AS reader WHERE ? UNION ALL
			SELECT body FROM records WHERE ? AND kind='chat-peer-owner' AND id=?
		) WHERE conversation=?
		ON CONFLICT(conversation,reader) DO UPDATE SET seq=excluded.seq,at=excluded.at,kind=excluded.kind`,
		chatReader(""), a.Local, a.Peer, conversation, conversation)
	return err
}

// SaveChatTurn commits the transition and the associated notifications as a
// unit. A later reconciliation cannot republish a committed transition.
func (s *Store) SaveChatTurn(operation, conversation string, turn any, events []ChatEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := put(tx, "chat-turn", operation, turn); err != nil {
		return err
	}
	for _, event := range events {
		if err := noteChatActivity(tx, conversation, event); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ChatActivities joins the list projection in one read. nil requests the
// desktop catalog. The page API only loads the requested IDs.
func (s *Store) ChatActivities(source string, ids []string) (map[string]ChatActivity, error) {
	result := make(map[string]ChatActivity)
	query := `SELECT a.conversation,a.seq,a.at,a.kind,a.preview,coalesce(n.seq>n.read_seq,0)
		FROM chat_activity a LEFT JOIN chat_notice n ON n.conversation=a.conversation AND n.reader=?`
	args := []any{chatReader(source)}
	if ids != nil {
		if len(ids) == 0 {
			return result, nil
		}
		query += " WHERE a.conversation IN (?" + strings.Repeat(",?", len(ids)-1) + ")"
		for _, id := range ids {
			args = append(args, id)
		}
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item ChatActivity
		var at int64
		if err := rows.Scan(&item.ID, &item.Seq, &at, &item.Kind, &item.Preview, &item.Unread); err != nil {
			return nil, err
		}
		item.At = time.Unix(0, at).UTC()
		result[item.ID] = item
	}
	return result, rows.Err()
}

// ChatInbox polls only unread rows and returns one navigation hint. It reads
// neither message bodies nor another reader's position.
func (s *Store) ChatInbox(source string) (int, ChatActivity, error) {
	const query = `SELECT (SELECT count(*) FROM chat_notice WHERE reader=?1 AND seq>read_seq), conversation,seq,at,kind
		FROM chat_notice WHERE reader=?1 AND seq>read_seq ORDER BY at DESC,conversation LIMIT 1`
	var count int
	var latest ChatActivity
	var at int64
	err := s.db.QueryRow(query, chatReader(source)).Scan(
		&count, &latest.ID, &latest.Seq, &at, &latest.Kind)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ChatActivity{}, nil
	}
	latest.At = time.Unix(0, at).UTC()
	return count, latest, err
}

// Never acknowledge a later sequence, even if a reply arrives between
// rendering the original page and receipt of the user's acknowledgement.
func (s *Store) MarkChatRead(source, conversation string, seq int64) error {
	query := `INSERT INTO chat_notice(conversation,reader,seq,at,kind,read_seq)
		SELECT conversation,?1,0,0,'',?2 FROM chat_activity WHERE conversation=?3 AND seq>=?2`
	if source != "" {
		query += ` AND EXISTS (SELECT 1 FROM records WHERE kind='chat-peer-owner' AND id=?3 AND body=?1)`
	}
	query += ` ON CONFLICT(conversation,reader) DO UPDATE SET read_seq=max(read_seq,excluded.read_seq)`
	res, err := s.db.Exec(query, chatReader(source), seq, conversation)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
