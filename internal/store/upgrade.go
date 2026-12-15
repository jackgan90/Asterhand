package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/operations"
)

// Upgrade all earlier layouts before admitting clients. Existing DBs contain
// conversations and operation receipts in the same tables as retired jobs.
func upgrade(db *sql.DB) error {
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
	_, err = conn.ExecContext(ctx, "COMMIT")
	committed = err == nil
	return err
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
