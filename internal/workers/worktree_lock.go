package workers

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// Each development process owns a single snapshot. Do not share its Worker
// database, prompts, login state or results with the other processes.
type devWriteScope struct {
	Root string `json:"root"`
	Key  string `json:"key"`
}

func devWritePath(home string) string {
	return filepath.Join(home, "workers", "write-locks.json")
}

func writeConflict(w *Worker, root, key string) bool {
	// Recheck both the original worktree and today's topology. A repository
	// may have appeared above the holder or inside it since admission.
	liveKey, _ := harnesses.WorktreeKey(root)
	return (w.WorktreeKey != "" && (w.WorktreeKey == key || w.WorktreeKey == liveKey)) ||
		harnesses.WithinRoot(root, w.WorkspaceRoot) ||
		harnesses.WithinRoot(w.WorkspaceRoot, root)
}

// The caller holds Service.mu. Reserve before committing a prepared turn, then
// release the group lock before entering the policy check. A failed commit
// rolls the reservation back. After a crash the owner's next startup rebuilds
// its snapshot from the durable turns, including any still awaiting resolution.
func (s *Service) reserveWriteLockLocked(w *Worker, t *Turn) error {
	unlock, err := devnodes.TryLockGroup()
	if err != nil {
		return err
	}
	defer unlock()
	w.WorktreeKey, _ = harnesses.WorktreeKey(w.WorkspaceRoot)
	for _, lk := range s.writeLocks {
		if !writeConflict(w, lk.workspaceRoot, lk.worktreeKey) {
			continue
		}
		var msg string
		if lk.retained {
			msg = "Workspace worktree write lock is retained by turn " + lk.turnID + " (worker " + lk.workerID + ") awaiting stop verification/reconciliation; resolve it before starting another workspace_write turn"
		} else if lk.workerID != "" {
			msg = "Workspace worktree already has an active write turn (" + lk.turnID + " on worker " + lk.workerID + "); serialize workspace_write turns on the same worktree"
		} else {
			msg = "Workspace worktree already has an active write turn (" + lk.turnID + "); serialize workspace_write turns on the same worktree"
		}
		return automation.Fail("worktree_busy", msg)
	}
	for _, peer := range devnodes.Candidates() {
		if err := checkDevWriteLocks(w, peer); err != nil {
			return err
		}
	}
	t.WriteLockRoot, t.WriteLockKey = w.WorkspaceRoot, w.WorktreeKey
	s.writeLocks[t.ID] = worktreeLock{
		turnID: t.ID, workerID: w.ID, workspaceRoot: t.WriteLockRoot, worktreeKey: t.WriteLockKey,
	}
	if err := s.publishDevWriteLocksLocked(); err != nil {
		delete(s.writeLocks, t.ID)
		return err
	}
	return nil
}

func checkDevWriteLocks(w *Worker, peer devnodes.Instance) error {
	data, err := os.ReadFile(devWritePath(peer.Home))
	if errors.Is(err, os.ErrNotExist) {
		// The peer may never have been started.
		return nil
	}
	var scopes []devWriteScope
	if err != nil || json.Unmarshal(data, &scopes) != nil || scopes == nil {
		return automation.Fail("unavailable", "Cannot check workspace writes on development node "+peer.Name)
	}
	for _, scope := range scopes {
		if !filepath.IsAbs(scope.Root) || !filepath.IsAbs(scope.Key) {
			return automation.Fail("unavailable", "Invalid workspace write record on development node "+peer.Name)
		}
		if writeConflict(w, scope.Root, scope.Key) {
			return &automation.Error{
				Code:       "worktree_busy",
				MessageKey: "err.devnodes.worktree_busy",
				Args:       map[string]string{"node": peer.Name},
				Message:    "Development node " + peer.Name + " holds this worktree for writing. Wait for its turn to finish or resolve it there before retrying.",
			}
		}
	}
	return nil
}

// Only the owner publishes, under both its own service lock (or during
// startup) and the short group lock. One replacement covers all its turns.
func (s *Service) publishDevWriteLocksLocked() error {
	if _, dev := devnodes.Current(); !dev {
		return nil
	}
	scopes := make([]devWriteScope, 0, len(s.writeLocks))
	for _, lk := range s.writeLocks {
		if !filepath.IsAbs(lk.workspaceRoot) || !filepath.IsAbs(lk.worktreeKey) {
			return automation.Fail("unavailable", "Incomplete workspace write lock for turn "+lk.turnID)
		}
		scopes = append(scopes, devWriteScope{Root: lk.workspaceRoot, Key: lk.worktreeKey})
	}
	data, err := json.Marshal(scopes)
	if err != nil {
		return err
	}
	if err := config.AtomicFile(devWritePath(s.home), data, 0600); err != nil {
		return err
	}
	s.devWriteLocksDirty = false
	return nil
}

func (s *Service) tryPublishDevWriteLocksLocked() error {
	if _, dev := devnodes.Current(); !dev {
		return nil
	}
	unlock, err := devnodes.TryLockGroup()
	if err != nil {
		return err
	}
	defer unlock()
	return s.publishDevWriteLocksLocked()
}

// Startup and orderly shutdown must replace the whole snapshot. The mutex
// protects each snapshot, never the backoff between failed attempts.
func (s *Service) syncDevWriteLocks(ctx context.Context) error {
	_, err := devnodes.RetryGroup(ctx, func() (struct{}, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return struct{}{}, s.tryPublishDevWriteLocksLocked()
	})
	return err
}

func (s *Service) removeWriteLockLocked(turnID string) {
	if _, held := s.writeLocks[turnID]; !held {
		return
	}
	delete(s.writeLocks, turnID)
	if err := s.tryPublishDevWriteLocksLocked(); err != nil {
		// The previous file remains conservative. Republish the live locks
		// on the next maintenance pass even if no other writes are started.
		s.devWriteLocksDirty = true
		if err == devnodes.ErrGroupBusy {
			select {
			case s.devWriteLocksWake <- struct{}{}:
			default:
			}
			return
		}
		log.Printf("workers: failed to release development write lock for %s: %v", turnID, err)
	}
}

func (s *Service) retryDevWriteLocksLocked() (busy bool) {
	if s.devWriteLocksDirty {
		// Only a successful replacement clears the marker. The first
		// release failure is logged; don't repeat it every tick.
		return s.tryPublishDevWriteLocksLocked() == devnodes.ErrGroupBusy
	}
	return false
}
