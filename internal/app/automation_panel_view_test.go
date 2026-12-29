package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func TestDesktopPanelAllowlistDTOOmitsInternalFields(t *testing.T) {
	w := projectPanelWorker(workers.Worker{
		ID:              "w1",
		WorkspaceRoot:   "F:/Asterhand",
		Alias:           "reviewer",
		HarnessID:       harnesses.HarnessAntigravity,
		AccessMode:      harnesses.AccessReadOnly,
		State:           workers.WorkerIdle,
		NativeSessionID: "secret-native-session",
		OperationID:     "secret-op-id",
		ActorID:         "secret-actor-id",
		WorktreeKey:     "secret-worktree-key",
	}, true)
	rawW, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"secret-native-session", "secret-op-id", "secret-actor-id", "secret-worktree-key"} {
		if strings.Contains(string(rawW), leak) {
			t.Fatalf("panelWorkerView leaked internal field %q: %s", leak, rawW)
		}
	}
	if !w.SupportsSteer || w.HarnessID != harnesses.HarnessAntigravity {
		t.Fatalf("unexpected projected worker capabilities: %+v", w)
	}

	turn := projectPanelTurn(workers.Turn{
		ID:                  "t1",
		WorkerID:            "w1",
		HarnessID:           harnesses.HarnessDeepSeek,
		State:               workers.TurnRunning,
		StartedAt:           time.Now().UTC(),
		NativeSessionID:     "secret-native-session",
		NativeTurnID:        "secret-native-turn",
		ClientCorrelationID: "secret-corr",
		OperationID:         "secret-turn-op",
		ActorID:             "secret-turn-actor",
		WriteLockRoot:       "secret-lock-root",
		WriteLockKey:        "secret-lock-key",
		PartialOutput:       "secret-partial-output",
		Progress:            "secret-progress",
		HasSecretInput:      true,
	}, 18<<10)
	rawT, err := json.Marshal(turn)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"secret-native", "secret-corr", "secret-turn", "secret-lock", "secret-partial", "secret-progress"} {
		if strings.Contains(string(rawT), leak) {
			t.Fatalf("panelTurnView leaked internal/secret field %q: %s", leak, rawT)
		}
	}
}

func TestDesktopPanelViewFiltersSecretQuestionsAndProjectsCanReview(t *testing.T) {
	v := panelDetailView{Turn: panelTurnView{ID: "t", Progress: "hidden summary"}}
	v.selectInteractions([]workers.InteractionDetails{
		{InteractionView: workers.InteractionView{TurnID: "different", Summary: "hidden other thread"}},
		{InteractionView: workers.InteractionView{TurnID: "t", Kind: workers.InteractionApproval, RequestID: "ask-ok", HarnessID: harnesses.HarnessAntigravity, Command: "read example.txt"}},
		{InteractionView: workers.InteractionView{TurnID: "t", Kind: workers.InteractionApproval, RequestID: "ask-unsupported", HarnessID: harnesses.HarnessDeepSeek, Command: "go test"}},
		{InteractionView: workers.InteractionView{TurnID: "t", Kind: workers.InteractionApproval, RequestID: "ask-truncated", HarnessID: harnesses.HarnessAntigravity, DetailsTruncated: true}},
		{InteractionView: workers.InteractionView{TurnID: "t", Kind: workers.InteractionInput, RequestID: "input-ok", Summary: "plain question"}},
		{InteractionView: workers.InteractionView{TurnID: "t", Kind: workers.InteractionInput, Summary: "hidden question",
			Questions: []workers.InteractionQuestion{{Question: "hidden", IsSecret: true, Options: []workers.InteractionOption{{Label: "hidden"}}}}}},
	}, func(item workers.InteractionView) bool {
		return item.Kind == workers.InteractionApproval && item.HarnessID == harnesses.HarnessAntigravity && !item.DetailsTruncated
	})
	if !v.HasSecretInput || len(v.Interactions) != 4 || strings.Contains(string(compactResult(v)), "hidden") {
		t.Fatalf("secret or unrelated interaction disclosed, or approval omitted: %+v", v)
	}
	if v.Interactions[0].RequestID != "ask-ok" || !v.Interactions[0].CanReview {
		t.Fatalf("expected supported approval to have CanReview=true: %+v", v.Interactions[0])
	}
	if v.Interactions[1].RequestID != "ask-unsupported" || v.Interactions[1].CanReview {
		t.Fatalf("expected unsupported target approval to have CanReview=false: %+v", v.Interactions[1])
	}
	// Even when the host supports native forms and the panel reports every
	// rendered request ID, unsupported-target or truncated approvals must never
	// be forwarded to PanelShowing to suppress the fallback popup.
	shown := v.actionableVisibleRequests([]string{"ask-ok", "ask-unsupported", "ask-truncated", "input-ok", "unknown"})
	if string(compactResult(shown)) != `["ask-ok","input-ok"]` {
		t.Fatalf("unexpected actionable visible requests: %v", shown)
	}
	if onlyUnsupported := v.actionableVisibleRequests([]string{"ask-unsupported", "ask-truncated"}); len(onlyUnsupported) != 0 {
		t.Fatalf("unsupported or truncated approval must not suppress popup: %v", onlyUnsupported)
	}
}

func TestDesktopPanelViewPreservesCommentaryCursorWithinBudget(t *testing.T) {
	v := panelDetailView{Turn: panelTurnView{ID: "t"}}
	v.Activity.Preview = strings.Repeat("<", 16<<10)
	for i := int64(1); i <= 20; i++ {
		v.Activity.Commentaries = append(v.Activity.Commentaries, workers.PanelCommentary{Seq: i, Text: strings.Repeat("&", 2048)})
	}
	v.fitActivity()
	page := v.Activity.Commentaries
	if !v.Activity.PreviewTruncated || len(page) == 0 || len(page) >= 20 || serializedJSONBytes(v) >= automation.MaxResponse {
		t.Fatalf("unbounded panel detail or missing cursor: count=%d bytes=%d", len(page), serializedJSONBytes(v))
	}
	for i, c := range page {
		if c.Seq != int64(i+1) {
			t.Fatalf("missing seq %d", i+1)
		}
	}
}

func TestDesktopPanelViewProjectsApprovalScopeAndTruncatesOversizedPaths(t *testing.T) {
	v := panelDetailView{Turn: panelTurnView{ID: "t"}}
	v.selectInteractions([]workers.InteractionDetails{
		{
			InteractionView: workers.InteractionView{
				TurnID:    "t",
				WorkerID:  "w1",
				Kind:      workers.InteractionApproval,
				RequestID: "perm-normal",
				HarnessID: harnesses.HarnessCodex,
				Summary:   "Grant permissions",
				Paths:     []string{`F:\out`, `F:\docs`},
			},
			Workdir:          `F:\Asterhand`,
			WritePaths:       []string{`F:\out`},
			ReadPaths:        []string{`F:\docs`},
			NetworkRequested: true,
			NetworkTarget:    "https://api.github.com",
			ScopeIncomplete:  true,
		},
		{
			InteractionView: workers.InteractionView{
				TurnID:    "t",
				WorkerID:  "w1",
				Kind:      workers.InteractionApproval,
				RequestID: "perm-huge",
				HarnessID: harnesses.HarnessAntigravity,
				Summary:   "Huge split paths",
				Paths:     []string{strings.Repeat("a/", 6000)},
			},
			WritePaths:       []string{strings.Repeat("w/", 6000)},
			ReadPaths:        []string{strings.Repeat("r/", 6000)},
			NetworkRequested: true,
		},
	}, func(item workers.InteractionView) bool {
		return !item.DetailsTruncated
	})
	if len(v.Interactions) != 2 {
		t.Fatalf("expected 2 projected interactions, got %d", len(v.Interactions))
	}
	normal := v.Interactions[0]
	if normal.Workdir != `F:\Asterhand` || !normal.NetworkRequested ||
		normal.NetworkTarget != "https://api.github.com" || !normal.ScopeIncomplete ||
		len(normal.WritePaths) != 1 || len(normal.ReadPaths) != 1 || len(normal.Paths) != 0 {
		t.Fatalf("normal permissions approval should expose split paths and omit duplicate merged paths: %+v", normal)
	}
	huge := v.Interactions[1]
	if !huge.DetailsTruncated || huge.CanReview || len(huge.WritePaths) != 0 || len(huge.ReadPaths) != 0 {
		t.Fatalf("oversized split paths must truncate cleanly and disable can_review: %+v", huge)
	}
}
