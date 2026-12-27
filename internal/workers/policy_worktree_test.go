package workers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func createWorkerTestJunction(t *testing.T, target, link string) {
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

func TestAgyHardRedlineAllowsOwnHarnessWorktreeOnly(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("HOME", fakeHome)
	nodeHome := t.TempDir()

	wt1 := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "Asterhand", "wt-1")
	wt1Sub := filepath.Join(wt1, "sub")
	wt2 := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "Asterhand", "wt-2")
	cfg := filepath.Join(fakeHome, ".gemini", "config")
	for _, d := range []string{wt1Sub, wt2, cfg} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, wt := range []string{wt1, wt2} {
		if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: F:/repo/.git/worktrees/x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if commandTouchesHardRedline("git diff -- .", wt1, nodeHome) {
		t.Fatal("git diff -- . inside own Antigravity worktree must NOT trigger hard redline")
	}
	if commandTouchesHardRedline(`rg TODO "`+filepath.Join(wt1, "file.go")+`"`, wt1, nodeHome) {
		t.Fatal("command targeting own Antigravity worktree must NOT trigger hard redline")
	}
	if pathsTouchHardRedline([]string{".", filepath.Join(wt1, "file.go")}, wt1, nodeHome) {
		t.Fatal("paths inside own Antigravity worktree must NOT trigger hard redline")
	}

	// ReadOnly subdir Workdir cases (P2 #3): stay anchored to wt1 root while resolving relative paths against wt1/sub,
	// including plain relative dir/file paths through a symlink/junction inside the worktree.
	escapeDir := filepath.Join(wt1, "escape-link")
	createWorkerTestJunction(t, cfg, escapeDir)
	if !commandTouchesHardRedlineInDir("cat escape-link/mcp_config.json", wt1, wt1, nodeHome) {
		t.Fatal("read_only command reading escape-link/mcp_config.json from wt1 must trigger hard redline")
	}
	if !commandTouchesHardRedlineInDir("cat ../escape-link/mcp_config.json", wt1, wt1Sub, nodeHome) {
		t.Fatal("read_only command reading ../escape-link/mcp_config.json from wt1Sub must trigger hard redline")
	}
	if commandTouchesHardRedlineInDir("cat ../README.md", wt1, wt1Sub, nodeHome) {
		t.Fatal("read_only command reading ../README.md from wt1/sub must NOT trigger hard redline")
	}
	if pathsTouchHardRedlineInDir([]string{"../README.md"}, wt1, wt1Sub, nodeHome) {
		t.Fatal("read_only path ../README.md from wt1/sub must NOT trigger hard redline")
	}
	if !commandTouchesHardRedlineInDir("cat ../../wt-2/main.go", wt1, wt1Sub, nodeHome) {
		t.Fatal("read_only command reading ../../wt-2/main.go from wt1/sub must trigger hard redline")
	}
	if !pathsTouchHardRedlineInDir([]string{"../../wt-2/main.go"}, wt1, wt1Sub, nodeHome) {
		t.Fatal("read_only path ../../wt-2/main.go from wt1/sub must trigger hard redline")
	}

	if !commandTouchesHardRedline("Get-Content "+filepath.Join(wt2, "file.go"), wt1, nodeHome) {
		t.Fatal("command targeting sibling worktree must trigger hard redline")
	}
	if !commandTouchesHardRedline("Get-Content "+filepath.Join(cfg, "mcp_config.json"), wt1, nodeHome) {
		t.Fatal("command targeting ~/.gemini/config must trigger hard redline")
	}
	if !pathsTouchHardRedline([]string{filepath.Join(wt2, "file.go")}, wt1, nodeHome) {
		t.Fatal("sibling worktree path must trigger hard redline")
	}
	if !pathsTouchHardRedline([]string{filepath.Join(cfg, "mcp_config.json")}, wt1, nodeHome) {
		t.Fatal("~/.gemini/config path must trigger hard redline")
	}
}

func TestEvaluateInteractionRiskCompoundCDAndQuotedAmpersandSpaces(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("HOME", fakeHome)
	nodeHome := t.TempDir()

	wt1 := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "Research & Development", "wt-1")
	wt1Sub := filepath.Join(wt1, "sub")
	wt2 := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "Research & Development", "wt-2")
	for _, d := range []string{wt1Sub, wt2} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, wt := range []string{wt1, wt2} {
		if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: F:/repo/.git/worktrees/rd\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	allowed := []InteractionRequest{
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `rg foo "` + filepath.Join(wt1, "a.go") + `"`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `rg -e "` + filepath.Join(wt1, "a.go") + `" "` + filepath.Join(wt1, "b.go") + `"`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `(cd sub && cat a.go) && cat README.md`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `(Set-Location sub); cat ../README.md`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `cd sub && cat ../README.md`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `pushd sub && cat ../README.md && popd`},
	}
	for _, req := range allowed {
		res := EvaluateInteractionRisk(nodeHome, wt1, harnesses.AccessWorkspaceWrite, req)
		if res.HardRedline || res.OutsideWorkspace {
			t.Fatalf("expected allowed case %+v not to trigger redline/outside, got %+v", req, res)
		}
	}

	blocked := []InteractionRequest{
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `cd sub && cat ../../wt-2/main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `cd sub || cat ../wt-2/main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `Set-Location nonexistent; cat ../wt-2/main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `(cd sub); cat ../wt-2/main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `cd sub && cat a.go && cd .. && cat ../wt-2/main.go`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `(cd sub && cat ../../wt-2/main.go)`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `pwsh -Command "type '` + filepath.Join(wt2, "main.go") + `'"`},
		{Kind: InteractionApproval, ToolName: "Bash", Workdir: wt1, Command: `"C:\tool & type ` + filepath.Join(fakeHome, ".ssh", "id_rsa") + `"`},
	}
	for _, req := range blocked {
		res := EvaluateInteractionRisk(nodeHome, wt1, harnesses.AccessWorkspaceWrite, req)
		if !res.HardRedline || res.RiskLevel != "critical" {
			t.Fatalf("expected HardRedline critical for %+v, got %+v", req, res)
		}
	}
}

func TestEvaluateInteractionRiskProtectsRelocatedSensitiveJunction(t *testing.T) {
	fakeHome := t.TempDir()
	extGemini := filepath.Join(t.TempDir(), "ext-gemini")
	if err := os.MkdirAll(filepath.Join(extGemini, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fakeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("HOME", fakeHome)
	createWorkerTestJunction(t, extGemini, filepath.Join(fakeHome, ".gemini"))

	nodeHome := t.TempDir()
	ws := t.TempDir()
	res := EvaluateInteractionRisk(nodeHome, ws, harnesses.AccessWorkspaceWrite, InteractionRequest{
		Kind:     InteractionApproval,
		ToolName: "Read",
		Paths:    []string{filepath.Join(extGemini, "config", "mcp_config.json")},
	})
	if !res.HardRedline || res.RiskLevel != "critical" {
		t.Fatalf("expected direct access to relocated ~/.gemini target to trigger HardRedline, got %+v", res)
	}
}

func TestEvaluateInteractionRiskBatchRefreshesProtectedRoots(t *testing.T) {
	home, node, ws := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	target := filepath.Join(ws, "ordinary")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	// The last argument is an ordinary workspace path until a credential
	// directory is relocated there. Neither the name nor the command changes.
	req := InteractionRequest{Kind: InteractionApproval, Command: makeOversizedGofmtCommand() + " ordinary/last.go"}
	if risk := EvaluateInteractionRisk(node, ws, harnesses.AccessWorkspaceWrite, req); risk.HardRedline || risk.OutsideWorkspace {
		t.Fatalf("ordinary in-workspace batch flagged: %+v", risk)
	}
	before := resolveRedlineRoots(node)
	createWorkerTestJunction(t, target, filepath.Join(home, ".ssh"))
	if before.unchanged(node) {
		t.Fatal("missed change in protected directory target during batch")
	}
	risk := EvaluateInteractionRisk(node, ws, harnesses.AccessWorkspaceWrite, req)
	if !risk.HardRedline || risk.RiskLevel != "critical" || !risk.OutsideWorkspace {
		t.Fatalf("last command argument must trigger credential protection: %+v", risk)
	}
}

func TestLegacyJunctionWorkspaceWorkerCompatAcrossListAndSend(t *testing.T) {
	realWS := filepath.Join(t.TempDir(), "real-ws")
	linkWS := filepath.Join(t.TempDir(), "link-ws")
	if err := os.MkdirAll(realWS, 0o700); err != nil {
		t.Fatal(err)
	}
	createWorkerTestJunction(t, realWS, linkWS)

	svc, _, _ := setupTestService(t, &fakeAdapter{})
	legacyCanon, err := harnesses.LegacyCanonicalPath(linkWS)
	if err != nil {
		t.Fatalf("LegacyCanonicalPath: %v", err)
	}
	canonWS, err := harnesses.CanonicalPath(linkWS)
	if err != nil {
		t.Fatalf("CanonicalPath: %v", err)
	}
	legacyID := harnesses.DeriveWorkspaceID(legacyCanon)
	newID := harnesses.DeriveWorkspaceID(canonWS)
	if runtime.GOOS == "windows" && legacyID == newID {
		t.Fatalf("expected Windows junction legacy ID to differ from canonical ID (%s)", legacyID)
	}

	now := time.Now().UTC()
	legacyWorker := Worker{
		ID:            "wkr_legacy_junc",
		WorkspaceID:   legacyID,
		WorkspaceRoot: linkWS,
		WorktreeKey:   harnesses.NormalizeKey(canonWS),
		Alias:         "legacy-junction-worker",
		HarnessID:     harnesses.HarnessCodex,
		AccessMode:    harnesses.AccessReadOnly,
		ApprovalMode:  ApprovalModeDenyEscalation,
		State:         WorkerIdle,
		SessionEpoch:  1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := svc.store.SaveWorker(legacyWorker); err != nil {
		t.Fatalf("SaveWorker: %v", err)
	}

	// Symmetric List / ListPage via linkWS, realWS, AND new canonical workspace_id.
	for _, tc := range []struct {
		name string
		root string
		id   string
	}{
		{"by_link_root", linkWS, ""},
		{"by_real_root", realWS, ""},
		{"by_new_id", "", newID},
	} {
		listed, err := svc.List(tc.root, tc.id, true, 20)
		if err != nil || len(listed) != 1 || listed[0].ID != legacyWorker.ID {
			t.Fatalf("%s expected List to find legacy junction worker, got %+v err=%v", tc.name, listed, err)
		}
		paged, _, _, err := svc.ListPage(tc.root, tc.id, true, "", "", 20)
		if err != nil || len(paged) != 1 || paged[0].ID != legacyWorker.ID {
			t.Fatalf("%s expected ListPage to find legacy junction worker, got %+v err=%v", tc.name, paged, err)
		}
	}

	// Active alias lookup under newID detects active legacyWorker.
	if found, err := svc.store.FindActiveWorkerByAlias(newID, legacyWorker.Alias); err != nil || found.ID != legacyWorker.ID {
		t.Fatalf("expected FindActiveWorkerByAlias(%s) to find legacy junction worker, got %+v err=%v", newID, found, err)
	}

	gotW, err := svc.GetWorker(legacyWorker.ID, newID)
	if err != nil || gotW.ID != legacyWorker.ID {
		t.Fatalf("expected GetWorker to accept new canonical workspace ID for legacy worker, got %+v err=%v", gotW, err)
	}

	// ReplyTurnWithReceipt accepts newID for a turn owned by legacyWorker.
	legacyTurn := Turn{
		ID:          "turn_legacy_junc_reply",
		WorkerID:    legacyWorker.ID,
		WorkspaceID: legacyID,
		HarnessID:   harnesses.HarnessCodex,
		AccessMode:  harnesses.AccessWorkspaceWrite,
		State:       TurnWaitingInput,
		StartedAt:   now,
		UpdatedAt:   now,
	}
	if err := svc.store.SaveTurn(legacyTurn); err != nil {
		t.Fatalf("SaveTurn: %v", err)
	}
	if _, err := svc.ReplyTurnWithReceipt(ReplyInput{TurnID: legacyTurn.ID, WorkspaceID: newID}); err == nil || testErrCode(err) != "not_found" {
		t.Fatalf("expected ReplyTurnWithReceipt to pass workspace check and reach not_found, got %v", err)
	}

	if _, err := svc.Send(context.Background(), SendInput{
		WorkerID:            legacyWorker.ID,
		ExpectedWorkspaceID: newID,
		Prompt:              "ping",
		OperationID:         "1796479000001_0123456789abcdef0123456789abcdef",
	}); err != nil {
		t.Fatalf("expected Send to legacy junction worker to succeed, got %v", err)
	}
}
