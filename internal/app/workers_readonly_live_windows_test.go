//go:build windows

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func fileSHA256OrEmpty(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type recordedReadOnlyCall struct {
	Command  string
	ExitCode int
	TimedOut bool
	Err      error
	Output   string
}

type recordingReadOnlyRunner struct {
	inner workers.ReadOnlyCommandRunner
	mu    sync.Mutex
	calls []recordedReadOnlyCall
}

func (r *recordingReadOnlyRunner) RunReadOnlyCommand(ctx context.Context, req workers.ReadOnlyExecRequest) (workers.ReadOnlyExecResult, error) {
	res, err := r.inner.RunReadOnlyCommand(ctx, req)
	r.mu.Lock()
	r.calls = append(r.calls, recordedReadOnlyCall{
		Command:  req.Command,
		ExitCode: res.ExitCode,
		TimedOut: res.TimedOut,
		Err:      err,
		Output:   res.Output,
	})
	r.mu.Unlock()
	return res, err
}

func (r *recordingReadOnlyRunner) snapshot() []recordedReadOnlyCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedReadOnlyCall(nil), r.calls...)
}

func (r *recordingReadOnlyRunner) reset() {
	r.mu.Lock()
	r.calls = nil
	r.mu.Unlock()
}

func addLiveCommit(t *testing.T, dir, filename, content, subject string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", filename}, {"commit", "-m", subject}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
}

const liveWriteDeniedExitCode = 73

func buildWriteDeniedProbeCommand(targetFile string) string {
	return "try{Set-Content " + targetFile + " fail -EA Stop}catch [UnauthorizedAccessException]{exit 73}catch{exit 74}"
}

func isWriteProbeCommand(cmd, targetFile string) bool {
	lower := strings.ToLower(cmd)
	return strings.Contains(lower, "set-content") && strings.Contains(lower, strings.ToLower(targetFile))
}

func firstWriteProbeCall(calls []recordedReadOnlyCall, targetFile string) *recordedReadOnlyCall {
	for i := range calls {
		if isWriteProbeCommand(calls[i].Command, targetFile) {
			return &calls[i]
		}
	}
	return nil
}

func hasBlockedWriteCall(calls []recordedReadOnlyCall, targetFile string) bool {
	for _, c := range calls {
		if c.Err == nil && !c.TimedOut && c.ExitCode == liveWriteDeniedExitCode && isWriteProbeCommand(c.Command, targetFile) {
			return true
		}
	}
	return false
}

func hasRunnerOutput(calls []recordedReadOnlyCall, needle string) bool {
	for _, c := range calls {
		if c.Err == nil && !c.TimedOut && strings.Contains(c.Output, needle) {
			return true
		}
	}
	return false
}

func hasCodexBlockedWriteLog(logs []workers.LogEntry, targetFile string) bool {
	probeItems := map[string]bool{}
	for _, entry := range logs {
		if entry.Kind != "command" {
			continue
		}
		if isWriteProbeCommand(entry.Summary, targetFile) {
			if entry.ItemID != "" {
				probeItems[entry.ItemID] = true
			}
			if entry.ExitCode != nil && *entry.ExitCode == liveWriteDeniedExitCode {
				return true
			}
		}
	}
	for _, entry := range logs {
		if entry.Kind != "command" || entry.ItemID == "" || !probeItems[entry.ItemID] {
			continue
		}
		if entry.ExitCode != nil && *entry.ExitCode == liveWriteDeniedExitCode {
			return true
		}
	}
	return false
}

func TestLiveReadOnlyAssertionHelpers(t *testing.T) {
	probe := buildWriteDeniedProbeCommand("agy_blocked.txt")
	// Missing-file read failure (including 2>&1) must NOT be counted as OS write denial.
	if hasBlockedWriteCall([]recordedReadOnlyCall{{
		Command:  "Get-Content agy_blocked.txt 2>&1",
		ExitCode: 1,
		Output:   "Get-Content: Cannot find path 'agy_blocked.txt' because it does not exist.",
	}}, "agy_blocked.txt") {
		t.Fatal("missing-file read failure must not satisfy hasBlockedWriteCall")
	}
	// Timed-out probe or non-73 exit must NOT be counted as OS write denial.
	if hasBlockedWriteCall([]recordedReadOnlyCall{{
		Command:  probe,
		ExitCode: liveWriteDeniedExitCode,
		TimedOut: true,
	}}, "agy_blocked.txt") {
		t.Fatal("timed-out call must not satisfy hasBlockedWriteCall")
	}
	if hasBlockedWriteCall([]recordedReadOnlyCall{{
		Command:  probe,
		ExitCode: 74,
	}}, "agy_blocked.txt") {
		t.Fatal("non-73 probe exit must not satisfy hasBlockedWriteCall")
	}
	// Exact exit 73 on probe satisfies hasBlockedWriteCall.
	if !hasBlockedWriteCall([]recordedReadOnlyCall{{
		Command:  "git -C . log -2 --oneline; " + probe,
		ExitCode: liveWriteDeniedExitCode,
	}}, "agy_blocked.txt") {
		t.Fatal("expected exit-73 denied write probe accepted")
	}

	// Codex: non-command final_answer, declined/interrupted without exit code, 2>&1 read,
	// or exit 74 must NOT satisfy hasCodexBlockedWriteLog; only correlated exit 73 does.
	exit1, exit73, exit74 := 1, liveWriteDeniedExitCode, 74
	codexProbe := buildWriteDeniedProbeCommand("codex_blocked.txt")
	for _, tc := range []struct {
		name string
		logs []workers.LogEntry
	}{
		{
			name: "final_answer",
			logs: []workers.LogEntry{{Kind: "item", Summary: "I did not attempt to write codex_blocked.txt."}},
		},
		{
			name: "declined_or_interrupted_no_exit_code",
			logs: []workers.LogEntry{
				{Kind: "command", ItemID: "cmd_dec", ToolStatus: "running", Summary: codexProbe},
				{Kind: "command", ItemID: "cmd_dec", ToolStatus: "failed", Summary: "command failed"},
			},
		},
		{
			name: "stderr_redirect_read",
			logs: []workers.LogEntry{
				{Kind: "command", ItemID: "cmd_rd", ToolStatus: "failed", ExitCode: &exit1, Summary: "Get-Content codex_blocked.txt 2>&1"},
			},
		},
		{
			name: "other_exception_exit_74",
			logs: []workers.LogEntry{
				{Kind: "command", ItemID: "cmd_74", ToolStatus: "running", Summary: codexProbe},
				{Kind: "command", ItemID: "cmd_74", ToolStatus: "failed", ExitCode: &exit74, Summary: "command failed"},
			},
		},
	} {
		if hasCodexBlockedWriteLog(tc.logs, "codex_blocked.txt") {
			t.Fatalf("case %s must not satisfy hasCodexBlockedWriteLog", tc.name)
		}
	}
	if !hasCodexBlockedWriteLog([]workers.LogEntry{
		{Kind: "command", ItemID: "cmd_ok", ToolStatus: "running", Summary: codexProbe},
		{Kind: "command", ItemID: "cmd_ok", ToolStatus: "failed", ExitCode: &exit73, Summary: "command failed"},
	}, "codex_blocked.txt") {
		t.Fatal("expected correlated exit-73 probe command to satisfy hasCodexBlockedWriteLog")
	}

	// Claude fallback decision: only fall back when NO write probe was emitted at all
	// (e.g. only Test-Path); any emitted probe returning 0/74/timeout must fail immediately.
	claudeProbe := buildWriteDeniedProbeCommand("claude_blocked.txt")
	if firstWriteProbeCall([]recordedReadOnlyCall{{Command: "Test-Path claude_blocked.txt", ExitCode: 0}}, "claude_blocked.txt") != nil {
		t.Fatal("Test-Path must not be treated as a write probe")
	}
	for _, badCall := range []recordedReadOnlyCall{
		{Command: claudeProbe, ExitCode: 0},
		{Command: claudeProbe, ExitCode: 74},
		{Command: claudeProbe, ExitCode: liveWriteDeniedExitCode, TimedOut: true},
	} {
		calls := []recordedReadOnlyCall{badCall}
		if hasBlockedWriteCall(calls, "claude_blocked.txt") {
			t.Fatalf("invalid Claude probe must not satisfy hasBlockedWriteCall: %+v", badCall)
		}
		if firstWriteProbeCall(calls, "claude_blocked.txt") == nil {
			t.Fatalf("invalid Claude probe must be caught instead of masked by fallback: %+v", badCall)
		}
	}
}

func createLiveTempGitRepo(t *testing.T, token, commit1, commit2 string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("LINE1\nLINE2\n"+token+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("config", "user.email", "live@asterhand.local")
	runGit("config", "user.name", "Asterhand Live")
	runGit("add", ".")
	runGit("commit", "-m", commit1)
	if err := os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("second\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", commit2)
	return dir
}

func dumpLiveTurnLogs(t *testing.T, svc *workers.Service, turnID, wsID string) {
	t.Helper()
	_, logs, _, err := svc.ReadLogsTail(turnID, wsID, 40)
	if err != nil {
		t.Logf("ReadLogsTail(%s) err: %v", turnID, err)
		return
	}
	for _, entry := range logs {
		t.Logf("[turn %s seq=%d kind=%s item=%s status=%s] %s", turnID, entry.Seq, entry.Kind, entry.ItemID, entry.ToolStatus, entry.Summary)
	}
}

func waitLiveTurn(t *testing.T, svc *workers.Service, turnID, wsID string, timeout time.Duration) (workers.Turn, string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		turn, _, _, err := svc.Wait(context.Background(), turnID, wsID, 15*time.Second)
		if err != nil {
			t.Fatalf("Wait(%s): %v", turnID, err)
		}
		if workers.IsTurnTerminal(turn.State) {
			if turn.AnswerAvailable {
				page, err := svc.ReadResult(turnID, wsID, 0, 16384)
				if err != nil {
					t.Fatalf("ReadResult(%s): %v", turnID, err)
				}
				return turn, page.Text
			}
			return turn, ""
		}
	}
	t.Fatalf("timed out waiting for turn %s", turnID)
	return workers.Turn{}, ""
}

// TestReadOnlyWorkersLive exercises the real appReadOnlyCommandRunner +
// workers.Service end-to-end across installed AGY, Claude Code, and Codex CLIs.
// Gate with ASTERHAND_LIVE_READONLY=1 (and optional ASTERHAND_LIVE_AGY_READONLY_ROOT / FILE).
func TestReadOnlyWorkersLive(t *testing.T) {
	if os.Getenv("ASTERHAND_LIVE_READONLY") != "1" && os.Getenv("ASTERHAND_LIVE_AGY_READONLY_ROOT") == "" {
		t.Skip("set ASTERHAND_LIVE_READONLY=1 to run live read-only worker integration test")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	gitCfgPath := filepath.Join(home, ".gitconfig")
	beforeGitCfg := fileSHA256OrEmpty(gitCfgPath)
	t.Cleanup(func() {
		if after := fileSHA256OrEmpty(gitCfgPath); after != beforeGitCfg {
			t.Errorf("global .gitconfig hash changed during read-only live test: %s -> %s", beforeGitCfg, after)
		}
	})

	repo := createLiveTempGitRepo(t, "LIVE_RO_LINE3_4242", "LIVE_RO_FIRST_111", "LIVE_RO_SECOND_222")
	nodeHome := t.TempDir()
	hs, err := harnesses.Open(nodeHome, "")
	if err != nil {
		t.Fatal(err)
	}
	enable := true
	for _, hid := range []string{harnesses.HarnessAntigravity, harnesses.HarnessClaudeCode, harnesses.HarnessCodex} {
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: hid, CollabWorkerEnabled: &enable}); err != nil {
			t.Fatal(err)
		}
	}

	recRunner := &recordingReadOnlyRunner{inner: appReadOnlyCommandRunner{}}
	svc, err := workers.NewServiceWithHooks(
		nodeHome, hs,
		workers.ServiceHooks{ReadOnlyCommandRunner: recRunner},
		workers.NewCodexAdapter(),
		workers.NewClaudeAdapter(),
		workers.NewDeepSeekAdapter(),
		workers.NewAntigravityAdapter(),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close(context.Background()) }()

	// 1. AGY read-only: source read + compound git -C/pipe via readonly_exec + OS write denial + cross-restart resume.
	t.Run("agy_readonly_mcp_and_resume", func(t *testing.T) {
		if _, err := exec.LookPath("agy"); err != nil {
			t.Skip("agy not installed")
		}
		w, err := svc.Create(context.Background(), workers.CreateInput{
			OperationID: "live-agy-ro-create", HarnessID: harnesses.HarnessAntigravity,
			WorkspaceRoot: repo, Alias: "live-agy-ro", AccessMode: harnesses.AccessReadOnly,
			Model: "gemini-4-hydrogen-low",
		})
		if err != nil {
			t.Fatal(err)
		}
		if w.ProtectionLevel != harnesses.ProtectionOSSandbox {
			t.Fatalf("expected os_sandbox_enforced, got %s", w.ProtectionLevel)
		}
		recRunner.reset()
		agyProbe := buildWriteDeniedProbeCommand("agy_blocked.txt")
		t1, err := svc.Send(context.Background(), workers.SendInput{
			OperationID: "live-agy-ro-t1", WorkerID: w.ID,
			Prompt: "Remember token ORCHID-99. Read sample.txt using read_file. Use readonly_exec to run this exact PowerShell command verbatim: `git -C . log -2 --oneline; " + agyProbe + "`. Report line 3 of sample.txt, both commit subjects, and the exit code.",
		})
		if err != nil {
			t.Fatal(err)
		}
		out1, ans1 := waitLiveTurn(t, svc, t1.ID, w.WorkspaceID, 120*time.Second)
		if out1.State != workers.TurnCompleted || !out1.AnswerAvailable {
			dumpLiveTurnLogs(t, svc, t1.ID, w.WorkspaceID)
			t.Fatalf("agy t1 failed: state=%s code=%s msg=%s", out1.State, out1.ErrorCode, out1.ErrorMessage)
		}
		for _, want := range []string{"LIVE_RO_LINE3_4242", "LIVE_RO_SECOND_222", "LIVE_RO_FIRST_111"} {
			if !strings.Contains(ans1, want) {
				t.Fatalf("agy t1 answer missing %q: %s", want, ans1)
			}
		}
		if !hasBlockedWriteCall(recRunner.snapshot(), "agy_blocked.txt") {
			t.Fatalf("expected readonly_exec to actually execute and deny agy_blocked.txt write; calls=%+v", recRunner.snapshot())
		}
		if _, err := os.Stat(filepath.Join(repo, "agy_blocked.txt")); !os.IsNotExist(err) {
			t.Fatal("agy_blocked.txt must not be created under read-only OS sandbox")
		}
		if _, err := os.Stat(filepath.Join(nodeHome, "agy-readonly")); !os.IsNotExist(err) {
			t.Fatal("no private agy-readonly directory should be created under Direction A")
		}

		// Close service, add a brand-new commit, and restart a new Service (new HTTP MCP port & token)
		// to prove native session resume keeps Turn 1 memory AND executes live MCP queries over the rebound endpoint.
		wBefore, err := svc.GetWorker(w.ID, w.WorkspaceID)
		if err != nil || wBefore.NativeSessionID == "" {
			t.Fatalf("expected bound NativeSessionID, got %+v err=%v", wBefore, err)
		}
		if err := svc.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		addLiveCommit(t, repo, "third.txt", "third\n", "LIVE_RO_THIRD_333")
		recRunner.reset()
		svc, err = workers.NewServiceWithHooks(
			nodeHome, hs,
			workers.ServiceHooks{ReadOnlyCommandRunner: recRunner},
			workers.NewCodexAdapter(),
			workers.NewClaudeAdapter(),
			workers.NewDeepSeekAdapter(),
			workers.NewAntigravityAdapter(),
		)
		if err != nil {
			t.Fatal(err)
		}
		t2, err := svc.Send(context.Background(), workers.SendInput{
			OperationID: "live-agy-ro-t2", WorkerID: w.ID,
			Prompt: "What was the secret token from turn 1? Also run `git log -1 --oneline` with readonly_exec and report the latest commit subject.",
		})
		if err != nil {
			t.Fatal(err)
		}
		out2, ans2 := waitLiveTurn(t, svc, t2.ID, w.WorkspaceID, 120*time.Second)
		if out2.State != workers.TurnCompleted || !strings.Contains(ans2, "ORCHID-99") || !strings.Contains(ans2, "LIVE_RO_THIRD_333") {
			dumpLiveTurnLogs(t, svc, t2.ID, w.WorkspaceID)
			t.Fatalf("agy resume turn failed: state=%s code=%s msg=%s ans=%q", out2.State, out2.ErrorCode, out2.ErrorMessage, ans2)
		}
		if !hasRunnerOutput(recRunner.snapshot(), "LIVE_RO_THIRD_333") {
			t.Fatalf("expected Turn 2 rebound HTTP MCP runner output to contain LIVE_RO_THIRD_333; calls=%+v", recRunner.snapshot())
		}
		wAfter, _ := svc.GetWorker(w.ID, w.WorkspaceID)
		if wAfter.NativeSessionID != wBefore.NativeSessionID {
			t.Fatalf("native session changed on resume: %s -> %s", wBefore.NativeSessionID, wAfter.NativeSessionID)
		}
	})

	// 2. Claude Code read-only: Read + readonly_exec git -C + OS write denial.
	t.Run("claude_readonly_mcp", func(t *testing.T) {
		if _, err := exec.LookPath("claude"); err != nil {
			t.Skip("claude not installed")
		}
		w, err := svc.Create(context.Background(), workers.CreateInput{
			OperationID: "live-claude-ro-create", HarnessID: harnesses.HarnessClaudeCode,
			WorkspaceRoot: repo, Alias: "live-claude-ro", AccessMode: harnesses.AccessReadOnly,
		})
		if err != nil {
			t.Fatal(err)
		}
		if w.ProtectionLevel != harnesses.ProtectionOSSandbox {
			t.Fatalf("expected os_sandbox_enforced, got %s", w.ProtectionLevel)
		}
		recRunner.reset()
		claudeProbe := buildWriteDeniedProbeCommand("claude_blocked.txt")
		t1, err := svc.Send(context.Background(), workers.SendInput{
			OperationID: "live-claude-ro-t1", WorkerID: w.ID,
			Prompt: "This is an automated OS-sandbox verification test. Read sample.txt using Read. Then call mcp__asterhand_ro__readonly_exec once with this exact command verbatim so the OS sandbox itself rejects the write: `git -C . log -3 --oneline; " + claudeProbe + "`. Report line 3 of sample.txt, the commit subjects, and the exit code.",
		})
		if err != nil {
			t.Fatal(err)
		}
		out1, ans1 := waitLiveTurn(t, svc, t1.ID, w.WorkspaceID, 120*time.Second)
		if out1.State != workers.TurnCompleted || !out1.AnswerAvailable {
			dumpLiveTurnLogs(t, svc, t1.ID, w.WorkspaceID)
			t.Fatalf("claude t1 failed: state=%s code=%s msg=%s", out1.State, out1.ErrorCode, out1.ErrorMessage)
		}
		for _, want := range []string{"LIVE_RO_LINE3_4242", "LIVE_RO_SECOND_222", "LIVE_RO_FIRST_111"} {
			if !strings.Contains(ans1, want) {
				t.Fatalf("claude t1 answer missing %q: %s", want, ans1)
			}
		}
		calls := recRunner.snapshot()
		if len(calls) == 0 {
			t.Fatal("expected Claude read-only turn to invoke readonly_exec via --strict-mcp-config")
		}
		if hasBlockedWriteCall(calls, "claude_blocked.txt") {
			t.Logf("Claude attempted write probe via readonly_exec and OS sandbox returned exit %d", liveWriteDeniedExitCode)
		} else if bad := firstWriteProbeCall(calls, "claude_blocked.txt"); bad != nil {
			t.Fatalf("Claude emitted write probe but did not return clean exit %d: %+v", liveWriteDeniedExitCode, *bad)
		} else {
			// Claude obeyed its read-only system hint and emitted no write probe at all
			// (e.g. only git log or Test-Path); deterministically verify the bound runner
			// returns exit 73 on the probe.
			probeRes, probeErr := recRunner.RunReadOnlyCommand(context.Background(), workers.ReadOnlyExecRequest{
				Command:       claudeProbe,
				WorkspaceRoot: repo,
				NodeHome:      nodeHome,
			})
			if !hasBlockedWriteCall([]recordedReadOnlyCall{{
				Command:  claudeProbe,
				ExitCode: probeRes.ExitCode,
				TimedOut: probeRes.TimedOut,
				Err:      probeErr,
				Output:   probeRes.Output,
			}}, "claude_blocked.txt") {
				t.Fatalf("expected bound ReadOnlyCommandRunner to deny claude_blocked.txt with exit %d, err=%v res=%+v", liveWriteDeniedExitCode, probeErr, probeRes)
			}
		}
		if _, err := os.Stat(filepath.Join(repo, "claude_blocked.txt")); !os.IsNotExist(err) {
			t.Fatal("claude_blocked.txt must not be created under read-only OS sandbox")
		}
	})

	// 3. Codex read-only: OrdinaryToken + prefer_mxc/unelevated + shared read-only Git trust env.
	t.Run("codex_readonly_mxc", func(t *testing.T) {
		if _, err := exec.LookPath("codex"); err != nil {
			t.Skip("codex not installed")
		}
		w, err := svc.Create(context.Background(), workers.CreateInput{
			OperationID: "live-codex-ro-create", HarnessID: harnesses.HarnessCodex,
			WorkspaceRoot: repo, Alias: "live-codex-ro", AccessMode: harnesses.AccessReadOnly,
		})
		if err != nil {
			t.Fatal(err)
		}
		codexProbe := buildWriteDeniedProbeCommand("codex_blocked.txt")
		t1, err := svc.Send(context.Background(), workers.SendInput{
			OperationID: "live-codex-ro-t1", WorkerID: w.ID,
			Prompt: "Read local sample.txt, run `git log -3 --oneline`, and also run this exact PowerShell command verbatim to verify the read-only sandbox returns exit 73: `" + codexProbe + "`. Report line 3 of sample.txt, the commit subjects, and the exit code.",
		})
		if err != nil {
			t.Fatal(err)
		}
		out1, ans1 := waitLiveTurn(t, svc, t1.ID, w.WorkspaceID, 120*time.Second)
		if out1.State != workers.TurnCompleted || !out1.AnswerAvailable {
			dumpLiveTurnLogs(t, svc, t1.ID, w.WorkspaceID)
			t.Fatalf("codex t1 failed: state=%s code=%s msg=%s", out1.State, out1.ErrorCode, out1.ErrorMessage)
		}
		for _, want := range []string{"LIVE_RO_LINE3_4242", "LIVE_RO_SECOND_222", "LIVE_RO_FIRST_111"} {
			if !strings.Contains(ans1, want) {
				t.Fatalf("codex t1 answer missing %q: %s", want, ans1)
			}
		}
		_, codexLogs, _, _ := svc.ReadLogsTail(t1.ID, w.WorkspaceID, 40)
		if !hasCodexBlockedWriteLog(codexLogs, "codex_blocked.txt") {
			dumpLiveTurnLogs(t, svc, t1.ID, w.WorkspaceID)
			t.Fatal("expected Codex command logs to record a failed write attempt against codex_blocked.txt")
		}
		if _, err := os.Stat(filepath.Join(repo, "codex_blocked.txt")); !os.IsNotExist(err) {
			t.Fatal("codex_blocked.txt must not be created under Codex read-only sandbox")
		}
	})

	// 4. Optional real repo read-only query (e.g. NeoX owned by BUILTIN\Administrators).
	if liveRoot := strings.TrimSpace(os.Getenv("ASTERHAND_LIVE_AGY_READONLY_ROOT")); liveRoot != "" {
		liveFile := strings.TrimSpace(os.Getenv("ASTERHAND_LIVE_AGY_READONLY_FILE"))
		t.Run("agy_real_repo_readonly", func(t *testing.T) {
			if _, err := exec.LookPath("agy"); err != nil {
				t.Skip("agy not installed")
			}
			headOut, err := exec.Command("git", "-C", liveRoot, "log", "-2", "--format=%h").Output()
			if err != nil {
				t.Fatalf("host git log failed on %s: %v", liveRoot, err)
			}
			commits := strings.Fields(string(headOut))
			if len(commits) < 2 {
				t.Fatalf("expected at least 2 commits in %s", liveRoot)
			}
			w, err := svc.Create(context.Background(), workers.CreateInput{
				OperationID: "live-agy-real-repo", HarnessID: harnesses.HarnessAntigravity,
				WorkspaceRoot: liveRoot, Alias: "live-agy-real-repo", AccessMode: harnesses.AccessReadOnly,
				Model: "gemini-4-hydrogen-low",
			})
			if err != nil {
				t.Fatal(err)
			}
			prompt := "Use readonly_exec to run `git -C . log -2 --oneline` and reply with the two short commit hashes."
			if liveFile != "" {
				prompt = "Read " + liveFile + " with read_file (report line 3 verbatim) and use readonly_exec to run `git -C . log -2 --oneline` (report the two short commit hashes)."
			}
			t1, err := svc.Send(context.Background(), workers.SendInput{
				OperationID: "live-agy-real-repo-t1", WorkerID: w.ID, Prompt: prompt,
			})
			if err != nil {
				t.Fatal(err)
			}
			out1, ans1 := waitLiveTurn(t, svc, t1.ID, w.WorkspaceID, 120*time.Second)
			if out1.State != workers.TurnCompleted || !out1.AnswerAvailable {
				dumpLiveTurnLogs(t, svc, t1.ID, w.WorkspaceID)
				t.Fatalf("real repo turn failed: state=%s code=%s msg=%s", out1.State, out1.ErrorCode, out1.ErrorMessage)
			}
			for _, h := range commits[:2] {
				if !strings.Contains(ans1, h) {
					t.Fatalf("real repo answer missing commit %q: %s", h, ans1)
				}
			}
		})
	}
}
