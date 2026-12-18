package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackgan90/Asterhand/internal/model"
)

// PurgeRoleDataTx atomically removes all host-owned database records belonging
// to roleID in a single SQLite transaction, deletes its chat_media_refs rows,
// and enqueues corresponding refs/, turns/, and zero-ref (non-retained) objects
// into chat_media_gc so post-commit physical deletion is idempotent and crash-safe.
func (s *Store) PurgeRoleDataTx(roleID string, deleteStateRecord any) error {
	if roleID == "" || roleID == "default" {
		return ErrInvalidRoleID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. Identify all conversations owned by roleID.
	convIDs := map[string]bool{}
	rows, err := tx.Query(`SELECT id,body FROM records WHERE kind='chat-conversation'`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var body []byte
		if err := rows.Scan(&id, &body); err != nil {
			rows.Close()
			return err
		}
		var doc struct {
			Conversation struct {
				Target struct {
					Role string `json:"role_id"`
				} `json:"target"`
			} `json:"conversation"`
			Target struct {
				Role string `json:"role_id"`
			} `json:"target"`
		}
		if json.Unmarshal(body, &doc) == nil {
			r := doc.Conversation.Target.Role
			if r == "" {
				r = doc.Target.Role
			}
			if r == roleID {
				convIDs[id] = true
			}
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}

	// 2. Delete role-owned turns and intents, capturing (convID, turnID) pairs
	// so turns/<model.Hash([2]string{conv, turn})> manifests are queued for GC.
	type turnPair struct {
		convID, turnID string
	}
	var turnPairs []turnPair
	for _, kind := range []string{"chat-turn", "chat-intent"} {
		krows, err := tx.Query(`SELECT id,body FROM records WHERE kind=?`, kind)
		if err != nil {
			return err
		}
		var delIDs []string
		for krows.Next() {
			var id string
			var body []byte
			if err := krows.Scan(&id, &body); err != nil {
				krows.Close()
				return err
			}
			var convID, turnID, rID string
			if kind == "chat-turn" {
				var doc struct {
					RuntimeRequest string `json:"runtime_request"`
					Target         struct {
						Role string `json:"role_id"`
					} `json:"target"`
					Turn struct {
						ID           string `json:"id"`
						Operation    string `json:"operation_id"`
						Conversation string `json:"conversation_id"`
					} `json:"turn"`
				}
				if json.Unmarshal(body, &doc) == nil {
					convID = doc.Turn.Conversation
					turnID = doc.RuntimeRequest
					if turnID == "" {
						turnID = doc.Turn.ID
					}
					if turnID == "" {
						turnID = doc.Turn.Operation
					}
					if turnID == "" {
						turnID = id
					}
					rID = doc.Target.Role
				}
			} else {
				var doc struct {
					RoleID string `json:"role_id"`
					Turn   struct {
						Conversation string `json:"conversation_id"`
					} `json:"turn"`
				}
				if json.Unmarshal(body, &doc) == nil {
					convID = doc.Turn.Conversation
					rID = doc.RoleID
				}
			}
			if rID == roleID || convIDs[convID] {
				delIDs = append(delIDs, id)
				if kind == "chat-turn" && convID != "" && turnID != "" {
					turnPairs = append(turnPairs, turnPair{convID: convID, turnID: turnID})
				}
			}
		}
		if err := krows.Close(); err != nil {
			return err
		}
		for _, id := range delIDs {
			if _, err := tx.Exec(`DELETE FROM records WHERE kind=? AND id=?`, kind, id); err != nil {
				return err
			}
		}
	}

	// 3. Delete conversations, peer-owners, chat-delegation, chat_results, chat_activity, chat_notice.
	//    For peer-owned conversations, preserve a minimal content-free tombstone
	//    bound to the exact pairing source so offline peers receive a terminal reply
	//    instead of retrying forever after the target role is permanently deleted.
	for convID := range convIDs {
		var ownerBody []byte
		if err := tx.QueryRow(`SELECT body FROM records WHERE kind='chat-peer-owner' AND id=?`, convID).Scan(&ownerBody); err == nil {
			var ownerSource string
			if json.Unmarshal(ownerBody, &ownerSource) == nil && ownerSource != "" {
				tomb, mErr := json.Marshal(struct {
					Source string `json:"source"`
					RoleID string `json:"role_id"`
				}{Source: ownerSource, RoleID: roleID})
				if mErr != nil {
					return mErr
				}
				if _, err := tx.Exec(`INSERT INTO records(kind,id,body) VALUES('chat-peer-deleted',?,?) ON CONFLICT(kind,id) DO UPDATE SET body=excluded.body`, convID, tomb); err != nil {
					return err
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		for _, q := range []string{
			`DELETE FROM records WHERE kind='chat-conversation' AND id=?`,
			`DELETE FROM records WHERE kind='chat-peer-owner' AND id=?`,
			`DELETE FROM records WHERE kind='chat-delegation' AND id=?`,
			`DELETE FROM chat_results WHERE conversation=?`,
			`DELETE FROM chat_activity WHERE conversation=?`,
			`DELETE FROM chat_notice WHERE conversation=?`,
		} {
			if _, err := tx.Exec(q, convID); err != nil {
				return err
			}
		}
	}
	for _, tp := range turnPairs {
		manifestKey := model.Hash([2]string{tp.convID, tp.turnID})
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_media_gc(kind,path_key,object_hash) VALUES('turn',?,'')`, manifestKey); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM chat_activity WHERE role_id=?`, roleID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM chat_notice WHERE role_id=?`, roleID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM records WHERE kind='role-sync' AND id=?`, roleID); err != nil {
		return err
	}

	// 4. Collect media refs owned by roleID, delete them, and enqueue ref + zero-ref object GC.
	mrows, err := tx.Query(`SELECT conversation_id,image_id,object_hash FROM chat_media_refs WHERE role_id=?`, roleID)
	if err != nil {
		return err
	}
	type mref struct {
		convID, imgID, hash string
	}
	var refs []mref
	candidateHashes := map[string]bool{}
	for mrows.Next() {
		var r mref
		if err := mrows.Scan(&r.convID, &r.imgID, &r.hash); err != nil {
			mrows.Close()
			return err
		}
		refs = append(refs, r)
		if strings.TrimSpace(r.hash) != "" {
			candidateHashes[r.hash] = true
		}
	}
	if err := mrows.Close(); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM chat_media_refs WHERE role_id=?`, roleID); err != nil {
		return err
	}
	for _, r := range refs {
		pathKey := model.Hash([2]string{r.convID, r.imgID})
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_media_gc(kind,path_key,object_hash) VALUES('ref',?,?)`, pathKey, r.hash); err != nil {
			return err
		}
	}
	for hash := range candidateHashes {
		var rem int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM chat_media_refs WHERE object_hash=?`, hash).Scan(&rem); err != nil {
			return err
		}
		if rem > 0 {
			continue
		}
		var retained int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM chat_media_retained WHERE object_hash=?`, hash).Scan(&retained); err != nil {
			return err
		}
		if retained > 0 {
			continue
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_media_gc(kind,path_key,object_hash) VALUES('object',?,?)`, hash, hash); err != nil {
			return err
		}
	}

	// 5. Persist updated role-delete state machine inside the same atomic tx.
	if deleteStateRecord != nil {
		if err := put(tx, "role-delete", roleID, deleteStateRecord); err != nil {
			return err
		}
	}
	return tx.Commit()
}
