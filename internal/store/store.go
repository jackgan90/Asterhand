package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"sync"

	"github.com/jackgan90/Asterhand/internal/i18n"
	_ "modernc.org/sqlite"
)

var ErrUnchanged = i18n.Err("err.store.unchanged")
var ErrConflict = i18n.Err("err.store.conflict")
var ErrNotFound = i18n.Err("err.store.not_found")

const SchemaVersion = 6 // v6 starts read positions only for new visible chat activity.

type Store struct {
	mu sync.Mutex
	db *sql.DB
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA busy_timeout=5000"); err != nil {
		db.Close()
		return nil, err
	}
	var schema int
	if err = db.QueryRow("PRAGMA user_version").Scan(&schema); err != nil {
		db.Close()
		return nil, err
	}
	if schema > SchemaVersion {
		db.Close()
		return nil, i18n.ErrArgs("err.store.schema_newer", map[string]string{"schema": strconv.Itoa(schema), "supported": strconv.Itoa(SchemaVersion)})
	}
	if _, err = db.Exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;"); err == nil && schema < SchemaVersion {
		err = upgrade(db)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}
func (s *Store) Close() error { return s.db.Close() }

type queryer interface{ QueryRow(string, ...any) *sql.Row }
type execer interface {
	Exec(string, ...any) (sql.Result, error)
}

func get(q queryer, kind, id string, v any) error {
	var b []byte
	err := q.QueryRow("SELECT body FROM records WHERE kind=? AND id=?", kind, id).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
func put(q execer, kind, id string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = q.Exec("INSERT INTO records(kind,id,body) VALUES(?,?,?) ON CONFLICT(kind,id) DO UPDATE SET body=excluded.body", kind, id, b)
	return err
}
func (s *Store) Get(kind, id string, v any) error { return get(s.db, kind, id, v) }
func (s *Store) Put(kind, id string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return put(s.db, kind, id, v)
}
func (s *Store) Modify(kind, id string, fn func([]byte) (any, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var b []byte
	if err = tx.QueryRow("SELECT body FROM records WHERE kind=? AND id=?", kind, id).Scan(&b); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	v, err := fn(b)
	if err != nil {
		return err
	}
	if err = put(tx, kind, id, v); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) List(kind string, v any) error {
	rows, err := s.db.Query("SELECT body FROM records WHERE kind=? ORDER BY rowid DESC", kind)
	if err != nil {
		return err
	}
	defer rows.Close()
	all := []json.RawMessage{}
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			return err
		}
		all = append(all, b)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
