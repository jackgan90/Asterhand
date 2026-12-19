package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/operations"
)

// Upgrade all earlier layouts before admitting clients. Existing DBs contain
// conversations and operation receipts in the same tables as retired jobs.
func upgrade(db *sql.DB, dbPath string) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, "ROLLBACK")
		}
	}()
	var v int
	if err = conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v > SchemaVersion {
		return i18n.ErrArgs("err.store.schema_newer", map[string]string{"schema": fmt.Sprint(v), "supported": fmt.Sprint(SchemaVersion)})
	}
	if v < 4 {
		if _, err = conn.ExecContext(ctx, `
        CREATE TABLE IF NOT EXISTS records(kind TEXT NOT NULL, id TEXT NOT NULL, body BLOB NOT NULL, PRIMARY KEY(kind,id));
        CREATE TABLE IF NOT EXISTS chat_results(conversation TEXT NOT NULL, seq INTEGER NOT NULL, id TEXT NOT NULL, digest TEXT NOT NULL, body BLOB NOT NULL, PRIMARY KEY(conversation,seq), UNIQUE(conversation,id));
        CREATE TABLE IF NOT EXISTS operations(identity TEXT PRIMARY KEY, body BLOB NOT NULL, updated INTEGER NOT NULL, terminal INTEGER NOT NULL, reserved INTEGER NOT NULL);
        CREATE INDEX IF NOT EXISTS operations_retention ON operations(terminal,updated);
        DROP TABLE IF EXISTS events;
        DROP TABLE IF EXISTS dedup;
        DELETE FROM records WHERE kind IN (
            'job','outbox','answer-outbox','task-rejection','operation','cancel',
            'peer','peer-info','invite','pair-pending'
        );
        DELETE FROM operations WHERE CASE WHEN json_valid(CAST(body AS TEXT)) THEN
            replace(json_extract(CAST(body AS TEXT),'$.operation'),'.','_') IN (
                'tasks_submit','tasks_answer','tasks_cancel','tasks_reconcile','tasks_resolve',
                'tasks_get','tasks_list','tasks_events'
            ) OR (
                replace(json_extract(CAST(body AS TEXT),'$.operation'),'.','_')='drafts_commit'
                AND replace(json_extract(CAST(body AS TEXT),'$.result.domain_operation'),'.','_') IN ('tasks_submit','tasks_answer')
            )
        END;
    `); err != nil {
			return err
		}
	}
	if v < 5 {
		if err = retireTaskBatches(ctx, conn); err != nil {
			return err
		}
	}
	if v < 6 {
		// Empty on upgrade: simply opening an old chat must not make it unread.
		if _, err = conn.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS chat_activity(
			conversation TEXT PRIMARY KEY, seq INTEGER NOT NULL, at INTEGER NOT NULL,
			kind TEXT NOT NULL, preview TEXT NOT NULL
		);
		CREATE TABLE IF NOT EXISTS chat_notice(
			conversation TEXT NOT NULL, reader BLOB NOT NULL, seq INTEGER NOT NULL,
			at INTEGER NOT NULL, kind TEXT NOT NULL, read_seq INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(conversation,reader)
		);
		CREATE INDEX IF NOT EXISTS chat_unread ON chat_notice(reader,at DESC,conversation) WHERE seq>read_seq;
		PRAGMA user_version=6;`); err != nil {
			return err
		}
	}
	if v < 7 {
		if err = upgradeToV7(ctx, conn, dbPath); err != nil {
			return err
		}
	}
	if v < 8 {
		if err = upgradeToV8(ctx, conn); err != nil {
			return err
		}
	}
	_, err = conn.ExecContext(ctx, "COMMIT")
	committed = err == nil
	return err
}

func tableHasColumn(ctx context.Context, conn *sql.Conn, table, column string) (bool, error) {
	rows, err := conn.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func upgradeToV7(ctx context.Context, conn *sql.Conn, dbPath string) error {
	for _, tbl := range []string{"chat_activity", "chat_notice"} {
		has, err := tableHasColumn(ctx, conn, tbl, "role_id")
		if err != nil {
			return err
		}
		if !has {
			if _, err = conn.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN role_id TEXT NOT NULL DEFAULT ''", tbl)); err != nil {
				return err
			}
		}
		if _, err = conn.ExecContext(ctx, fmt.Sprintf("UPDATE %s SET role_id='default' WHERE role_id=''", tbl)); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, `
		CREATE INDEX IF NOT EXISTS chat_unread_by_role ON chat_notice(reader,role_id,at DESC,conversation) WHERE seq>read_seq;
		CREATE TABLE IF NOT EXISTS chat_media_refs(
			role_id TEXT NOT NULL,
			conversation_id TEXT NOT NULL,
			image_id TEXT NOT NULL,
			object_hash TEXT NOT NULL,
			PRIMARY KEY(role_id,conversation_id,image_id)
		);
		CREATE INDEX IF NOT EXISTS chat_media_refs_by_hash ON chat_media_refs(object_hash);
		CREATE TABLE IF NOT EXISTS chat_media_retained(
			object_hash TEXT PRIMARY KEY
		);
		CREATE TABLE IF NOT EXISTS chat_media_gc(
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			kind TEXT NOT NULL,
			path_key TEXT NOT NULL,
			object_hash TEXT NOT NULL DEFAULT '',
			UNIQUE(kind,path_key)
		);
		DELETE FROM records WHERE kind='peer-info' AND (
			NOT json_valid(CAST(body AS TEXT)) OR json_extract(CAST(body AS TEXT), '$.roles') IS NULL
		);
	`); err != nil {
		return err
	}
	if err := migrateV7Records(ctx, conn); err != nil {
		return err
	}
	if dbPath != "" {
		imagesRoot := filepath.Join(filepath.Dir(dbPath), "conversations", "images")
		if _, statErr := os.Stat(imagesRoot); statErr == nil {
			if err := reconcileLegacyMediaLedger(ctx, conn, imagesRoot); err != nil {
				return err
			}
		}
	}
	_, err := conn.ExecContext(ctx, "PRAGMA user_version=7")
	return err
}

func migrateV7Records(ctx context.Context, conn *sql.Conn) error {
	// 1. Backfill missing role_id -> "default" on chat-conversation, chat-turn, chat-intent, chat-watch.
	for _, kind := range []string{"chat-conversation", "chat-turn", "chat-intent", "chat-watch"} {
		rows, err := conn.QueryContext(ctx, "SELECT id,body FROM records WHERE kind=?", kind)
		if err != nil {
			return err
		}
		type item struct {
			id   string
			body []byte
		}
		var list []item
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.id, &it.body); err != nil {
				rows.Close()
				return err
			}
			list = append(list, it)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, it := range list {
			var doc map[string]any
			if json.Unmarshal(it.body, &doc) != nil || doc == nil {
				continue
			}
			changed := false
			switch kind {
			case "chat-conversation":
				if convMap, ok := doc["conversation"].(map[string]any); ok {
					if ensureMapRole(convMap, "target") {
						changed = true
					}
				} else if ensureMapRole(doc, "target") {
					changed = true
				}
				if ensureMapRole(doc, "binding") {
					changed = true
				}
			case "chat-turn":
				if ensureMapRole(doc, "target") {
					changed = true
				}
				if ensureMapRole(doc, "binding") {
					changed = true
				}
			case "chat-intent":
				if cur, _ := doc["role_id"].(string); cur == "" {
					doc["role_id"] = "default"
					changed = true
				}
			case "chat-watch":
				// Add explicit role_id without touching legacy Target (command/worker ID).
				if cur, _ := doc["role_id"].(string); cur == "" {
					doc["role_id"] = "default"
					changed = true
				}
			}
			if changed {
				updated, err := json.Marshal(doc)
				if err != nil {
					return err
				}
				if _, err := conn.ExecContext(ctx, "UPDATE records SET body=? WHERE kind=? AND id=?", updated, kind, it.id); err != nil {
					return err
				}
			}
		}
	}

	// 2. Migrate legacy chat-reply single-direction bookmarks to explicit two-endpoint format.
	rows, err := conn.QueryContext(ctx, "SELECT id,body FROM records WHERE kind='chat-reply'")
	if err != nil {
		return err
	}
	type replyRow struct {
		id   string
		body []byte
	}
	var replies []replyRow
	for rows.Next() {
		var r replyRow
		if err := rows.Scan(&r.id, &r.body); err != nil {
			rows.Close()
			return err
		}
		replies = append(replies, r)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, r := range replies {
		var doc map[string]any
		if json.Unmarshal(r.body, &doc) != nil || doc == nil {
			continue
		}
		if _, already := doc["transport_kind"]; already {
			continue
		}
		node, _ := doc["Node"].(string)
		pair, _ := doc["Pair"].(string)
		name, _ := doc["Name"].(string)
		conv, _ := doc["Conversation"].(string)
		turn, _ := doc["Turn"].(string)
		id, _ := doc["ID"].(string)
		if id == "" {
			id = r.id
		}
		var destConv, destOp string
		var answered bool
		var after int64
		if q, ok := doc["Query"].(map[string]any); ok {
			destConv, _ = q["conversation_id"].(string)
			destOp, _ = q["operation_id"].(string)
			answered, _ = q["answered"].(bool)
			if f, ok := q["after"].(float64); ok {
				after = int64(f)
			}
		}
		migrated := map[string]any{
			"ID":           id,
			"Node":         node,
			"Pair":         pair,
			"Name":         name,
			"Conversation": conv,
			"Turn":         turn,
			"Query": map[string]any{
				"conversation_id": destConv,
				"operation_id":    destOp,
				"answered":        answered,
				"after":           after,
			},
			"source_role_id":        "default",
			"destination_node_id":   node,
			"destination_role_id":   "default",
			"destination_node_name": name,
			"transport_kind":        "peer",
			"pair_binding":          pair,
		}
		updated, err := json.Marshal(migrated)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "UPDATE records SET body=? WHERE kind='chat-reply' AND id=?", updated, r.id); err != nil {
			return err
		}
	}
	return nil
}

func ensureMapRole(parent map[string]any, key string) bool {
	sub, ok := parent[key].(map[string]any)
	if !ok || sub == nil {
		return false
	}
	if cur, _ := sub["role_id"].(string); cur == "" {
		sub["role_id"] = "default"
		return true
	}
	return false
}

func retiredBatch(body []byte, id string) bool {
	var state operations.State
	if json.Unmarshal(body, &state) != nil || state.Key() != id || strings.ReplaceAll(state.Name, ".", "_") != "batches_submit" {
		return false
	}
	var data struct {
		Items []struct {
			Operation string `json:"operation"`
		} `json:"items"`
	}
	if json.Unmarshal(state.Data, &data) != nil || len(data.Items) == 0 {
		return false
	}
	for _, item := range data.Items {
		switch strings.ReplaceAll(item.Operation, ".", "_") {
		case "tasks_submit", "tasks_answer", "tasks_cancel", "tasks_reconcile", "tasks_resolve", "tasks_get", "tasks_list", "tasks_events":
		default:
			return false
		}
	}
	return true
}

func retireTaskBatches(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, "SELECT id,body FROM records WHERE kind='automation-state'")
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		var body []byte
		if err = rows.Scan(&id, &body); err != nil {
			return err
		}
		if retiredBatch(body, id) {
			ids = append(ids, id)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err = conn.ExecContext(ctx, "DELETE FROM records WHERE kind='automation-state' AND id=?", id); err != nil {
			return err
		}
		if _, err = conn.ExecContext(ctx, `DELETE FROM operations WHERE identity=? AND CASE WHEN json_valid(CAST(body AS TEXT)) THEN
			replace(json_extract(CAST(body AS TEXT),'$.operation'),'.','_')='batches_submit'
		END`, id); err != nil {
			return err
		}
	}
	return nil
}

func upgradeToV8(ctx context.Context, conn *sql.Conn) error {
	_, err := conn.ExecContext(ctx, `
 DELETE FROM records WHERE kind IN ('peer','peer-info','pair-finalizing','group');
 DELETE FROM records WHERE kind='chat-reply' AND json_extract(CAST(body AS TEXT),'$.transport_kind') IS NOT 'local';
 PRAGMA user_version=8;`)
	return err
}
