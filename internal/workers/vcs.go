package workers

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// CaptureVCSSnapshot inspects the current worktree state non-destructively.
// Non-Git directories cleanly return VCS="none". Results always mark
// ExternalChangesPossible=true because the user or native IDE shares the tree.
func CaptureVCSSnapshot(ctx context.Context, dir string) *VCSSnapshot {
	_, isGit := harnesses.WorktreeKey(dir)
	if !isGit {
		return &VCSSnapshot{VCS: "none", ExternalChangesPossible: true}
	}
	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	snap := &VCSSnapshot{VCS: "git", ExternalChangesPossible: true}
	if head, err := runGit(qCtx, dir, "rev-parse", "--short", "HEAD"); err == nil {
		snap.HeadCommit = strings.TrimSpace(head)
	}
	if branch, err := runGit(qCtx, dir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		snap.Branch = strings.TrimSpace(branch)
	}
	porcelain, err := runGit(qCtx, dir, "status", "--porcelain=v1")
	if err != nil {
		return snap
	}
	for _, line := range strings.Split(porcelain, "\n") {
		line = strings.TrimRight(line, "\r")
		if len(line) < 3 {
			continue
		}
		x, y := line[0], line[1]
		file := strings.TrimSpace(line[3:])
		if x == '?' && y == '?' {
			snap.UntrackedCount++
		} else {
			if x != ' ' && x != '?' {
				snap.StagedCount++
			}
			if y != ' ' && y != '?' {
				snap.UnstagedCount++
			}
		}
		if isCollapsedPorcelainDir(file) {
			snap.ChangedCountLowerBound = true
		}
		snap.ChangedCount++
		if len(snap.ChangedFiles) < 32 {
			snap.ChangedFiles = append(snap.ChangedFiles, file)
		}
	}
	snap.DirtyBaseline = snap.StagedCount > 0 || snap.UnstagedCount > 0 || snap.UntrackedCount > 0
	return snap
}

// isCollapsedPorcelainDir reports whether a git status --porcelain=v1 entry is
// a collapsed untracked directory (either unquoted "dir/" or C-quoted "\"dir/\"").
func isCollapsedPorcelainDir(entry string) bool {
	if strings.HasSuffix(entry, "/") {
		return true
	}
	return len(entry) >= 3 && entry[0] == '"' && strings.HasSuffix(entry, `/"`)
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = withGitOptionalLocksDisabled(os.Environ())
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

func withGitOptionalLocksDisabled(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if k, _, ok := strings.Cut(entry, "="); ok && strings.EqualFold(k, "GIT_OPTIONAL_LOCKS") {
			continue
		}
		out = append(out, entry)
	}
	return append(out, "GIT_OPTIONAL_LOCKS=0")
}
