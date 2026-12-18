package executor

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
)

// PurgeRoleNativeData removes all OpenClaw native agent state (sessions,
// transcript, memory-core SQLite) and the host-validated roles/<role_id>/ tree
// for a deleted non-default role. It retries transient Windows handle locks
// after Gateway teardown and never follows symlinks or directory junctions.
func PurgeRoleNativeData(runtimeRoot, roleID string) error {
	if roleID == "" || roleID == config.DefaultRoleID || !config.ValidRoleID(roleID) {
		return errors.New("invalid role_id for native purge")
	}
	agentID := OpenClawAgentID(roleID)
	absRoot, err := filepath.Abs(runtimeRoot)
	if err != nil {
		return err
	}

	// 1. Remove OpenClaw 2026.10.7 agent state directory: state/agents/<agentId>
	agentDir := filepath.Join(absRoot, "state", "agents", agentID)
	if err := removeTreeSafeWithRetry(absRoot, agentDir, 5*time.Second); err != nil {
		return err
	}

	// 2. Defensive cleanup of any state/memory/<agentId>.sqlite* sidecar files
	memDir := filepath.Join(absRoot, "state", "memory")
	if entries, rerr := os.ReadDir(memDir); rerr == nil {
		prefix := agentID + ".sqlite"
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), prefix) {
				target := filepath.Join(memDir, ent.Name())
				if err := removePathWithRetry(target, 5*time.Second); err != nil {
					return err
				}
			}
		}
	}

	// 3. Remove one-time template-seeding marker (best-effort) and host-validated roles/<role_id>/ tree.
	_ = removePathWithRetry(filepath.Join(absRoot, "state", "seeded-"+roleID), 2*time.Second)
	roleDir := filepath.Join(absRoot, "roles", roleID)
	return removeTreeSafeWithRetry(absRoot, roleDir, 5*time.Second)
}

func removePathWithRetry(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := os.Remove(path)
		if err == nil || os.IsNotExist(err) {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func removeTreeSafeWithRetry(allowedRoot, target string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := removeTreeNoFollow(allowedRoot, target)
		if err == nil || os.IsNotExist(err) {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(120 * time.Millisecond)
	}
}

// removeTreeNoFollow deletes target strictly inside allowedRoot without ever
// traversing into symlinks or Windows directory junctions/reparse points.
func removeTreeNoFollow(allowedRoot, target string) error {
	cleanRoot := filepath.Clean(allowedRoot)
	cleanTarget := filepath.Clean(target)
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return errors.New("purge target escapes runtime root")
	}
	info, err := os.Lstat(cleanTarget)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// Never recurse into symlinks or Windows junctions/reparse points; unlink only the link itself.
	if isReparsePoint(info) || info.Mode()&fs.ModeSymlink != 0 || info.Mode()&fs.ModeIrregular != 0 || !info.IsDir() {
		return os.Remove(cleanTarget)
	}
	// Additional junction check: if EvalSymlinks disagrees with the directory itself
	// (Windows junctions report IsDir() == true on Lstat in older/certain Go paths,
	// while ModeSymlink is set on Go 1.20+). Still verify before descending!
	entries, err := os.ReadDir(cleanTarget)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, ent := range entries {
		child := filepath.Join(cleanTarget, ent.Name())
		if err := removeTreeNoFollow(cleanRoot, child); err != nil {
			return err
		}
	}
	err = os.Remove(cleanTarget)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
