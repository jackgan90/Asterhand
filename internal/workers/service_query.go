package workers

import (
	"errors"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (s *Service) List(workspaceRoot, workspaceID string, includeClosed bool, limit int) ([]Worker, error) {
	_ = s.flushAllPendingLateAcks()
	wsIDs, err := s.resolveListWorkspaceIDs(workspaceRoot, workspaceID)
	if err != nil {
		return nil, err
	}
	items, _, _, err := s.store.ListWorkersPageForIDs(wsIDs, includeClosed, "", "", limit)
	if err == nil {
		s.hydrateWorkerSnapshots(items)
	}
	return items, err
}

func (s *Service) resolveListWorkspaceIDs(workspaceRoot, workspaceID string) ([]string, error) {
	if workspaceID != "" {
		return []string{workspaceID}, nil
	}
	if strings.TrimSpace(workspaceRoot) == "" {
		return nil, nil
	}
	ws, _, err := s.harnesses.ResolveWorkspace(workspaceRoot, harnesses.AccessReadOnly)
	if err != nil {
		return nil, err
	}
	ids := []string{ws.ID}
	if legacyCanon, lErr := harnesses.LegacyCanonicalPath(workspaceRoot); lErr == nil {
		if legacyID := harnesses.DeriveWorkspaceID(legacyCanon); legacyID != "" && legacyID != ws.ID {
			ids = append(ids, legacyID)
		}
	}
	return ids, nil
}

// ListPage returns a keyset-paginated slice of workers ordered by
// (updated_at DESC, worker_id DESC) alongside a query-scoped list revision.
// Passing a stale revision returns conflict so callers never observe a silent
// incomplete list when a worker's updated_at moves ahead of the cursor.
func (s *Service) ListPage(workspaceRoot, workspaceID string, includeClosed bool, expectedRevision, after string, limit int) ([]Worker, bool, string, error) {
	wsIDs, err := s.resolveListWorkspaceIDs(workspaceRoot, workspaceID)
	if err != nil {
		return nil, false, "", err
	}
	items, hasMore, rev, err := s.store.ListWorkersPageForIDs(wsIDs, includeClosed, expectedRevision, after, limit)
	if errors.Is(err, ErrInvalidCursor) {
		return nil, false, "", core.Fail("invalid_cursor", "Invalid workers_list pagination cursor")
	}
	if errors.Is(err, ErrListCursorStale) {
		return nil, false, "", core.Fail("conflict", "Worker list changed while paginating (a worker was created, updated, or closed); restart workers_list without cursor to read a consistent list")
	}
	if err == nil {
		s.hydrateWorkerSnapshots(items)
	}
	return items, hasMore, rev, err
}

func (s *Service) Get(workerID, expectedWorkspaceID string) (Worker, []Turn, error) {
	w, err := s.GetWorker(workerID, expectedWorkspaceID)
	if err != nil {
		return Worker{}, nil, err
	}
	turns, err := s.store.ListTurnsByWorker(w.ID, 10)
	if err == nil {
		err = s.fillDerivedTurnSeqs(w.ID, turns)
	}
	return w, turns, err
}

func (s *Service) GetTurn(turnID, expectedWorkspaceID string) (Turn, error) {
	_ = s.flushPendingLateAck(turnID)
	t, err := s.store.GetTurn(turnID)
	if errors.Is(err, ErrNotFound) {
		return Turn{}, core.Fail("not_found", "Turn not found")
	}
	if err != nil {
		return Turn{}, err
	}
	if expectedWorkspaceID != "" && t.WorkspaceID != expectedWorkspaceID {
		if w, wErr := s.store.GetWorker(t.WorkerID); wErr != nil || !harnesses.WorkspaceIDMatchesRoot(w.WorkspaceID, w.WorkspaceRoot, expectedWorkspaceID) {
			return Turn{}, core.Fail("workspace_mismatch", "Turn does not belong to the expected workspace")
		}
	}
	s.populateTurnDetails(&t)
	return t, nil
}

func (s *Service) populateTurnDetails(t *Turn) {
	s.populateTurnActivity(t)
	if t.State == TurnWaitingApproval || t.State == TurnWaitingInput {
		t.PendingInteraction = s.pendingForTurn(t.ID)
	}
}

func (s *Service) populateTurnActivity(t *Turn) {
	now := s.now().UTC()
	t.ElapsedSeconds = turnElapsedSeconds(*t, now)
	if t.FinishedAt != nil {
		return
	}
	s.mu.Lock()
	if rt, ok := s.activeTurns[t.ID]; ok {
		if !rt.lastEventAt.IsZero() {
			if idle := int(now.Sub(rt.lastEventAt).Seconds()); idle >= 0 {
				t.IdleSeconds = idle
			}
		}
		t.StreamEvents = rt.streamEvents
		t.StreamBytes = rt.streamBytes
		t.LatestCommentarySeq = rt.commentarySeq
	} else if hist := s.turnCommentaries[t.ID]; len(hist) > 0 {
		t.LatestCommentarySeq = hist[len(hist)-1].Seq
	}
	s.mu.Unlock()
}

func (s *Service) ActiveTurnsSnapshot() []Turn {
	s.mu.Lock()
	ids := make([]string, 0, len(s.activeTurns))
	for id := range s.activeTurns {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	out := []Turn{}
	for _, id := range ids {
		if t, err := s.store.GetTurn(id); err == nil {
			out = append(out, t)
		}
	}
	if pending, err := s.store.ListNonTerminalTurns(); err == nil {
		seen := map[string]bool{}
		for _, t := range out {
			seen[t.ID] = true
		}
		for _, t := range pending {
			if !seen[t.ID] {
				out = append(out, t)
			}
		}
	}
	return out
}
