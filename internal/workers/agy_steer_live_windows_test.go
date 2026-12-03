package workers

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestAntigravityWorkerSteerLive(t *testing.T) {
	if os.Getenv("ASTERHAND_LIVE_AGY") != "1" {
		t.Skip("set ASTERHAND_LIVE_AGY=1 with a logged-in official agy CLI")
	}
	s := openAgyLiveService(t, t.TempDir(), true)
	defer s.Close(context.Background())
	project := makeLiveGitProject(t)
	label := rand.Text()
	if err := os.WriteFile(filepath.Join(project, "label.txt"), []byte(label), 0600); err != nil {
		t.Fatal(err)
	}
	w, err := s.Create(t.Context(), CreateInput{
		HarnessID:     harnesses.HarnessAntigravity,
		WorkspaceRoot: project,
		AccessMode:    harnesses.AccessWorkspaceWrite,
		ApprovalMode:  ApprovalModeAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Send(t.Context(), SendInput{
		WorkerID: w.ID,
		Prompt:   "Run `Start-Sleep -Seconds 6; Write-Output DONE_WAIT`, then read label.txt, then include label.txt's content and any mid-turn steer tag in your final answer.",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	// Wait until the turn is actively executing its command before steering.
	for {
		cur, err := s.GetTurn(turn.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		if IsTurnTerminal(cur.State) || ctx.Err() != nil {
			t.Fatalf("turn %s ended before steer", cur.State)
		}
		if cur.State == TurnRunning && cur.StreamEvents > 0 {
			time.Sleep(1500 * time.Millisecond)
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	tag := rand.Text()
	if _, err = s.SteerTurn(ctx, SteerInput{TurnID: turn.ID, Text: "In your final answer also include the exact steer tag " + tag}); err != nil {
		t.Fatalf("native steer failed: %v", err)
	}
	final, answer := waitForTerminalTurn(t, s, turn.ID)
	if final.State != TurnCompleted || !strings.Contains(answer, tag) || !strings.Contains(answer, label) {
		t.Fatalf("state=%s included-file=%v included-steer=%v answer=%q", final.State, strings.Contains(answer, label), strings.Contains(answer, tag), answer)
	}
}
