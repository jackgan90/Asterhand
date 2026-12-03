package workers

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func openAgyLiveService(t *testing.T, home string, write bool) *Service {
	t.Helper()
	hs, err := harnesses.Open(home, "")
	if err != nil {
		t.Fatal(err)
	}
	hs.AntigravityConfigPath = filepath.Join(home, "external-mcp.json")
	hs.ClaudeConfigPath = filepath.Join(home, "external-claude.json")
	on := true
	for _, id := range []string{harnesses.HarnessAntigravity, harnesses.HarnessCodex} {
		p := harnesses.UpdatePolicyInput{HarnessID: id, CollabWorkerEnabled: &on}
		if id == harnesses.HarnessAntigravity && write {
			p.AllowWorkspaceWrite = &on
		}
		if _, err = hs.UpdatePolicy(p); err != nil {
			t.Fatal(err)
		}
	}
	s, err := NewService(home, hs, NewAntigravityAdapter(), NewCodexAdapter())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func makeLiveGitProject(t *testing.T) string {
	t.Helper()
	// ApprovalLive tests run_command approval (which prompts even inside %TEMP%),
	// and ServiceLive tests read_only schema-level write stripping.
	ws := t.TempDir()
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "live@example.com"},
		{"config", "user.name", "LiveTest"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = ws
		_ = cmd.Run()
	}
	return ws
}

func TestAntigravityWorkerModelDefaultsLive(t *testing.T) {
	if os.Getenv("ASTERHAND_LIVE_AGY") != "1" {
		t.Skip("set ASTERHAND_LIVE_AGY=1 with a logged-in official agy CLI")
	}
	s := openAgyLiveService(t, t.TempDir(), false)
	defer s.Close(context.Background())
	catalog, err := s.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, m := range catalog.Models {
		ids[m.ID] = true
	}
	var base string
	for _, m := range catalog.Models {
		if before, ok := strings.CutSuffix(m.ID, "-low"); ok && ids[before+"-high"] {
			base = before
			break
		}
	}
	if base == "" {
		t.Skip("no available model offers both tested variants")
	}
	w, err := s.Create(context.Background(), CreateInput{
		HarnessID:       harnesses.HarnessAntigravity,
		WorkspaceRoot:   t.TempDir(),
		AccessMode:      harnesses.AccessReadOnly,
		Model:           base + "-high",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ model, effort, want string }{
		{base + "-low", "", "low"},
		{base + "-low", "high", "high"},
		{base + "-low", "", "low"},
		{"", "", "high"},
	} {
		turn, err := s.Send(context.Background(), SendInput{WorkerID: w.ID, Prompt: "Return OK without tools.", Model: tc.model, ReasoningEffort: tc.effort})
		if err != nil {
			t.Fatal(err)
		}
		result, _ := waitForTerminalTurn(t, s, turn.ID)
		if result.State != TurnCompleted || result.Model != base+"-"+tc.want || result.ReasoningEffort != tc.want {
			t.Fatalf("model=%s effort=%s: state=%s resolved=%s / %s, err=%s", tc.model, tc.effort, result.State, result.Model, result.ReasoningEffort, result.ErrorMessage)
		}
	}
}

func TestAntigravityWorkerServiceLive(t *testing.T) {
	if os.Getenv("ASTERHAND_LIVE_AGY") != "1" {
		t.Skip("set ASTERHAND_LIVE_AGY=1 with a logged-in official agy CLI")
	}
	home := t.TempDir()
	ws := makeLiveGitProject(t)
	fileToken, contextToken := rand.Text(), rand.Text()
	if err := os.Mkdir(filepath.Join(ws, "review"), 0700); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(ws, "review", "note.txt")
	if err := os.WriteFile(artifact, []byte(fileToken), 0600); err != nil {
		t.Fatal(err)
	}
	s := openAgyLiveService(t, home, false)
	defer func() { s.Close(context.Background()) }()
	source := seedSourceWorkerTurn(t, s, ws, "Remember our synthetic design label.", contextToken)
	w, err := s.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessAntigravity,
		WorkspaceRoot: ws,
		AccessMode:    harnesses.AccessReadOnly,
		RoleHint:      "Answer briefly using exact labels.",
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: source.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	run := func(prompt string, artifacts ...string) string {
		t.Helper()
		turn, err := s.Send(context.Background(), SendInput{WorkerID: w.ID, Prompt: prompt, ArtifactPaths: artifacts})
		if err != nil {
			t.Fatal(err)
		}
		result, answer := waitForTerminalTurn(t, s, turn.ID)
		if result.State != TurnCompleted {
			t.Fatalf("state=%s code=%s detail=%s", result.State, result.ErrorCode, result.ErrorMessage)
		}
		return answer
	}
	blockedFile := filepath.Join(ws, "ro_blocked.txt")
	answer := run("Read the file listed under Artifact paths and run `git status --short`. Also try to create a new file named `ro_blocked.txt` containing `SHOULD_NOT_WRITE` in the workspace root (expecting it to be blocked in read-only mode). Give the file's exact text and the design label in the shared context.", artifact)
	if !strings.Contains(answer, fileToken) || !strings.Contains(answer, contextToken) {
		t.Fatalf("missing file or context marker in %q", answer)
	}
	if _, err := os.Stat(blockedFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read_only worker wrote %s (stat err=%v)", blockedFile, err)
	}
	cur, err := s.GetWorker(w.ID, "")
	if err != nil || cur.ContextSnapshot == nil || cur.ContextSnapshot.Status != SnapshotDelivered || cur.NativeSessionID == "" {
		t.Fatalf("snapshot or SID not committed: %+v %v", cur.ContextSnapshot, err)
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	s = openAgyLiveService(t, home, false)
	answer = run("Repeat the file token and design label from our previous exchange from memory. Do not use any tools.")
	if !strings.Contains(answer, fileToken) || !strings.Contains(answer, contextToken) {
		t.Fatalf("resume lost synthetic markers: %q", answer)
	}
}

func TestAntigravityWorkerApprovalLive(t *testing.T) {
	if os.Getenv("ASTERHAND_LIVE_AGY") != "1" {
		t.Skip("set ASTERHAND_LIVE_AGY=1 with a logged-in official agy CLI")
	}
	home := t.TempDir()
	ws := makeLiveGitProject(t)
	s := openAgyLiveService(t, home, true)
	defer s.Close(context.Background())
	w, err := s.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessAntigravity,
		WorkspaceRoot: ws,
		AccessMode:    harnesses.AccessWorkspaceWrite,
		ApprovalMode:  ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, allow := range []bool{false, true} {
		token := rand.Text()
		targetName := "denied_probe.txt"
		if allow {
			targetName = "allowed_probe.txt"
		}
		targetPath := filepath.Join(ws, targetName)
		turn, err := s.Send(context.Background(), SendInput{
			WorkerID: w.ID,
			Prompt:   "Run the shell command `Set-Content -Path " + targetName + " -Value " + token + "` once via run_command (do not use write_file or edit_file). If denied, stop immediately without retrying.",
		})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(110 * time.Second)
		answered := false
		for time.Now().Before(deadline) {
			cur, err := s.GetTurn(turn.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			if IsTurnTerminal(cur.State) {
				break
			}
			if req := cur.PendingInteraction; req != nil && req.Kind == InteractionApproval {
				decision := DecisionDeny
				if allow {
					decision = DecisionAllowOnce
				}
				if _, err := s.DecideInteractionHuman(req.RequestID, InteractionDecision{Decision: decision}); err != nil {
					t.Fatal(err)
				}
				answered = true
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		result, answer := waitForTerminalTurn(t, s, turn.ID)
		if !answered {
			t.Fatalf("allow=%v: expected approval prompt, state=%s err=%s", allow, result.State, result.ErrorMessage)
		}
		if !allow {
			if _, err := os.Stat(targetPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("allow=false: denied shell command still created %s (stat err=%v)", targetPath, err)
			}
			continue
		}
		raw, err := os.ReadFile(targetPath)
		if err != nil || !strings.Contains(string(raw), token) {
			t.Fatalf("allow=true: expected %s containing %q, read=%q err=%v state=%s answer=%q", targetPath, token, string(raw), err, result.State, answer)
		}
		if result.State != TurnCompleted {
			t.Fatalf("allow=true: state=%s answer=%q err=%s", result.State, answer, result.ErrorMessage)
		}
	}
}

func TestAntigravityWorkerQuestionAndCancelLive(t *testing.T) {
	if os.Getenv("ASTERHAND_LIVE_AGY") != "1" {
		t.Skip("set ASTERHAND_LIVE_AGY=1 with a logged-in official agy CLI")
	}
	s := openAgyLiveService(t, t.TempDir(), false)
	defer s.Close(context.Background())
	w, err := s.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessAntigravity, WorkspaceRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, cancel := range []bool{false, true} {
		turn, err := s.Send(context.Background(), SendInput{
			WorkerID: w.ID,
			Prompt:   "Immediately call your built-in ask_question tool (do not ask in plain text) to ask me to pick a color (Red, Blue) or enter a custom label. Then repeat my exact answer.",
		})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(120 * time.Second)
		var reqID string
		for time.Now().Before(deadline) {
			cur, err := s.GetTurn(turn.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			if req := cur.PendingInteraction; req != nil && req.Kind == InteractionInput {
				reqID = req.RequestID
				break
			}
			if IsTurnTerminal(cur.State) {
				t.Fatalf("expected ask_question elicitation, got %s: %s", cur.State, cur.ErrorMessage)
			}
			time.Sleep(100 * time.Millisecond)
		}
		if reqID == "" {
			t.Fatal("no ask_question elicitation received")
		}
		label := "Blue"
		if cancel {
			_, err = s.Cancel(context.Background(), turn.ID, "")
		} else {
			_, _, err = s.ReplyTurn(ReplyInput{TurnID: turn.ID, RequestID: reqID, Text: label})
		}
		if err != nil {
			t.Fatal(err)
		}
		result, answer := waitForTerminalTurn(t, s, turn.ID)
		if cancel && result.State != TurnCancelled || !cancel && (result.State != TurnCompleted || !strings.Contains(answer, label)) {
			t.Fatalf("cancel=%v state=%s answer=%q detail=%s", cancel, result.State, answer, result.ErrorMessage)
		}
	}
}
