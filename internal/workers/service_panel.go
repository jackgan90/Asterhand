package workers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
)

// The key is derived from the authorized caller and source thread by the
// application. Empty keys never select legacy turns or a different caller.
const panelThreadPredicate = "turn_id IN (SELECT turn_id FROM turn_panel_threads WHERE thread_key=?)"

type panelAdmission struct {
	thread string
	first  bool
}

// OpenPanel reports whether this admission should offer the conversation's first view.
func (t Turn) OpenPanel() bool {
	return t.panel != nil && t.panel.first
}

// PanelAnswerItemIDs returns the authoritative item IDs selected for the
// turn's final answer or non-completed partial output on panel-linked turns.
func (t Turn) PanelAnswerItemIDs() []string {
	if len(t.panelAnswerItemIDs) == 0 {
		return nil
	}
	return append([]string(nil), t.panelAnswerItemIDs...)
}

// A successful manual open, even in an empty conversation, consumes the same
// one-time offer as automatic presentation. Polling the directory does not.
func (s *Service) RecordPanelOpen(thread string) error {
	store := s.store
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.db == nil {
		return ErrStoreClosed
	}
	_, err := recordPanelOpen(store.db, thread)
	return err
}

func recordPanelOpen(db sqlExecer, thread string) (bool, error) {
	result, err := db.Exec("INSERT INTO panel_opened_threads(thread_key) VALUES(?) ON CONFLICT(thread_key) DO NOTHING", thread)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

type PanelWorker struct {
	Worker  Worker       `json:"worker"`
	Summary TurnSummary  `json:"summary"`
	Latest  TurnListItem `json:"latest"`
}

// PanelWorkers excludes other callers' turns, even when a Worker is reused
// across threads. Only load one complete turn per displayed Worker.
func (s *Service) PanelWorkers(thread string) ([]PanelWorker, error) {
	if thread == "" {
		return nil, nil
	}
	now := s.now().UTC()
	entries, err := s.store.latestPanelWorkers(thread, now)
	if err != nil || len(entries) == 0 {
		return entries, err
	}
	aggByWorker, err := s.store.aggregatePanelThreadTurns(thread, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(entries))
	for i := range entries {
		entry := &entries[i]
		w := &entry.Worker
		ids[i] = w.ID
		entry.Summary, w.LastTurnSeq = summarizeTurnStates(aggByWorker[w.ID])
		end := now
		if entry.Latest.FinishedAt != nil {
			end = *entry.Latest.FinishedAt
		}
		if first := entry.Summary.FirstStartedAt; first != nil {
			entry.Summary.WallSeconds = max(0, int(end.Sub(*first).Seconds()))
		}
		// The Worker remains busy when another thread owns its active turn.
		if w.ActiveTurnID != entry.Latest.TurnID {
			w.ActiveTurnID = ""
		}
		w.NativeSessionID = ""
		w.OperationID = ""
	}
	views, err := s.store.ListContextSnapshotViews(ids)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		entries[i].Worker.ContextSnapshot = views[ids[i]]
	}
	return entries, nil
}

func (s *Store) latestPanelWorkers(thread string, now time.Time) ([]PanelWorker, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, ErrStoreClosed
	}
	rows, err := s.db.Query(`WITH ranked AS (
        SELECT worker_id, turn_id, ROW_NUMBER() OVER (PARTITION BY worker_id `+turnTimelineOrder+`) AS position
        FROM turns WHERE `+panelThreadPredicate+`
    ) SELECT w.body,t.turn_seq,t.body FROM ranked AS r
        JOIN turns AS t ON t.turn_id=r.turn_id
        JOIN workers AS w ON w.worker_id=r.worker_id
        WHERE r.position=1 ORDER BY t.started_at DESC, t.turn_id DESC`, thread)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PanelWorker
	for rows.Next() {
		var wb, tb []byte
		var seq int
		if err := rows.Scan(&wb, &seq, &tb); err != nil {
			return nil, err
		}
		var w Worker
		if err := json.Unmarshal(wb, &w); err != nil {
			return nil, err
		}
		t, err := decodeTurnRow(seq, tb)
		if err != nil {
			return nil, err
		}
		out = append(out, PanelWorker{Worker: w, Latest: NewTurnListItem(t, now)})
	}
	return out, rows.Err()
}

// PanelTurns uses the last delivered turn as an anchor. Validate the anchor
// before using it to order the next page, including on same-project switches.
func (s *Service) PanelTurns(thread, workerID, beforeTurnID string, attentionOnly bool, limit int) ([]TurnListItem, bool, error) {
	if thread == "" || workerID == "" {
		return nil, false, core.Fail("not_found", "Worker not found")
	}
	after := ""
	if beforeTurnID != "" {
		t, err := s.store.panelTurn(thread, beforeTurnID)
		if errors.Is(err, ErrNotFound) || err == nil && t.WorkerID != workerID {
			return nil, false, core.Fail("invalid_cursor", "Panel cursor does not belong to this worker and thread")
		}
		if err != nil {
			return nil, false, err
		}
		after = EncodeTurnListAfter(t.StartedAt, t.TurnSeq, t.ID)
	}
	turns, more, err := s.store.listTurnsPage(workerID, after, limit, attentionOnly, thread)
	if err != nil {
		return nil, false, err
	}
	return turnListItems(turns, s.now().UTC()), more, nil
}

// PanelTurn is the ownership check for all subsequent detail reads and actions.
// It never invokes the caller's wait or input-claim path.
func (s *Service) PanelTurn(thread, turnID string) (Turn, error) {
	t, err := s.store.panelTurn(thread, turnID)
	if errors.Is(err, ErrNotFound) {
		return Turn{}, core.Fail("not_found", "Turn not found")
	}
	if err != nil {
		return Turn{}, err
	}
	s.populateTurnDetails(&t)
	return t, nil
}

func (s *Store) panelTurn(thread, turnID string) (Turn, error) {
	if thread == "" || turnID == "" {
		return Turn{}, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return Turn{}, ErrStoreClosed
	}
	var seq int
	var b []byte
	var answerItemsJSON string
	err := s.db.QueryRow(
		`SELECT t.turn_seq, t.body, COALESCE(a.item_ids, '')
		 FROM turns AS t
		 LEFT JOIN turn_panel_answer_items AS a ON a.turn_id = t.turn_id
		 WHERE t.turn_id=? AND t.`+panelThreadPredicate,
		turnID, thread,
	).Scan(&seq, &b, &answerItemsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return Turn{}, ErrNotFound
	}
	if err != nil {
		return Turn{}, err
	}
	t, err := decodeTurnRow(seq, b)
	if err != nil {
		return Turn{}, err
	}
	if answerItemsJSON != "" {
		var ids []string
		if json.Unmarshal([]byte(answerItemsJSON), &ids) == nil && len(ids) > 0 {
			t.panelAnswerItemIDs = ids
		}
	}
	return t, nil
}
