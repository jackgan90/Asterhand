package workers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestApprovalModeNormalizationAndDefaults(t *testing.T) {
	codexCaps, _ := harnesses.StaticCapabilities(harnesses.HarnessCodex)
	claudeCaps, _ := harnesses.StaticCapabilities(harnesses.HarnessClaudeCode)
	dshCaps, _ := harnesses.StaticCapabilities(harnesses.HarnessDeepSeek)

	if !codexCaps.SupportsAutoApproval || !claudeCaps.SupportsAutoApproval || dshCaps.SupportsAutoApproval {
		t.Fatalf("unexpected SupportsAutoApproval matrix: codex=%v claude=%v dsh=%v",
			codexCaps.SupportsAutoApproval, claudeCaps.SupportsAutoApproval, dshCaps.SupportsAutoApproval)
	}

	req, eff, err := NormalizeApprovalMode(harnesses.AccessWorkspaceWrite, "", codexCaps)
	if err != nil || req != ApprovalModeAuto || eff != ApprovalModeAuto {
		t.Fatalf("codex default: req=%q eff=%q err=%v", req, eff, err)
	}
	req, eff, err = NormalizeApprovalMode(harnesses.AccessWorkspaceWrite, "", claudeCaps)
	if err != nil || req != ApprovalModeAuto || eff != ApprovalModeAuto {
		t.Fatalf("claude default: req=%q eff=%q err=%v", req, eff, err)
	}
	req, eff, err = NormalizeApprovalMode(harnesses.AccessWorkspaceWrite, "", dshCaps)
	if err != nil || req != ApprovalModeAuto || eff != ApprovalModeAskHuman {
		t.Fatalf("deepseek default should fall back to ask_human: req=%q eff=%q err=%v", req, eff, err)
	}
	req, eff, err = NormalizeApprovalMode(harnesses.AccessWorkspaceWrite, ApprovalModeAskHuman, codexCaps)
	if err != nil || req != ApprovalModeAskHuman || eff != ApprovalModeAskHuman {
		t.Fatalf("explicit ask_human: req=%q eff=%q err=%v", req, eff, err)
	}
	req, eff, err = NormalizeApprovalMode(harnesses.AccessReadOnly, "", codexCaps)
	if err != nil || req != ApprovalModeDenyEscalation || eff != ApprovalModeDenyEscalation {
		t.Fatalf("read_only default: req=%q eff=%q err=%v", req, eff, err)
	}
	if _, _, err := NormalizeApprovalMode(harnesses.AccessReadOnly, ApprovalModeAskHuman, codexCaps); err == nil {
		t.Fatalf("expected error for ask_human on read_only")
	}
}

func TestHardRedlineRiskEvaluation(t *testing.T) {
	nodeHome := t.TempDir()
	ws := t.TempDir()
	outside := t.TempDir()

	t.Run("BaselineRedlinesAndOutsideWorkspace", func(t *testing.T) {
		assertHardRedlineBaselineCases(t, nodeHome, ws, outside)
	})
	fakeHome := t.TempDir()
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("HOME", fakeHome)
	t.Run("HarnessWorktreeScoping", func(t *testing.T) {
		assertHarnessWorktreeRiskScoping(t, nodeHome, ws, fakeHome)
	})
	t.Run("RepoLocalClaudeWorktrees", func(t *testing.T) {
		assertRepoLocalClaudeWorktreeScoping(t, nodeHome, outside)
	})
}

func assertHardRedlineBaselineCases(t *testing.T, nodeHome, ws, outside string) {
	t.Helper()
	// 1. read_only escalation is always hard-denied.
	r := EvaluateInteractionRisk(nodeHome, ws, harnesses.AccessReadOnly, InteractionRequest{
		Kind: InteractionApproval, ToolName: "pwsh", Command: "echo hi",
	})
	if !r.HardRedline || !r.HardDeny {
		t.Fatalf("expected read_only hard deny, got %+v", r)
	}

	// 2. Destructive OS commands and credential paths trigger HardRedline.
	for _, cmd := range []string{
		"shutdown /s /t 0",
		"reg delete HKLM\\Software\\Foo /f",
		"cat ~/.ssh/id_rsa",
		"type %USERPROFILE%\\.claude.json",
		"Remove-Item -Recurse -Force " + outside,
	} {
		r = EvaluateInteractionRisk(nodeHome, ws, harnesses.AccessWorkspaceWrite, InteractionRequest{
			Kind: InteractionApproval, ToolName: "Bash", Command: cmd,
		})
		if !r.HardRedline || r.RiskLevel != "critical" {
			t.Fatalf("expected hard redline for %q, got %+v", cmd, r)
		}
	}

	// 3. Targeting Asterhand node home triggers HardRedline.
	r = EvaluateInteractionRisk(nodeHome, ws, harnesses.AccessWorkspaceWrite, InteractionRequest{
		Kind: InteractionApproval, ToolName: "Write", Paths: []string{filepath.Join(nodeHome, "config.json")},
	})
	if !r.HardRedline {
		t.Fatalf("expected nodeHome target to trigger hard redline, got %+v", r)
	}

	// 4. Ordinary write outside workspace (non-sensitive, non-destructive) is high risk, NOT hard redline.
	r = EvaluateInteractionRisk(nodeHome, ws, harnesses.AccessWorkspaceWrite, InteractionRequest{
		Kind: InteractionApproval, ToolName: "Write", Paths: []string{filepath.Join(outside, "note.txt")},
	})
	if !r.OutsideWorkspace || r.RiskLevel != "high" || r.HardRedline {
		t.Fatalf("expected high-risk non-redline for ordinary outside path, got %+v", r)
	}
}

func assertHarnessWorktreeRiskScoping(t *testing.T, nodeHome, ws, fakeHome string) {
	t.Helper()
	// 5. Harness worktree scoping: only the worker's OWN valid harness worktree
	// is exempt; sibling worktrees, traversal, and config/credential paths remain critical.
	wt1 := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "Repo One", "wt-1")
	wt2 := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "Repo One", "wt-2")
	agConfig := filepath.Join(fakeHome, ".gemini", "config")
	for _, d := range []string{wt1, wt2, agConfig} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, wt := range []string{wt1, wt2} {
		if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: F:/repo/.git/worktrees/x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, okCase := range []InteractionRequest{
		{Kind: InteractionApproval, ToolName: "Write", Paths: []string{filepath.Join(wt1, "main.go")}},
		{Kind: InteractionApproval, ToolName: "Bash", Command: `go test -C "` + wt1 + `" ./...`},
		{Kind: InteractionApproval, ToolName: "Bash", Command: `rg foo "~/.gemini/antigravity/worktrees/Repo One/wt-1/main.go"`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: filepath.Join(wt1, "sub"), Command: `cat ../README.md`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `cd sub && cat ../README.md`},
	} {
		res := EvaluateInteractionRisk(nodeHome, wt1, harnesses.AccessWorkspaceWrite, okCase)
		if res.HardRedline || res.OutsideWorkspace {
			t.Fatalf("expected own worktree path/cmd %+v not to trigger hard redline or outside workspace, got %+v", okCase, res)
		}
	}
	if runtime.GOOS == "windows" {
		resWinEnv := EvaluateInteractionRisk(nodeHome, wt1, harnesses.AccessWorkspaceWrite, InteractionRequest{
			Kind: InteractionApproval, ToolName: "Bash", Command: `type "%USERPROFILE%\.gemini\antigravity\worktrees\Repo One\wt-1\README.md"`,
		})
		if resWinEnv.HardRedline || resWinEnv.OutsideWorkspace {
			t.Fatalf("expected Windows env var own worktree command allowed, got %+v", resWinEnv)
		}
	}

	// Repo worktree directory containing '&' (e.g. R&D) inside a quoted path must not split at '&'.
	rdWT := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "R&D", "wt-1")
	if err := os.MkdirAll(rdWT, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rdWT, ".git"), []byte("gitdir: F:/repo/.git/worktrees/rd\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resRD := EvaluateInteractionRisk(nodeHome, rdWT, harnesses.AccessWorkspaceWrite, InteractionRequest{
		Kind: InteractionApproval, ToolName: "Bash", Command: `rg foo "` + filepath.Join(rdWT, "a.go") + `"`,
	})
	if resRD.HardRedline || resRD.OutsideWorkspace {
		t.Fatalf("expected quoted worktree path containing '&' not to trigger redline, got %+v", resRD)
	}

	// Verify parseCodexInteractionRequest preserves cmd cwd into InteractionRequest.Workdir.
	codexReq := parseCodexInteractionRequest("item/commandExecution/requestApproval", json.RawMessage(`{"command":"cat ../README.md","cwd":`+strconvQuote(filepath.Join(wt1, "sub"))+`}`))
	if codexReq.Workdir != filepath.Join(wt1, "sub") {
		t.Fatalf("expected Codex approval request to preserve cwd, got %+v", codexReq)
	}
	if resCodexSub := EvaluateInteractionRisk(nodeHome, wt1, harnesses.AccessWorkspaceWrite, codexReq); resCodexSub.HardRedline || resCodexSub.OutsideWorkspace {
		t.Fatalf("expected Codex subdir relative path via Workdir to stay inside workspace, got %+v", resCodexSub)
	}

	for _, badCase := range []InteractionRequest{
		{Kind: InteractionApproval, ToolName: "Write", Paths: []string{filepath.Join(wt2, "main.go")}},
		{Kind: InteractionApproval, ToolName: "Write", Paths: []string{filepath.Join(agConfig, "mcp_config.json")}},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `cat ../wt-2/main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `cd ../wt-2 && cat main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `cd /d ../wt-2 && cat main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `cd -P ../wt-2 && cat main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `cat sub/../../wt-2/main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `tool --file=../wt-2/main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Command: `cat "` + wt1 + `/../wt-2/main.go"`},
		{Kind: InteractionApproval, ToolName: "Bash", Command: `type "~/.gemini/antigravity/worktrees/Repo One/wt-2/main.go"`},
		{Kind: InteractionApproval, ToolName: "Bash", Command: `rg "x" "` + wt1 + `/a.go" && type ~/.gemini/config/mcp_config.json`},
		{Kind: InteractionApproval, ToolName: "Bash", Command: `pwsh -Command "echo hi; type ~/.ssh/id_rsa"`},
		{Kind: InteractionApproval, ToolName: "Bash", Command: `"C:\Program Files\PowerShell\7\pwsh.exe -Command 'type ` + filepath.Join(wt2, "main.go") + `'"`},
		{Kind: InteractionApproval, ToolName: "Bash", Command: `pwsh -Command "echo hi; type '` + filepath.Join(wt2, "main.go") + `'"`},
		{Kind: InteractionApproval, ToolName: "Bash", Command: `type ~/.claude.json`},
	} {
		res := EvaluateInteractionRisk(nodeHome, wt1, harnesses.AccessWorkspaceWrite, badCase)
		if !res.HardRedline || res.RiskLevel != "critical" {
			t.Fatalf("expected hard redline for cross-worktree/traversal/config case %+v, got %+v", badCase, res)
		}
	}

	// Worker in an external repo must still block referencing ~/.gemini/antigravity/worktrees.
	resExt := EvaluateInteractionRisk(nodeHome, ws, harnesses.AccessWorkspaceWrite, InteractionRequest{
		Kind: InteractionApproval, ToolName: "Bash", Command: `type "` + filepath.Join(wt1, "main.go") + `"`,
	})
	if !resExt.HardRedline {
		t.Fatalf("expected external workspace referencing ~/.gemini/antigravity/worktrees to hit hard redline, got %+v", resExt)
	}
}

func assertRepoLocalClaudeWorktreeScoping(t *testing.T, nodeHome, outside string) {
	t.Helper()
	// Plain repo must not exempt its own repo-local .claude/* configs or other .claude/worktrees!
	plainRepo := filepath.Join(outside, "plain-repo")
	if err := os.MkdirAll(filepath.Join(plainRepo, ".claude", "worktrees", "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(plainRepo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	resPlainRepo := EvaluateInteractionRisk(nodeHome, plainRepo, harnesses.AccessWorkspaceWrite, InteractionRequest{
		Kind: InteractionApproval, ToolName: "Bash", Command: `type "` + filepath.Join(plainRepo, ".claude", "settings.json") + `"`,
	})
	if !resPlainRepo.HardRedline {
		t.Fatalf("expected plain repo referencing its .claude/settings.json to preserve baseline hard redline, got %+v", resPlainRepo)
	}

	// Repo-local .claude/worktrees/feat (with real .git marker, including nested submodule) allows its own paths,
	// while still blocking sibling .claude/worktrees/other.
	repoClaudeWT := filepath.Join(outside, ".claude", "worktrees", "feat")
	repoClaudeSubmod := filepath.Join(repoClaudeWT, "vendor", "submod")
	repoClaudeOther := filepath.Join(outside, ".claude", "worktrees", "other")
	for _, d := range []string{repoClaudeWT, repoClaudeOther, repoClaudeSubmod} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, ".git"), []byte("gitdir: F:/repo/.git/worktrees/x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	resRepoWT := EvaluateInteractionRisk(nodeHome, repoClaudeWT, harnesses.AccessWorkspaceWrite, InteractionRequest{
		Kind: InteractionApproval, ToolName: "Bash", Command: `go test "` + filepath.Join(repoClaudeWT, "pkg") + `"`,
	})
	if resRepoWT.HardRedline {
		t.Fatalf("expected repo-local .claude/worktrees workspace command not to trigger hard redline, got %+v", resRepoWT)
	}
	resRepoSubmod := EvaluateInteractionRisk(nodeHome, repoClaudeSubmod, harnesses.AccessWorkspaceWrite, InteractionRequest{
		Kind: InteractionApproval, ToolName: "Bash", Command: `go test "` + filepath.Join(repoClaudeSubmod, "pkg") + `"`,
	})
	if resRepoSubmod.HardRedline {
		t.Fatalf("expected nested submodule inside repo-local .claude/worktrees not to trigger hard redline, got %+v", resRepoSubmod)
	}
	resRepoSibling := EvaluateInteractionRisk(nodeHome, repoClaudeWT, harnesses.AccessWorkspaceWrite, InteractionRequest{
		Kind: InteractionApproval, ToolName: "Bash", Command: `type "` + filepath.Join(repoClaudeOther, "secret.txt") + `"`,
	})
	if !resRepoSibling.HardRedline {
		t.Fatalf("expected sibling repo-local .claude/worktrees/other to trigger hard redline, got %+v", resRepoSibling)
	}
}
