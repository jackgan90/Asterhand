package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackgan90/Asterhand/internal/model"
)

// MediaGCItem describes a durable, idempotent physical cleanup task enqueued
// inside the same SQLite transaction that removes a role's media references.
type MediaGCItem struct {
	ID         int64
	Kind       string // "ref" | "turn" | "object"
	PathKey    string // relative file name under refs/, turns/, or objects/
	ObjectHash string
}

type sqlQueryExec interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type legacyMediaTurn struct {
	convID, turnID, roleID string
}

// RecordMediaRef registers an immutable (role_id, conversation_id, image_id) -> object_hash
// reference in the SQLite media ledger.
func (s *Store) RecordMediaRef(roleID, conversationID, imageID, objectHash string) error {
	if roleID == "" || conversationID == "" || imageID == "" || objectHash == "" {
		return ErrInvalidRoleID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`INSERT INTO chat_media_refs(role_id,conversation_id,image_id,object_hash) VALUES(?,?,?,?)
		 ON CONFLICT(role_id,conversation_id,image_id) DO UPDATE SET object_hash=excluded.object_hash`,
		roleID, conversationID, imageID, objectHash,
	)
	return err
}

// MediaRefCount returns the number of active ledger references to objectHash plus
// whether objectHash is conservatively retained from a legacy upgrade.
func (s *Store) MediaRefCount(objectHash string) (int, bool, error) {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM chat_media_refs WHERE object_hash=?`, objectHash).Scan(&count); err != nil {
		return 0, false, err
	}
	var retained int
	err := s.db.QueryRow(`SELECT 1 FROM chat_media_retained WHERE object_hash=?`, objectHash).Scan(&retained)
	if errors.Is(err, sql.ErrNoRows) {
		return count, false, nil
	}
	return count, err == nil && retained == 1, err
}

// ListMediaGC returns pending durable physical media cleanup tasks.
func (s *Store) ListMediaGC(limit int) ([]MediaGCItem, error) {
	if limit <= 0 {
		limit = 256
	}
	rows, err := s.db.Query(`SELECT id,kind,path_key,object_hash FROM chat_media_gc ORDER BY id ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MediaGCItem
	for rows.Next() {
		var item MediaGCItem
		if err := rows.Scan(&item.ID, &item.Kind, &item.PathKey, &item.ObjectHash); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// CompleteMediaGC removes a completed cleanup task from chat_media_gc.
func (s *Store) CompleteMediaGC(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM chat_media_gc WHERE id=?`, id)
	return err
}

// ReconcileLegacyMediaLedger inspects conversations/images/{refs,turns,objects}
// and backfills chat_media_refs for legacy conversations while conservatively
// marking any unattributed legacy objects in chat_media_retained so deleting a
// new role can never unlink a shared-hash legacy image.
func (s *Store) ReconcileLegacyMediaLedger(imagesRoot string) error {
	if imagesRoot == "" {
		return nil
	}
	if _, err := os.Stat(imagesRoot); os.IsNotExist(err) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := reconcileLegacyMediaLedger(context.Background(), tx, imagesRoot); err != nil {
		return err
	}
	return tx.Commit()
}

func reconcileLegacyMediaLedger(ctx context.Context, q sqlQueryExec, imagesRoot string) error {
	convRoles, err := loadLegacyConversationRoles(ctx, q)
	if err != nil {
		return err
	}
	turns, err := collectLegacyMediaTurns(ctx, q, convRoles)
	if err != nil {
		return err
	}
	attributedHashes, err := backfillLegacyTurnMediaRefs(ctx, q, imagesRoot, turns)
	if err != nil {
		return err
	}
	return retainUnattributedLegacyObjects(ctx, q, imagesRoot, attributedHashes)
}

func loadLegacyConversationRoles(ctx context.Context, q sqlQueryExec) (map[string]string, error) {
	convRoles := map[string]string{}
	rows, err := q.QueryContext(ctx, `SELECT id,body FROM records WHERE kind=?`, BucketChatConversation)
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
		roleID := "default"
		var doc persistedConversationRecord
		if json.Unmarshal(body, &doc) == nil {
			if r := doc.roleID(); r != "" {
				roleID = r
			}
		}
		convRoles[id] = roleID
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return convRoles, rows.Err()
}

func collectLegacyMediaTurns(ctx context.Context, q sqlQueryExec, convRoles map[string]string) ([]legacyMediaTurn, error) {
	var turns []legacyMediaTurn
	rows, err := q.QueryContext(ctx, `SELECT id,body FROM records WHERE kind=?`, BucketChatTurn)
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
		var doc persistedTurnRecord
		if json.Unmarshal(body, &doc) != nil {
			continue
		}
		convID := doc.Turn.Conversation
		turnID := doc.resolvedTurnID(id)
		if convID == "" || turnID == "" {
			continue
		}
		roleID := doc.Target.Role
		if roleID == "" {
			roleID = convRoles[convID]
		}
		if roleID == "" {
			roleID = "default"
		}
		turns = append(turns, legacyMediaTurn{convID: convID, turnID: turnID, roleID: roleID})
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return turns, rows.Err()
}

func backfillLegacyTurnMediaRefs(ctx context.Context, q sqlQueryExec, imagesRoot string, turns []legacyMediaTurn) (map[string]bool, error) {
	attributedHashes := map[string]bool{}
	refsDir := filepath.Join(imagesRoot, "refs")
	turnsDir := filepath.Join(imagesRoot, "turns")

	for _, tk := range turns {
		manifestPath := filepath.Join(turnsDir, model.ConversationMediaRefKey(tk.convID, tk.turnID))
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			continue
		}
		var imgs []struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &imgs) != nil {
			continue
		}
		for _, img := range imgs {
			if img.ID == "" {
				continue
			}
			refPath := filepath.Join(refsDir, model.ConversationMediaRefKey(tk.convID, img.ID))
			refRaw, err := os.ReadFile(refPath)
			if err != nil {
				continue
			}
			var storedRef struct {
				Hash string `json:"Hash"`
			}
			if json.Unmarshal(refRaw, &storedRef) != nil || storedRef.Hash == "" {
				continue
			}
			if _, err := q.ExecContext(ctx,
				`INSERT OR IGNORE INTO chat_media_refs(role_id,conversation_id,image_id,object_hash) VALUES(?,?,?,?)`,
				tk.roleID, tk.convID, img.ID, storedRef.Hash,
			); err != nil {
				return nil, err
			}
			attributedHashes[storedRef.Hash] = true
		}
	}
	return attributedHashes, nil
}

// retainUnattributedLegacyObjects marks any objects/<hash> not attributed via
// turn manifests (for example, remote_* imported assistant snapshots or orphan
// legacy objects) as conservatively retained so deleting a new role can never
// unlink a legacy shared-hash object.
func retainUnattributedLegacyObjects(ctx context.Context, q sqlQueryExec, imagesRoot string, attributedHashes map[string]bool) error {
	objectsDir := filepath.Join(imagesRoot, "objects")
	entries, rerr := os.ReadDir(objectsDir)
	if rerr != nil {
		return nil
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		hash := strings.TrimSpace(ent.Name())
		if hash == "" || attributedHashes[hash] {
			continue
		}
		var existing int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_media_refs WHERE object_hash=?`, hash).Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			continue
		}
		if _, err := q.ExecContext(ctx, `INSERT OR IGNORE INTO chat_media_retained(object_hash) VALUES(?)`, hash); err != nil {
			return err
		}
	}
	return nil
}
