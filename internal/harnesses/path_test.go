package harnesses

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
)

func createTestDirLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return
	} else if runtime.GOOS != "windows" {
		t.Fatalf("symlink %s -> %s failed: %v", link, target, err)
	}
	createTestJunction(t, target, link)
}

func createTestJunction(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("symlink %s -> %s failed: %v", link, target, err)
		}
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J %s -> %s failed: %v (%s)", link, target, err, string(out))
	}
}

func TestValidateWorkspacePathAllowsOnlyValidHarnessGitWorktrees(t *testing.T) {
	fakeHome := t.TempDir()
	isolatedTemp := filepath.Join(t.TempDir(), "isolated-tmp")
	if err := os.MkdirAll(isolatedTemp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMP", isolatedTemp)
	t.Setenv("TEMP", isolatedTemp)
	t.Setenv("TMPDIR", isolatedTemp)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("HOME", fakeHome)
	t.Setenv("LOCALAPPDATA", filepath.Join(fakeHome, "AppData", "Local"))
	t.Setenv("APPDATA", filepath.Join(fakeHome, "AppData", "Roaming"))
	nodeHome := filepath.Join(t.TempDir(), "node-home")
	if err := os.MkdirAll(nodeHome, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. All 5 whitelisted harness worktree containers allow real linked Git worktrees
	// (".git" file with gitdir:) and their subdirectories, plus ".git" directory worktrees.
	validWorktrees := []struct {
		name string
		rel  string
	}{
		{"antigravity_nested", filepath.Join(".gemini", "antigravity", "worktrees", "Asterhand", "feat-1")},
		{"gemini_direct", filepath.Join(".gemini", "worktrees", "wt-a")},
		{"codex_session", filepath.Join(".codex", "worktrees", "abc123", "Asterhand")},
		{"claude_wt", filepath.Join(".claude", "worktrees", "review-branch")},
		{"dsh_wt", filepath.Join(".dsh", "worktrees", "wt-dsh")},
	}
	for i, tc := range validWorktrees {
		wtDir := filepath.Join(fakeHome, tc.rel)
		subDir := filepath.Join(wtDir, "internal", "pkg")
		if err := os.MkdirAll(subDir, 0o700); err != nil {
			t.Fatalf("%s mkdir: %v", tc.name, err)
		}
		if i == len(validWorktrees)-1 {
			if err := os.MkdirAll(filepath.Join(wtDir, ".git"), 0o700); err != nil {
				t.Fatalf("%s git dir: %v", tc.name, err)
			}
		} else {
			if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: F:/repo/.git/worktrees/x\n"), 0o600); err != nil {
				t.Fatalf("%s git file: %v", tc.name, err)
			}
		}
		if _, err := ValidateWorkspacePath(wtDir, nodeHome); err != nil {
			t.Fatalf("%s expected valid worktree %s allowed, got %v", tc.name, wtDir, err)
		}
		if _, err := ValidateWorkspacePath(subDir, nodeHome); err != nil {
			t.Fatalf("%s expected subdir %s allowed, got %v", tc.name, subDir, err)
		}
		if !IsAllowedHarnessWorktreePath(wtDir) || !IsAllowedHarnessWorktreePath(subDir) {
			t.Fatalf("%s expected IsAllowedHarnessWorktreePath=true for %s", tc.name, wtDir)
		}
	}

	// 2. Reject container roots, grouping parent folders without .git, fake .git files,
	// and non-worktree directories inside harness config homes.
	rejectedRelDirs := []struct {
		name  string
		rel   string
		setup func(dir string)
	}{
		{"antigravity_worktrees_root", filepath.Join(".gemini", "antigravity", "worktrees"), nil},
		{"antigravity_repo_group_parent", filepath.Join(".gemini", "antigravity", "worktrees", "Asterhand"), nil},
		{"codex_worktrees_root", filepath.Join(".codex", "worktrees"), nil},
		{"codex_hash_parent", filepath.Join(".codex", "worktrees", "abc123"), nil},
		{"claude_worktrees_root", filepath.Join(".claude", "worktrees"), nil},
		{"non_git_dir_in_worktrees", filepath.Join(".gemini", "antigravity", "worktrees", "plain-dir"), nil},
		{"fake_git_file_without_gitdir", filepath.Join(".codex", "worktrees", "fake-wt"), func(dir string) {
			_ = os.WriteFile(filepath.Join(dir, ".git"), []byte("not-a-gitdir-pointer\n"), 0o600)
		}},
		{"gemini_config_dir", filepath.Join(".gemini", "config"), nil},
		{"gemini_brain_dir", filepath.Join(".gemini", "antigravity", "brain", "conv-1"), nil},
		{"codex_sessions_dir", filepath.Join(".codex", "sessions", "2026"), nil},
		{"claude_projects_dir", filepath.Join(".claude", "projects", "proj-1"), nil},
		{"dsh_config_dir", filepath.Join(".dsh", "profiles"), nil},
		{"ssh_dir", ".ssh", nil},
		{"aws_dir", ".aws", nil},
	}
	for _, tc := range rejectedRelDirs {
		dir := filepath.Join(fakeHome, tc.rel)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("%s mkdir: %v", tc.name, err)
		}
		if tc.setup != nil {
			tc.setup(dir)
		}
		if _, err := ValidateWorkspacePath(dir, nodeHome); err == nil {
			t.Fatalf("%s expected %s to be rejected by ValidateWorkspacePath", tc.name, dir)
		}
		if IsAllowedHarnessWorktreePath(dir) {
			t.Fatalf("%s expected IsAllowedHarnessWorktreePath=false for %s", tc.name, dir)
		}
	}

	// 3. Reject a symlink/junction inside a valid worktree that points to ~/.gemini/config.
	escapeLink := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "Asterhand", "feat-1", "escape-link")
	geminiConfig := filepath.Join(fakeHome, ".gemini", "config")
	createTestDirLink(t, geminiConfig, escapeLink)
	if _, err := ValidateWorkspacePath(escapeLink, nodeHome); err == nil {
		t.Fatalf("expected symlink/junction escaping worktree into ~/.gemini/config to be rejected")
	}
	if IsAllowedHarnessWorktreePath(escapeLink) {
		t.Fatalf("expected IsAllowedHarnessWorktreePath=false for escaping symlink/junction")
	}

	// 4. Reject symlink/junction .git marker inside a worktree candidate.
	symlinkGitDir := filepath.Join(fakeHome, ".claude", "worktrees", "sym-git-wt")
	if err := os.MkdirAll(symlinkGitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	realGitFile := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "Asterhand", "feat-1", ".git")
	gitMarkerLink := filepath.Join(symlinkGitDir, ".git")
	if err := os.Symlink(realGitFile, gitMarkerLink); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatalf("symlink .git marker failed: %v", err)
		}
		realGitDir := filepath.Join(t.TempDir(), "external-git-dir")
		if mkErr := os.MkdirAll(realGitDir, 0o700); mkErr != nil {
			t.Fatal(mkErr)
		}
		createTestDirLink(t, realGitDir, gitMarkerLink)
	}
	if _, err := ValidateWorkspacePath(symlinkGitDir, nodeHome); err == nil {
		t.Fatalf("expected symlink/junction .git marker to be rejected")
	}
	if IsAllowedHarnessWorktreePath(symlinkGitDir) {
		t.Fatalf("expected IsAllowedHarnessWorktreePath=false for symlink/junction .git marker")
	}

	// 5. Reject a container symlink/junction redirecting worktrees into ~/.gemini/config.
	redirectHome := filepath.Join(t.TempDir(), "redirect-home")
	if err := os.MkdirAll(filepath.Join(redirectHome, ".gemini", "config", "hidden-wt"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(redirectHome, ".gemini", "config", "hidden-wt", ".git"), []byte("gitdir: F:/repo/.git/worktrees/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", redirectHome)
	t.Setenv("HOME", redirectHome)
	t.Setenv("LOCALAPPDATA", filepath.Join(redirectHome, "AppData", "Local"))
	t.Setenv("APPDATA", filepath.Join(redirectHome, "AppData", "Roaming"))
	createTestDirLink(t, filepath.Join(redirectHome, ".gemini", "config"), filepath.Join(redirectHome, ".gemini", "worktrees"))
	redirectedTarget := filepath.Join(redirectHome, ".gemini", "worktrees", "hidden-wt")
	if _, err := ValidateWorkspacePath(redirectedTarget, nodeHome); err == nil {
		t.Fatalf("expected redirected container symlink/junction into ~/.gemini/config to be rejected")
	}
	if IsAllowedHarnessWorktreePath(redirectedTarget) {
		t.Fatalf("expected IsAllowedHarnessWorktreePath=false for redirected container")
	}

	// 6. Protect relocated sensitive user dirs via symlink/junction:
	//    6a) ~/.gemini -> relocated-dir: direct access to relocated-dir/config must be rejected.
	//    6b) ~/.gemini/config -> relocated-config (including into TEMP): access via ~/.gemini/config must be rejected.
	relocHome := filepath.Join(t.TempDir(), "reloc-home")
	relocGeminiTarget := filepath.Join(t.TempDir(), "external-gemini-store")
	if err := os.MkdirAll(filepath.Join(relocHome, ".gemini", "antigravity", "worktrees", "Repo", "wt-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(relocGeminiTarget, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", relocHome)
	t.Setenv("HOME", relocHome)
	t.Setenv("LOCALAPPDATA", filepath.Join(relocHome, "AppData", "Local"))
	t.Setenv("APPDATA", filepath.Join(relocHome, "AppData", "Roaming"))
	// 6b first: ~/.gemini is real, ~/.gemini/config points into isolatedTemp.
	relocCfgTarget := filepath.Join(isolatedTemp, "reloc-cfg-in-temp")
	if err := os.MkdirAll(relocCfgTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	createTestDirLink(t, relocCfgTarget, filepath.Join(relocHome, ".gemini", "config"))
	if _, err := ValidateWorkspacePath(filepath.Join(relocHome, ".gemini", "config"), nodeHome); err == nil {
		t.Fatalf("expected junctioned ~/.gemini/config -> TEMP dir to be rejected")
	}
	// 6a: whole ~/.gemini2/.gemini (using fresh home) points to relocGeminiTarget.
	relocHome2 := filepath.Join(t.TempDir(), "reloc-home2")
	if err := os.MkdirAll(relocHome2, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", relocHome2)
	t.Setenv("HOME", relocHome2)
	createTestDirLink(t, relocGeminiTarget, filepath.Join(relocHome2, ".gemini"))
	if _, err := ValidateWorkspacePath(filepath.Join(relocGeminiTarget, "config"), nodeHome); err == nil {
		t.Fatalf("expected direct access to relocated ~/.gemini target (%s) to be rejected", relocGeminiTarget)
	}

	// 6c: non-temp dev junction pointing into this user's %LOCALAPPDATA%\Temp\scratch
	// must be allowed when rawPath is outside AppData/sensitive roots, while non-Temp
	// AppData\Local subdirs remain blocked.
	devScratchParent := t.TempDir()
	localTempRoot := filepath.Join(relocHome2, "AppData", "Local", "Temp")
	localTempScratch := filepath.Join(localTempRoot, "scratch")
	nonTempLocalData := filepath.Join(relocHome2, "AppData", "Local", "SecretApp")
	for _, d := range []string{localTempScratch, nonTempLocalData} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LOCALAPPDATA", filepath.Join(relocHome2, "AppData", "Local"))
	t.Setenv("APPDATA", filepath.Join(relocHome2, "AppData", "Roaming"))
	t.Setenv("TMP", localTempRoot)
	t.Setenv("TEMP", localTempRoot)
	t.Setenv("TMPDIR", localTempRoot)
	devScratch := filepath.Join(devScratchParent, "dev-scratch-link")
	createTestJunction(t, localTempScratch, devScratch)
	if _, err := ValidateWorkspacePath(devScratch, nodeHome); err != nil {
		t.Fatalf("expected non-sensitive dev junction into AppData\\Local\\Temp subdir to be allowed, got %v", err)
	}
	if _, err := ValidateWorkspacePath(nonTempLocalData, nodeHome); err == nil {
		t.Fatalf("expected non-Temp AppData\\Local subdir to remain rejected")
	}

	// 7. WorkspaceIDMatchesRoot preserves Windows legacy junction-rooted worker IDs.
	realWS := filepath.Join(t.TempDir(), "real-ws")
	linkWS := filepath.Join(t.TempDir(), "link-ws")
	if err := os.MkdirAll(realWS, 0o700); err != nil {
		t.Fatal(err)
	}
	createTestJunction(t, realWS, linkWS)
	canonLinkWS, err := CanonicalPath(linkWS)
	if err != nil {
		t.Fatalf("CanonicalPath(%s): %v", linkWS, err)
	}
	legacyLinkWS, err := LegacyCanonicalPath(linkWS)
	if err != nil {
		t.Fatalf("LegacyCanonicalPath(%s): %v", linkWS, err)
	}
	if runtime.GOOS == "windows" && DeriveWorkspaceID(legacyLinkWS) == DeriveWorkspaceID(canonLinkWS) {
		t.Fatalf("expected Windows junction legacy ID (%s) to differ from canonical ID (%s)", legacyLinkWS, canonLinkWS)
	}
	if !WorkspaceIDMatchesRoot(DeriveWorkspaceID(legacyLinkWS), linkWS, DeriveWorkspaceID(canonLinkWS)) {
		t.Fatalf("expected legacy junction WorkspaceID to match new canonical WorkspaceID")
	}
}

func TestHarnessWorktreeContainersFollowPrivatedirs(t *testing.T) {
	containers := harnessWorktreeContainers()
	if !slices.Contains(containers, filepath.Join(".gemini", "antigravity", "worktrees")) {
		t.Fatalf("missing antigravity worktree container in %v", containers)
	}
	for _, home := range privatedirs.HarnessHomes() {
		want := filepath.Join(home, "worktrees")
		if !slices.Contains(containers, want) {
			t.Fatalf("missing container %q derived from privatedirs.HarnessHomes() in %v", want, containers)
		}
		if !hasHarnessWorktreeAncestor(filepath.Join("repo", home, "worktrees", "feat")) {
			t.Fatalf("expected hasHarnessWorktreeAncestor true for %s/worktrees/feat", home)
		}
		if !hasHarnessWorktreeAncestor(filepath.Join("repo", home, "worktrees", "grp", "feat")) {
			t.Fatalf("expected hasHarnessWorktreeAncestor true for %s/worktrees/grp/feat", home)
		}
	}
	if !hasHarnessWorktreeAncestor(filepath.Join("repo", ".gemini", "antigravity", "worktrees", "grp", "feat")) {
		t.Fatal("expected hasHarnessWorktreeAncestor true for .gemini/antigravity/worktrees")
	}
	if hasHarnessWorktreeAncestor(filepath.Join("repo", ".unknown", "worktrees", "feat")) {
		t.Fatal("expected unknown hidden dir not treated as harness worktree ancestor")
	}
}
