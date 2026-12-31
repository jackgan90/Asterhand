package workers

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestReadOnlyGitEnvPreservesExistingAndHandlesMalformedCount(t *testing.T) {
	base := []string{"PATH=C:\\Windows", "GIT_OPTIONAL_LOCKS=1", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=alice"}
	got := appendReadOnlyGitEnv(base, `F:\Repo\Demo`)
	for _, want := range []string{
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=user.name",
		"GIT_CONFIG_VALUE_0=alice",
		"GIT_CONFIG_KEY_1=safe.directory",
		"GIT_CONFIG_VALUE_1=F:/Repo/Demo",
	} {
		if !slices.Contains(got, want) {
			t.Fatalf("missing %q in %v", want, got)
		}
	}
	if slices.Contains(got, "GIT_OPTIONAL_LOCKS=1") {
		t.Fatalf("old GIT_OPTIONAL_LOCKS not replaced: %v", got)
	}

	malformed := appendReadOnlyGitEnv([]string{"GIT_CONFIG_COUNT=bad"}, `F:\Repo\Demo`)
	if slices.Contains(malformed, "GIT_CONFIG_KEY_0=safe.directory") {
		t.Fatalf("must not append safe.directory on malformed GIT_CONFIG_COUNT: %v", malformed)
	}

	// Writable mode must not modify env.
	writable := applyReadOnlyGitEnv(harnesses.AccessWorkspaceWrite, `F:\Repo\Demo`, t.TempDir(), base)
	if !slices.Equal(writable, base) {
		t.Fatalf("workspace_write env mutated: %v", writable)
	}
}

func TestLiteralGitDirAndTrustedRoot(t *testing.T) {
	for _, bad := range []string{"", " F:/repo", "F:/repo/../other", "F:/repo/*", "F:/repo;cmd", `F:\PROJEC~1\repo`, `\\server\share`} {
		if literalGitDir(bad) {
			t.Errorf("expected literalGitDir(%q) = false", bad)
		}
	}
	if !literalGitDir(`F:\Projects\My Repo`) {
		t.Fatal("expected spaced normal path allowed")
	}

	if runtime.GOOS != "windows" {
		return
	}
	rawRoot := t.TempDir()
	nodeHome := t.TempDir()
	// Match worker admission: the runner's temp directory may use an 8.3 alias.
	root, err := harnesses.ValidateWorkspacePath(rawRoot, nodeHome)
	if err != nil {
		t.Fatalf("validate workspace %q: %v", rawRoot, err)
	}
	gitDir := filepath.Join(root, ".git")
	if err := os.MkdirAll(gitDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"config", "HEAD"} {
		if err := os.WriteFile(filepath.Join(gitDir, f), []byte("test\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	got := trustedReadOnlyGitRoot(root, nodeHome)
	if got == "" || !harnesses.SamePath(got, root) {
		t.Fatalf("expected trusted root %q, got %q", root, got)
	}
	nested := filepath.Join(root, "src", "pkg")
	if err := os.MkdirAll(nested, 0755); err != nil {
		t.Fatal(err)
	}
	gotNested := trustedReadOnlyGitRoot(nested, nodeHome)
	if gotNested == "" || !harnesses.SamePath(gotNested, root) {
		t.Fatalf("expected nested subdir %q to resolve to repo root %q, got %q", nested, root, gotNested)
	}
	extra := readOnlyGitExtraEnv(nested, nodeHome)
	if extra["GIT_OPTIONAL_LOCKS"] != "0" || extra["GIT_CONFIG_KEY_0"] != "safe.directory" || extra["GIT_CONFIG_VALUE_0"] != filepath.ToSlash(gotNested) {
		t.Fatalf("unexpected nested readOnlyGitExtraEnv: %v", extra)
	}

	// Linked worktree (.git is a file, not a directory) and its nested subdir must not be auto-trusted.
	wt := filepath.Join(root, "linked-wt")
	wtSub := filepath.Join(wt, "sub")
	if err := os.MkdirAll(wtSub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitDir+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if gotWT := trustedReadOnlyGitRoot(wt, nodeHome); gotWT != "" {
		t.Fatalf("linked worktree must not be auto-trusted, got %q", gotWT)
	}
	if gotWTSub := trustedReadOnlyGitRoot(wtSub, nodeHome); gotWTSub != "" {
		t.Fatalf("subdir inside linked worktree must not climb past .git file to outer repo, got %q", gotWTSub)
	}
}

func TestCaptureVCSSnapshotPreservesGitIndexOnMtimeChange(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	ws := t.TempDir()
	run := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = ws
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	file := filepath.Join(ws, "sample.txt")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "sample.txt")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-m", "fixture")

	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	idx := filepath.Join(ws, ".git", "index")
	before, err := os.ReadFile(idx)
	if err != nil {
		t.Fatal(err)
	}
	snap := CaptureVCSSnapshot(context.Background(), ws)
	if snap.VCS != "git" || snap.DirtyBaseline {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	after, err := os.ReadFile(idx)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("CaptureVCSSnapshot modified .git/index on mtime-only change")
	}
}
