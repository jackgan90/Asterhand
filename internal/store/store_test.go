package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/operations"
)

func TestNewerDatabaseRemainsUnmodified(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA user_version=999"); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(path); err == nil {
		s.Close()
		t.Fatal("newer database opened")
	}
	var schema int
	if err := db.QueryRow("PRAGMA user_version").Scan(&schema); err != nil || schema != 999 {
		t.Fatal("newer schema was downgraded", schema, err)
	}
}

func TestUpgradeDropsOnlyRetiredDataAndRunsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	retired := []string{"job", "outbox", "answer-outbox", "task-rejection", "operation", "cancel", "peer", "peer-info", "invite", "pair-pending"}
	retained := []string{"chat-conversation", "chat-turn", "chat-intent", "automation-state", "unknown-kind"}
	for _, kind := range append(retired, retained...) {
		if err = s.Put(kind, "key", kind); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	entries := map[string]string{}
	for _, name := range []string{"tasks_submit", "tasks.answer", "commands_run", "conversations_send", "workers_send", "drafts_commit"} {
		id := operations.NewID(now)
		entries[name] = id
		rec, _, err := s.Begin(operations.Identity{Actor: "a", Node: "n", ID: id, Name: name}, now)
		if err != nil {
			t.Fatal(err)
		}
		if name == "drafts_commit" {
			rec.State, rec.Result = "unknown", []byte(`{"domain_operation":"tasks_submit"}`)
			if err = s.Finish(rec, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err = s.db.Exec("CREATE TABLE events(job TEXT); CREATE TABLE dedup(job TEXT); PRAGMA user_version=3;"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var v, n int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != SchemaVersion {
		t.Fatal(v, err)
	}
	if err = s.db.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE name IN ('events','dedup')").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	var got string
	for _, kind := range retired {
		if err = s.Get(kind, "key", &got); !errors.Is(err, ErrNotFound) {
			t.Fatal(kind, err)
		}
	}
	for _, kind := range retained {
		if err = s.Get(kind, "key", &got); err != nil || got != kind {
			t.Fatal(kind, got, err)
		}
	}
	for name, id := range entries {
		_, err = s.Lookup("a", "n", id)
		if name == "tasks_submit" || name == "tasks.answer" || name == "drafts_commit" {
			if !errors.Is(err, operations.ErrMissing) {
				t.Fatal(name, err)
			}
		} else if err != nil {
			t.Fatal(name, err)
		}
	}
	if err = s.Put("peer", "new", "ok"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Get("peer", "new", &got); err != nil || got != "ok" {
		t.Fatal(got, err)
	}
}

func TestUpgradeFailureRollsBackSchemaAndRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`
        PRAGMA user_version=1;
        CREATE TABLE records(kind TEXT,id TEXT,body BLOB,PRIMARY KEY(kind,id));
        CREATE TABLE events(job TEXT);
        INSERT INTO records VALUES('job','old','{}');
        CREATE TRIGGER stop_upgrade BEFORE DELETE ON records BEGIN SELECT RAISE(ABORT,'blocked'); END;
    `); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(path); err == nil {
		s.Close()
		t.Fatal("failed migration opened")
	}
	var v, n int
	if err = db.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != 1 {
		t.Fatal(v, err)
	}
	if err = db.QueryRow("SELECT COUNT(*) FROM records WHERE kind='job'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err = db.QueryRow("SELECT COUNT(*) FROM events").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DROP TRIGGER stop_upgrade"); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}
