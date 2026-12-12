package workers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"runtime"
	"strconv"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func upsertWorkerExec(ex sqlExecer, w Worker, body []byte) error {
	opKey := dedupKey(w.OperationKey, w.OperationID)
	_, err := ex.Exec(
		`INSERT INTO workers(worker_id, workspace_id, alias, operation_id, state, body, updated_at)
		 VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(worker_id) DO UPDATE SET
		   workspace_id=excluded.workspace_id,
		   alias=excluded.alias,
		   state=excluded.state,
		   body=excluded.body,
		   updated_at=excluded.updated_at`,
		w.ID, w.WorkspaceID, w.Alias, opKey, w.State, body, w.UpdatedAt.UnixMilli(),
	)
	return err
}

func (s *Store) SaveWorker(w Worker) error {
	b, err := marshalWorkerBody(w)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return ErrStoreClosed
	}
	opKey := dedupKey(w.OperationKey, w.OperationID)
	_, err = s.db.Exec(
		`INSERT INTO workers(worker_id, workspace_id, alias, operation_id, state, body, updated_at)
		 VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(worker_id) DO UPDATE SET
		   workspace_id=excluded.workspace_id,
		   alias=excluded.alias,
		   state=excluded.state,
		   body=excluded.body,
		   updated_at=excluded.updated_at`,
		w.ID, w.WorkspaceID, w.Alias, opKey, w.State, b, w.UpdatedAt.UnixMilli(),
	)
	if err == nil {
		s.bumpWorkerRevLocked(w.WorkspaceID)
		s.recordLegacyWorkspaceAliasLocked(w)
	}
	return err
}

func (s *Store) GetWorker(workerID string) (Worker, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return Worker{}, ErrStoreClosed
	}
	var b []byte
	err := s.db.QueryRow("SELECT body FROM workers WHERE worker_id=?", workerID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return Worker{}, ErrNotFound
	}
	if err != nil {
		return Worker{}, err
	}
	var w Worker
	return w, json.Unmarshal(b, &w)
}

func (s *Store) FindActiveWorkerByAlias(workspaceID, alias string) (Worker, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return Worker{}, ErrStoreClosed
	}
	wsIDs := s.expandCompatWorkspaceIDsLocked([]string{workspaceID})
	query := "SELECT body FROM workers WHERE alias=? AND state<>?"
	args := []any{alias, WorkerClosed}
	query, args = appendWorkspaceIDFilter(query, args, wsIDs)
	query += " ORDER BY updated_at DESC LIMIT 1"
	var b []byte
	err := s.db.QueryRow(query, args...).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return Worker{}, ErrNotFound
	}
	if err != nil {
		return Worker{}, err
	}
	var w Worker
	return w, json.Unmarshal(b, &w)
}

func (s *Store) WorkerByOperationID(operationID string) (Worker, error) {
	items, err := s.ListWorkersByOperationID(operationID, 1)
	if err != nil {
		return Worker{}, err
	}
	if len(items) == 0 {
		return Worker{}, ErrNotFound
	}
	return items[0], nil
}

func (s *Store) ListWorkersByOperationID(operationID string, limit int) ([]Worker, error) {
	if limit <= 0 {
		limit = 2
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, ErrStoreClosed
	}
	rows, err := s.db.Query("SELECT body FROM workers WHERE operation_id=? LIMIT ?", operationID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Worker
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var w Worker
		if err := json.Unmarshal(b, &w); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) bumpWorkerRevLocked(workspaceID string) {
	s.workersRev++
	if workspaceID != "" {
		if s.wsRev == nil {
			s.wsRev = map[string]uint64{}
		}
		s.wsRev[workspaceID]++
	}
}

func (s *Store) addCompatAliasPairLocked(a, b string) {
	if a == "" || b == "" || a == b {
		return
	}
	if s.wsCompatIDs == nil {
		s.wsCompatIDs = map[string][]string{}
	}
	add := func(k, v string) {
		for _, existing := range s.wsCompatIDs[k] {
			if existing == v {
				return
			}
		}
		s.wsCompatIDs[k] = append(s.wsCompatIDs[k], v)
	}
	add(a, b)
	add(b, a)
}

func (s *Store) recordLegacyWorkspaceAliasLocked(w Worker) {
	if runtime.GOOS != "windows" || w.WorkspaceRoot == "" || w.WorkspaceID == "" {
		return
	}
	canon, err := harnesses.CanonicalPath(w.WorkspaceRoot)
	if err != nil {
		return
	}
	canonID := harnesses.DeriveWorkspaceID(canon)
	if canonID != "" && canonID != w.WorkspaceID && harnesses.WorkspaceIDMatchesRoot(w.WorkspaceID, w.WorkspaceRoot, canonID) {
		s.addCompatAliasPairLocked(w.WorkspaceID, canonID)
	}
}

func (s *Store) ensureLegacyWorkspaceAliasesLocked() {
	if runtime.GOOS != "windows" || s.legacyWSLoaded || s.db == nil {
		return
	}
	s.legacyWSLoaded = true
	rows, err := s.db.Query("SELECT body FROM workers")
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		if rows.Scan(&b) != nil {
			continue
		}
		var w Worker
		if json.Unmarshal(b, &w) == nil {
			s.recordLegacyWorkspaceAliasLocked(w)
		}
	}
}

func (s *Store) expandCompatWorkspaceIDsLocked(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	s.ensureLegacyWorkspaceAliasesLocked()
	var out []string
	seen := make(map[string]struct{}, len(ids)*2)
	addID := func(id string) {
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, id := range ids {
		addID(id)
		for _, alt := range s.wsCompatIDs[id] {
			addID(alt)
		}
	}
	return out
}

func appendWorkspaceIDFilter(query string, args []any, workspaceIDs []string) (string, []any) {
	if len(workspaceIDs) == 1 {
		return query + " AND workspace_id=?", append(args, workspaceIDs[0])
	}
	if len(workspaceIDs) > 1 {
		placeholders := strings.Repeat("?,", len(workspaceIDs))
		query += " AND workspace_id IN (" + placeholders[:len(placeholders)-1] + ")"
		for _, id := range workspaceIDs {
			args = append(args, id)
		}
	}
	return query, args
}

func (s *Store) workerListRevisionLocked(workspaceIDs []string, includeClosed bool) (string, error) {
	query := "SELECT COUNT(*), COALESCE(MAX(updated_at), 0), COALESCE(SUM(updated_at), 0) FROM workers WHERE 1=1"
	query, args := appendWorkspaceIDFilter(query, nil, workspaceIDs)
	if !includeClosed {
		query += " AND state<>?"
		args = append(args, WorkerClosed)
	}
	var count, maxTS, sumTS int64
	if err := s.db.QueryRow(query, args...).Scan(&count, &maxTS, &sumTS); err != nil {
		return "", err
	}
	var memRev uint64
	if len(workspaceIDs) > 0 {
		for _, id := range workspaceIDs {
			memRev += s.wsRev[id]
		}
	} else {
		memRev = s.workersRev
	}
	return strconv.FormatUint(memRev, 10) + ":" +
		strconv.FormatInt(count, 10) + ":" +
		strconv.FormatInt(maxTS, 10) + ":" +
		strconv.FormatInt(sumTS, 10), nil
}

func EncodeWorkerListAfter(w Worker) string {
	return strconv.FormatInt(w.UpdatedAt.UnixMilli(), 10) + ":" + w.ID
}

func parseWorkerListAfter(raw string) (int64, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, "", nil
	}
	idx := strings.IndexByte(raw, ':')
	if idx <= 0 || idx >= len(raw)-1 {
		return 0, "", ErrInvalidCursor
	}
	ms, err := strconv.ParseInt(raw[:idx], 10, 64)
	if err != nil {
		return 0, "", ErrInvalidCursor
	}
	id := strings.TrimSpace(raw[idx+1:])
	if id == "" {
		return 0, "", ErrInvalidCursor
	}
	return ms, id, nil
}

func (s *Store) ListWorkers(workspaceID string, includeClosed bool, limit int) ([]Worker, error) {
	items, _, _, err := s.ListWorkersPage(workspaceID, includeClosed, "", "", limit)
	return items, err
}

func (s *Store) ListWorkersPage(workspaceID string, includeClosed bool, expectedRevision, after string, limit int) ([]Worker, bool, string, error) {
	var ids []string
	if workspaceID != "" {
		ids = []string{workspaceID}
	}
	return s.ListWorkersPageForIDs(ids, includeClosed, expectedRevision, after, limit)
}

func (s *Store) ListWorkersPageForIDs(workspaceIDs []string, includeClosed bool, expectedRevision, after string, limit int) ([]Worker, bool, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	curMS, curID, err := parseWorkerListAfter(after)
	if err != nil {
		return nil, false, "", err
	}
	if curID != "" && expectedRevision == "" {
		return nil, false, "", ErrInvalidCursor
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, "", ErrStoreClosed
	}
	workspaceIDs = s.expandCompatWorkspaceIDsLocked(workspaceIDs)
	rev, err := s.workerListRevisionLocked(workspaceIDs, includeClosed)
	if err != nil {
		return nil, false, "", err
	}
	if expectedRevision != "" && expectedRevision != rev {
		return nil, false, "", ErrListCursorStale
	}
	query := "SELECT body FROM workers WHERE 1=1"
	query, args := appendWorkspaceIDFilter(query, nil, workspaceIDs)
	if !includeClosed {
		query += " AND state<>?"
		args = append(args, WorkerClosed)
	}
	if curID != "" {
		query += " AND (updated_at < ? OR (updated_at = ? AND worker_id < ?))"
		args = append(args, curMS, curMS, curID)
	}
	query += " ORDER BY updated_at DESC, worker_id DESC LIMIT ?"
	args = append(args, limit+1)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, false, "", err
	}
	defer rows.Close()
	out := []Worker{}
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, false, "", err
		}
		var w Worker
		if err := json.Unmarshal(b, &w); err != nil {
			return nil, false, "", err
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, false, "", err
	}
	hasMore := false
	if len(out) > limit {
		hasMore = true
		out = out[:limit]
	}
	return out, hasMore, rev, nil
}
