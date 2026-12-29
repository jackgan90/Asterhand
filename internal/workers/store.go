package workers

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	_ "modernc.org/sqlite"
)

const (
	DBSchemaVersion     = 3
	MaxResultBytes      = 2 << 20  // 2 MiB per turn full text
	MaxTurnLogBytes     = 1 << 20  // 1 MiB per turn structured logs
	MaxTotalDetailBytes = 64 << 20 // 64 MiB node-wide retention cap
	resultChunkBytes    = 16 << 10 // 16 KiB per B-tree indexed result chunk
	SummaryRetention    = 30 * 24 * time.Hour
	DetailRetention     = 7 * 24 * time.Hour
)

var (
	ErrNotFound        = errors.New("not_found")
	ErrStoreClosed     = errors.New("workers_store_closed")
	ErrInvalidCursor   = errors.New("invalid_cursor")
	ErrListCursorStale = errors.New("list_cursor_stale")
)

// sqlExecer is satisfied by both *sql.DB and *sql.Tx so turn/worker upserts
// share one statement definition across single writes and transactions.
type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

type ctxMutex struct {
	ch chan struct{}
}

func newCtxMutex() ctxMutex {
	return ctxMutex{ch: make(chan struct{}, 1)}
}

func (m *ctxMutex) Lock() {
	m.ch <- struct{}{}
}

func (m *ctxMutex) Unlock() {
	<-m.ch
}

func (m *ctxMutex) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case m.ch <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type Store struct {
	mu                ctxMutex
	readMu            sync.RWMutex
	db                *sql.DB
	readDB            *sql.DB
	detailBytes       int64
	detailBytesLoaded bool
	workersRev        uint64
	wsRev             map[string]uint64
	legacyWSLoaded    bool
	wsCompatIDs       map[string][]string
	onBeforeV3Commit  func(*sql.Tx) error
}

func OpenStore(home string) (*Store, error) {
	return openStoreWithHook(home, nil)
}

func openStoreWithHook(home string, beforeV3 func(*sql.Tx) error) (*Store, error) {
	dir := filepath.Join(home, "workers")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "workers.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var schema int
	if err = db.QueryRow("PRAGMA user_version").Scan(&schema); err != nil {
		db.Close()
		return nil, err
	}
	if schema > DBSchemaVersion {
		db.Close()
		return nil, i18n.ErrArgs("err.store.schema_newer", map[string]string{
			"schema":    strconv.Itoa(schema),
			"supported": strconv.Itoa(DBSchemaVersion),
		})
	}
	_, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=5000;
	CREATE TABLE IF NOT EXISTS workers(
		worker_id TEXT PRIMARY KEY,
		workspace_id TEXT NOT NULL,
		alias TEXT NOT NULL,
		operation_id TEXT NOT NULL,
		state TEXT NOT NULL,
		body BLOB NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_workers_ws_alias ON workers(workspace_id, alias);
	CREATE INDEX IF NOT EXISTS idx_workers_op ON workers(operation_id);

	CREATE TABLE IF NOT EXISTS turns(
		turn_id TEXT PRIMARY KEY,
		worker_id TEXT NOT NULL,
		workspace_id TEXT NOT NULL,
		operation_id TEXT NOT NULL,
		client_correlation_id TEXT NOT NULL,
		state TEXT NOT NULL,
		body BLOB NOT NULL,
		updated_at INTEGER NOT NULL,
		turn_seq INTEGER NOT NULL DEFAULT 0,
		started_at INTEGER NOT NULL DEFAULT 0,
		finished_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_turns_worker ON turns(worker_id, updated_at DESC);
	CREATE INDEX IF NOT EXISTS idx_turns_op ON turns(operation_id);

	CREATE TABLE IF NOT EXISTS turn_panel_threads(
		turn_id TEXT PRIMARY KEY,
		thread_key TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_panel_threads ON turn_panel_threads(thread_key, turn_id);
	CREATE TABLE IF NOT EXISTS panel_opened_threads(thread_key TEXT PRIMARY KEY) WITHOUT ROWID;
	INSERT OR IGNORE INTO panel_opened_threads(thread_key)
		SELECT DISTINCT thread_key FROM turn_panel_threads
		WHERE NOT EXISTS (SELECT 1 FROM panel_opened_threads);
	CREATE TRIGGER IF NOT EXISTS trg_delete_panel_thread AFTER DELETE ON turns
	BEGIN
		DELETE FROM turn_panel_threads WHERE turn_id=OLD.turn_id;
	END;

	CREATE TABLE IF NOT EXISTS turn_panel_answer_items(
		turn_id TEXT PRIMARY KEY,
		item_ids TEXT NOT NULL
	) WITHOUT ROWID;
	CREATE TRIGGER IF NOT EXISTS trg_delete_panel_answer_items AFTER DELETE ON turns
	BEGIN
		DELETE FROM turn_panel_answer_items WHERE turn_id=OLD.turn_id;
	END;

	CREATE TABLE IF NOT EXISTS turn_results(
		turn_id TEXT PRIMARY KEY,
		body BLOB NOT NULL,
		byte_len INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS turn_result_chunks(
		turn_id TEXT NOT NULL,
		chunk_idx INTEGER NOT NULL,
		body BLOB NOT NULL,
		byte_len INTEGER NOT NULL,
		PRIMARY KEY(turn_id, chunk_idx)
	);

	CREATE TABLE IF NOT EXISTS turn_logs(
		turn_id TEXT NOT NULL,
		seq INTEGER NOT NULL,
		body BLOB NOT NULL,
		byte_len INTEGER NOT NULL,
		PRIMARY KEY(turn_id, seq)
	);

	CREATE TABLE IF NOT EXISTS turn_prompts(
		turn_id TEXT PRIMARY KEY,
		body BLOB NOT NULL,
		byte_len INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS worker_history_pruned(
		worker_id TEXT PRIMARY KEY,
		pruned_turns INTEGER NOT NULL DEFAULT 0
	);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	st := &Store{mu: newCtxMutex(), db: db, onBeforeV3Commit: beforeV3}
	if schema < DBSchemaVersion {
		if err := st.migrateSchema(schema); err != nil {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_turns_worker_started ON turns(worker_id, started_at DESC, turn_seq DESC, turn_id DESC)`); err != nil {
		db.Close()
		return nil, err
	}
	if err := st.initDetailBytes(); err != nil {
		db.Close()
		return nil, err
	}
	readDB, err := sql.Open("sqlite", dbPath+"?mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(2000)")
	if err != nil {
		db.Close()
		return nil, err
	}
	readDB.SetMaxOpenConns(4)
	st.readDB = readDB
	return st, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readMu.Lock()
	var readErr error
	if s.readDB != nil {
		readErr = s.readDB.Close()
		s.readDB = nil
	}
	s.readMu.Unlock()
	if s.db == nil {
		return readErr
	}
	err := s.db.Close()
	s.db = nil
	if err != nil {
		return err
	}
	return readErr
}
