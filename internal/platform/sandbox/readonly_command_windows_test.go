//go:build windows

package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func initTempGitRepo(t *testing.T, content, subject string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@asterhand.local"},
		{"config", "user.name", "Asterhand Test"},
		{"add", "."},
		{"commit", "-m", subject},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	return dir
}

func TestRunReadOnlyCommandEnforcesWriteRestrictionAndAllowsQueries(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repoA := initTempGitRepo(t, "A_L1\nA_L2\nA_L3_TOKEN\n", "RO_COMMIT_ALPHA")
	repoB := initTempGitRepo(t, "B_L1\nB_L2\nB_L3_CROSS\n", "RO_COMMIT_BETA")
	home := t.TempDir()

	// 1. Compound queries, git -C, pipes, cross-repo reads, and ephemeral temp writes succeed.
	res, err := RunReadOnlyCommand(context.Background(), ReadOnlyCommandSpec{
		Command: `git log -1 --oneline; git -C "` + filepath.ToSlash(repoB) + `" log -1 --oneline; ` +
			`Get-Content "` + filepath.Join(repoB, "sample.txt") + `" | Select-Object -Last 1; ` +
			`Set-Content -Path (Join-Path $env:TEMP "scratch.txt") -Value "TEMP_OK"; Get-Content (Join-Path $env:TEMP "scratch.txt")`,
		WorkspaceRoot: repoA,
		HomeRoot:      home,
		ExtraEnv: map[string]string{
			"GIT_OPTIONAL_LOCKS": "0",
			"GIT_CONFIG_COUNT":   "2",
			"GIT_CONFIG_KEY_0":   "safe.directory",
			"GIT_CONFIG_VALUE_0": filepath.ToSlash(repoA),
			"GIT_CONFIG_KEY_1":   "safe.directory",
			"GIT_CONFIG_VALUE_1": filepath.ToSlash(repoB),
		},
	})
	if err != nil {
		t.Fatalf("RunReadOnlyCommand query failed: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("expected exit 0, got %d output=%q", res.ExitCode, res.Output)
	}
	for _, want := range []string{"RO_COMMIT_ALPHA", "RO_COMMIT_BETA", "B_L3_CROSS", "TEMP_OK"} {
		if !strings.Contains(res.Output, want) {
			t.Fatalf("output missing %q: %q", want, res.Output)
		}
	}
	// Ephemeral temp directory must be removed after command exits.
	if entries, err := os.ReadDir(filepath.Join(home, "readonly-exec-temp")); err == nil && len(entries) != 0 {
		t.Fatalf("expected ephemeral readonly-exec-temp cleaned, found %d leftover entries", len(entries))
	}

	// 2. Writes to project root, existing file, .git metadata, and external repo are all blocked by Windows.
	origContent, err := os.ReadFile(filepath.Join(repoA, "sample.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		cmd       string
		checkPath string
		mustExist bool
	}{
		{"create_in_workspace", `Set-Content -Path "blocked.txt" -Value "hacked"`, filepath.Join(repoA, "blocked.txt"), false},
		{"overwrite_existing", `Set-Content -Path "sample.txt" -Value "corrupted"`, filepath.Join(repoA, "sample.txt"), true},
		{"write_git_metadata", `Add-Content -Path ".git\config" -Value "# hacked"`, filepath.Join(repoA, ".git", "config"), true},
		{"create_in_other_repo", `Set-Content -Path "` + filepath.Join(repoB, "blocked2.txt") + `" -Value "hacked"`, filepath.Join(repoB, "blocked2.txt"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := RunReadOnlyCommand(context.Background(), ReadOnlyCommandSpec{
				Command:       tc.cmd,
				WorkspaceRoot: repoA,
				HomeRoot:      home,
			})
			if err != nil {
				t.Fatalf("RunReadOnlyCommand unexpected host error: %v", err)
			}
			if r.ExitCode == 0 {
				t.Fatalf("expected Windows write denial (non-zero exit), got exit 0 output=%q", r.Output)
			}
			_, statErr := os.Stat(tc.checkPath)
			if !tc.mustExist && !os.IsNotExist(statErr) {
				t.Fatalf("forbidden file was created: %s", tc.checkPath)
			}
		})
	}
	afterContent, err := os.ReadFile(filepath.Join(repoA, "sample.txt"))
	if err != nil || string(afterContent) != string(origContent) {
		t.Fatalf("sample.txt modified under read-only token: %q", string(afterContent))
	}
}

func TestRunReadOnlyCommandGuardsElevationSensitivePathsACLAndCancel(t *testing.T) {
	ws := t.TempDir()
	home := t.TempDir()

	if _, err := RunReadOnlyCommand(context.Background(), ReadOnlyCommandSpec{
		Command:       "Start-Process notepad -Verb RunAs",
		WorkspaceRoot: ws,
		HomeRoot:      home,
	}); Code(err) != "elevation_verb_denied" {
		t.Fatalf("expected elevation_verb_denied, got %v", err)
	}

	if _, err := RunReadOnlyCommand(context.Background(), ReadOnlyCommandSpec{
		Command:       `Get-Content "` + filepath.Join(home, "node.json") + `"`,
		WorkspaceRoot: ws,
		HomeRoot:      home,
	}); Code(err) != "sensitive_path_denied" {
		t.Fatalf("expected sensitive_path_denied for HomeRoot, got %v", err)
	}

	if _, err := RunReadOnlyCommand(context.Background(), ReadOnlyCommandSpec{
		Command:       "Get-Location",
		WorkspaceRoot: ws,
		Workdir:       home,
		HomeRoot:      home,
	}); Code(err) != "sensitive_path_denied" {
		t.Fatalf("expected sensitive_path_denied for sensitive Workdir, got %v", err)
	}

	// Reject directories with Everyone write grant (unsafe for WRITE_RESTRICTED).
	worldDir := t.TempDir()
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(worldDir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.KeepAlive(sd)
	oldACL, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	newACL, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.FILE_GENERIC_WRITE,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.CONTAINER_INHERIT_ACE | windows.OBJECT_INHERIT_ACE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(everyone),
		},
	}}, oldACL)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.KeepAlive(newACL)
	if err := windows.SetNamedSecurityInfo(worldDir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, newACL, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := RunReadOnlyCommand(context.Background(), ReadOnlyCommandSpec{
		Command:       "Get-Location",
		WorkspaceRoot: worldDir,
		HomeRoot:      home,
	}); Code(err) != "readonly_acl_unsafe" {
		t.Fatalf("expected readonly_acl_unsafe on Everyone-writable dir, got %v", err)
	}

	verifyRunningCommandCancellation(t, ws, home)
}

func verifyRunningCommandCancellation(t *testing.T, ws, home string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := time.Now()
	done := make(chan struct{})
	var res ReadOnlyCommandResult
	var err error
	go func() {
		defer close(done)
		res, err = RunReadOnlyCommand(ctx, ReadOnlyCommandSpec{
			Command:       `[IO.File]::WriteAllText((Join-Path $env:TEMP 'started'), '1'); Start-Sleep -Seconds 30`,
			WorkspaceRoot: ws,
			HomeRoot:      home,
			Timeout:       10 * time.Second,
		})
	}()
	// Cancelling before ResumeThread exercises admission, not termination.
	// The child can write only in its invocation's temporary directory.
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(6 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-done:
			t.Fatalf("command returned before cancellation: %+v, %v", res, err)
		case <-deadline.C:
			cancel()
			<-done
			t.Fatal("command did not signal startup")
		case <-tick.C:
		}
		markers, globErr := filepath.Glob(filepath.Join(home, "readonly-exec-temp", "ro-*", "started"))
		if globErr == nil && len(markers) == 1 {
			break
		}
	}
	cancel()
	<-done
	if err != nil {
		t.Fatalf("unexpected error on cancelled run: %v", err)
	}
	if time.Since(start) > 6*time.Second {
		t.Fatalf("cancelled command took too long to terminate: %v", time.Since(start))
	}
	if res.ExitCode == 0 {
		t.Fatalf("expected non-zero exit on cancelled command, got 0")
	}
}

func TestRunReadOnlyCommandReportsOutputTruncation(t *testing.T) {
	ws := t.TempDir()
	home := t.TempDir()
	res, err := RunReadOnlyCommand(context.Background(), ReadOnlyCommandSpec{
		Command:       "Write-Output ('A'*80000); Write-Output 'ENDMARK'",
		WorkspaceRoot: ws,
		HomeRoot:      home,
	})
	if err != nil {
		t.Fatalf("RunReadOnlyCommand: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("expected exit 0, got %d output=%q", res.ExitCode, res.Output)
	}
	if strings.Contains(res.Output, "ENDMARK") {
		t.Fatalf("expected 80KB output to exceed 64KiB cap")
	}
	if !res.Truncated {
		t.Fatalf("expected Truncated=true when output exceeds MaxOutputBytes (got %d bytes, Truncated=false)", len(res.Output))
	}
}
