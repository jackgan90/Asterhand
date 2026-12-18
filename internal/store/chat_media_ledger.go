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
	// Build conversation -> role_id map from persisted chat-conversation records.
	convRoles := map[string]string{}
	rows, err := q.QueryContext(ctx, `SELECT id,body FROM records WHERE kind='chat-conversation'`)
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
		roleID := "default"
		if json.Unmarshal(body, &doc) == nil {
			if doc.Conversation.Target.Role != "" {
				roleID = doc.Conversation.Target.Role
			} else if doc.Target.Role != "" {
				roleID = doc.Target.Role
			}
		}
		convRoles[id] = roleID
	}
	if err := rows.Close(); err != nil {
		return err
	}

	// Collect (convID, turnID, roleID) tuples from persisted chat-turn records
	// to match chatmedia's turns/<model.Hash([2]string{conv, turn})> manifests
	// and refs/<model.Hash([2]string{conv, imgID})> records.
	type turnKey struct {
		convID, turnID, roleID string
	}
	var turns []turnKey
	trows, err := q.QueryContext(ctx, `SELECT id,body FROM records WHERE kind='chat-turn'`)
	if err != nil {
		return err
	}
	for trows.Next() {
		var id string
		var body []byte
		if err := trows.Scan(&id, &body); err != nil {
			trows.Close()
			return err
		}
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
		if json.Unmarshal(body, &doc) != nil {
			continue
		}
		turnID := doc.RuntimeRequest
		if turnID == "" {
			turnID = doc.Turn.ID
		}
		if turnID == "" {
			turnID = doc.Turn.Operation
		}
		if turnID == "" {
			turnID = id
		}
		convID := doc.Turn.Conversation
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
		turns = append(turns, turnKey{convID: convID, turnID: turnID, roleID: roleID})
	}
	if err := trows.Close(); err != nil {
		return err
	}

	attributedHashes := map[string]bool{}
	refsDir := filepath.Join(imagesRoot, "refs")
	turnsDir := filepath.Join(imagesRoot, "turns")

	for _, tk := range turns {
		manifestPath := filepath.Join(turnsDir, model.Hash([2]string{tk.convID, tk.turnID}))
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
			refPath := filepath.Join(refsDir, model.Hash([2]string{tk.convID, img.ID}))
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
				return err
			}
			attributedHashes[storedRef.Hash] = true
		}
	}

	// Any existing objects/<hash> not reliably attributed above (for example,
	// remote_* imported assistant snapshots or orphan legacy objects) is marked
	// conservatively retained in chat_media_retained so deleting a new role can
	// never unlink a legacy shared-hash object.
	objectsDir := filepath.Join(imagesRoot, "objects")
	if entries, rerr := os.ReadDir(objectsDir); rerr == nil {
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
	}

	return nil
}
