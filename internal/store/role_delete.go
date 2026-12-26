package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/jackgan90/Asterhand/internal/model"
)

type persistedRoleTarget struct {
	Role string `json:"role_id"`
}

// persistedConversationRecord is the minimal JSON projection of a
// BucketChatConversation record needed by store-level role purge and legacy
// media ledger reconciliation without importing internal/conversation.
type persistedConversationRecord struct {
	Conversation struct {
		Target persistedRoleTarget `json:"target"`
	} `json:"conversation"`
	Target persistedRoleTarget `json:"target"`
}

func (r persistedConversationRecord) roleID() string {
	if r.Conversation.Target.Role != "" {
		return r.Conversation.Target.Role
	}
	return r.Target.Role
}

// persistedTurnRecord is the minimal JSON projection of a BucketChatTurn record
// used to match role ownership and resolve turn manifest media keys.
type persistedTurnRecord struct {
	RuntimeRequest string              `json:"runtime_request"`
	Target         persistedRoleTarget `json:"target"`
	Turn           struct {
		ID           string `json:"id"`
		Operation    string `json:"operation_id"`
		Conversation string `json:"conversation_id"`
	} `json:"turn"`
}

func (r persistedTurnRecord) resolvedTurnID(recordID string) string {
	if r.RuntimeRequest != "" {
		return r.RuntimeRequest
	}
	if r.Turn.ID != "" {
		return r.Turn.ID
	}
	if r.Turn.Operation != "" {
		return r.Turn.Operation
	}
	return recordID
}

// persistedIntentRecord is the minimal JSON projection of a BucketChatIntent
// record used to remove pending/rejected queue intents during role purge.
type persistedIntentRecord struct {
	RoleID string `json:"role_id"`
	Turn   struct {
		Conversation string `json:"conversation_id"`
	} `json:"turn"`
}

type roleTurnPair struct {
	convID, turnID string
}

type roleMediaRef struct {
	convID, imgID, hash string
}

// PurgeRoleDataTx atomically removes all host-owned database records belonging
// to roleID in a single SQLite transaction, deletes its chat_media_refs rows,
// and enqueues corresponding refs/, turns/, and zero-ref (non-retained) objects
// into chat_media_gc so post-commit physical deletion is idempotent and crash-safe.
//
// All steps operate directly on the open *sql.Tx so SetMaxOpenConns(1) can
// never deadlock on a nested Store method call.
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

	convIDs, err := collectRoleConversationsTx(tx, roleID)
	if err != nil {
		return err
	}
	if err := writeRemoteRoleTombstonesTx(tx, roleID, convIDs); err != nil {
		return err
	}
	turnPairs, err := purgeRoleConversationsTx(tx, roleID, convIDs)
	if err != nil {
		return err
	}
	if err := purgeRoleMediaRefsAndQueueGCTx(tx, roleID, turnPairs); err != nil {
		return err
	}
	if err := persistRoleDeleteStateTx(tx, roleID, deleteStateRecord); err != nil {
		return err
	}
	return tx.Commit()
}

func collectRoleConversationsTx(tx *sql.Tx, roleID string) (map[string]bool, error) {
	convIDs := map[string]bool{}
	rows, err := tx.Query(`SELECT id,body FROM records WHERE kind=?`, BucketChatConversation)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var body []byte
		if err := rows.Scan(&id, &body); err != nil {
			rows.Close()
			return nil, err
		}
		var doc persistedConversationRecord
		if json.Unmarshal(body, &doc) == nil && doc.roleID() == roleID {
			convIDs[id] = true
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return convIDs, rows.Err()
}

// writeRemoteRoleTombstonesTx preserves a minimal content-free tombstone bound
// to each peer-owned conversation's exact pairing source before peer ownership
// rows are removed, so offline peers receive a terminal reply instead of
// retrying forever after the target role is permanently deleted.
func writeRemoteRoleTombstonesTx(tx *sql.Tx, roleID string, convIDs map[string]bool) error {
	for _, convID := range slices.Sorted(maps.Keys(convIDs)) {
		var ownerBody []byte
		err := tx.QueryRow(`SELECT body FROM records WHERE kind=? AND id=?`, BucketChatPeerOwner, convID).Scan(&ownerBody)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		var ownerSource string
		if json.Unmarshal(ownerBody, &ownerSource) != nil || ownerSource == "" {
			continue
		}
		tomb, err := json.Marshal(struct {
			Source string `json:"source"`
			RoleID string `json:"role_id"`
		}{Source: ownerSource, RoleID: roleID})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(
			`INSERT INTO records(kind,id,body) VALUES(?,?,?) ON CONFLICT(kind,id) DO UPDATE SET body=excluded.body`,
			BucketChatPeerDeleted, convID, tomb,
		); err != nil {
			return err
		}
	}
	return nil
}

func purgeRoleConversationsTx(tx *sql.Tx, roleID string, convIDs map[string]bool) ([]roleTurnPair, error) {
	turnPairs, err := purgeRoleTurnsTx(tx, roleID, convIDs)
	if err != nil {
		return nil, err
	}
	if err := purgeRoleIntentsTx(tx, roleID, convIDs); err != nil {
		return nil, err
	}
	for _, convID := range slices.Sorted(maps.Keys(convIDs)) {
		for _, kind := range []string{BucketChatConversation, BucketChatPeerOwner, BucketChatDelegation} {
			if _, err := tx.Exec(`DELETE FROM records WHERE kind=? AND id=?`, kind, convID); err != nil {
				return nil, err
			}
		}
		for _, q := range []string{
			`DELETE FROM chat_results WHERE conversation=?`,
			`DELETE FROM chat_activity WHERE conversation=?`,
			`DELETE FROM chat_notice WHERE conversation=?`,
		} {
			if _, err := tx.Exec(q, convID); err != nil {
				return nil, err
			}
		}
	}
	if _, err := tx.Exec(`DELETE FROM chat_activity WHERE role_id=?`, roleID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM chat_notice WHERE role_id=?`, roleID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM records WHERE kind=? AND id=?`, BucketRoleSync, roleID); err != nil {
		return nil, err
	}
	return turnPairs, nil
}

func purgeRoleTurnsTx(tx *sql.Tx, roleID string, convIDs map[string]bool) ([]roleTurnPair, error) {
	rows, err := tx.Query(`SELECT id,body FROM records WHERE kind=?`, BucketChatTurn)
	if err != nil {
		return nil, err
	}
	var delIDs []string
	var turnPairs []roleTurnPair
	for rows.Next() {
		var id string
		var body []byte
		if err := rows.Scan(&id, &body); err != nil {
			rows.Close()
			return nil, err
		}
		var doc persistedTurnRecord
		if json.Unmarshal(body, &doc) != nil {
			continue
		}
		convID := doc.Turn.Conversation
		if doc.Target.Role == roleID || convIDs[convID] {
			delIDs = append(delIDs, id)
			turnID := doc.resolvedTurnID(id)
			if convID != "" && turnID != "" {
				turnPairs = append(turnPairs, roleTurnPair{convID: convID, turnID: turnID})
			}
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range delIDs {
		if _, err := tx.Exec(`DELETE FROM records WHERE kind=? AND id=?`, BucketChatTurn, id); err != nil {
			return nil, err
		}
	}
	return turnPairs, nil
}

func purgeRoleIntentsTx(tx *sql.Tx, roleID string, convIDs map[string]bool) error {
	rows, err := tx.Query(`SELECT id,body FROM records WHERE kind=?`, BucketChatIntent)
	if err != nil {
		return err
	}
	var delIDs []string
	for rows.Next() {
		var id string
		var body []byte
		if err := rows.Scan(&id, &body); err != nil {
			rows.Close()
			return err
		}
		var doc persistedIntentRecord
		if json.Unmarshal(body, &doc) != nil {
			continue
		}
		if doc.RoleID == roleID || convIDs[doc.Turn.Conversation] {
			delIDs = append(delIDs, id)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range delIDs {
		if _, err := tx.Exec(`DELETE FROM records WHERE kind=? AND id=?`, BucketChatIntent, id); err != nil {
			return err
		}
	}
	return nil
}

func purgeRoleMediaRefsAndQueueGCTx(tx *sql.Tx, roleID string, turnPairs []roleTurnPair) error {
	for _, tp := range turnPairs {
		manifestKey := model.ConversationMediaRefKey(tp.convID, tp.turnID)
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_media_gc(kind,path_key,object_hash) VALUES('turn',?,'')`, manifestKey); err != nil {
			return err
		}
	}
	rows, err := tx.Query(`SELECT conversation_id,image_id,object_hash FROM chat_media_refs WHERE role_id=?`, roleID)
	if err != nil {
		return err
	}
	var refs []roleMediaRef
	candidateHashes := map[string]bool{}
	for rows.Next() {
		var r roleMediaRef
		if err := rows.Scan(&r.convID, &r.imgID, &r.hash); err != nil {
			rows.Close()
			return err
		}
		refs = append(refs, r)
		if strings.TrimSpace(r.hash) != "" {
			candidateHashes[r.hash] = true
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM chat_media_refs WHERE role_id=?`, roleID); err != nil {
		return err
	}
	for _, r := range refs {
		pathKey := model.ConversationMediaRefKey(r.convID, r.imgID)
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_media_gc(kind,path_key,object_hash) VALUES('ref',?,?)`, pathKey, r.hash); err != nil {
			return err
		}
	}
	return enqueueZeroRefMediaObjectsTx(tx, candidateHashes)
}

func enqueueZeroRefMediaObjectsTx(tx *sql.Tx, candidateHashes map[string]bool) error {
	for _, hash := range slices.Sorted(maps.Keys(candidateHashes)) {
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
	return nil
}

func persistRoleDeleteStateTx(tx *sql.Tx, roleID string, deleteStateRecord any) error {
	if deleteStateRecord == nil {
		return nil
	}
	return put(tx, BucketRoleDelete, roleID, deleteStateRecord)
}
