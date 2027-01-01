package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func TestDesktopPanelViewFitActivityCommentaryFirstAndLosslessPreviewCursor(t *testing.T) {
	v := panelDetailView{Turn: panelTurnView{ID: "t"}}
	v.Activity.Preview = strings.Repeat("<", 16<<10)
	for i := int64(1); i <= 6; i++ {
		v.Activity.Commentaries = append(v.Activity.Commentaries, workers.PanelCommentary{
			Seq:  i,
			Text: strings.Repeat("&", 2048), // 12,288 bytes JSON-escaped each
		})
	}
	v.fitActivity()
	if serializedJSONBytes(v) >= automation.MaxResponse {
		t.Fatalf("fitActivity exceeded MaxResponse: %d", serializedJSONBytes(v))
	}
	if len(v.Activity.Commentaries) == 0 {
		t.Fatal("expected at least one packed commentary")
	}
	// First commentary (12 KiB escaped) must NOT be truncated down to 512 bytes.
	if v.Activity.Commentaries[0].Truncated || len(v.Activity.Commentaries[0].Text) != 2048 {
		t.Fatalf("first commentary should fit in full ahead of preview: truncated=%v len=%d",
			v.Activity.Commentaries[0].Truncated, len(v.Activity.Commentaries[0].Text))
	}
	if strings.HasSuffix(v.Activity.Preview, "...") {
		t.Fatalf("fitActivity must not append ellipsis to preview")
	}
}

func setupPanelDetailTestApp(t *testing.T, thread string) (*App, workers.Turn, func(workers.AdapterEvent)) {
	t.Helper()
	ready := make(chan func(workers.AdapterEvent), 1)
	doneCh := make(chan struct{})
	stopAdapter := sync.OnceFunc(func() { close(doneCh) })
	adapter := &stubWorkerAdapter{
		startFn: func(_ context.Context, _ workers.ThreadHandle, _ workers.TurnStartSpec, onEvent func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
			ready <- onEvent
			out := make(chan workers.TurnOutcome, 1)
			go func() {
				<-doneCh
				out <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "nt_inc"}
			}()
			return "nt_inc", out, nil
		},
	}

	a := newNode(t, &fakeExecutor{}).app
	a.Harnesses.DisableVersionProbe = true
	a.Harnesses.CmdRunner = func(context.Context, string, ...string) (string, string, error) { return "", "", os.ErrNotExist }
	if err := a.Workers.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc, err := workers.NewServiceWithHooks(a.Config.Home, a.Harnesses, a.workerServiceHooks(), adapter)
	if err != nil {
		t.Fatal(err)
	}
	a.Workers = svc
	// Register adapter completion AFTER newNode so LIFO t.Cleanup finishes the
	// fake turn before node shutdown closes a.Workers (avoiding interrupt waits).
	t.Cleanup(stopAdapter)

	exe := filepath.Join(a.Config.Home, "codex.exe")
	if err := os.WriteFile(exe, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []harnesses.UpdatePolicyInput{
		{HarnessID: harnesses.HarnessCodex, ManualPath: &exe, CollabWorkerEnabled: new(true)},
		{HarnessID: harnesses.HarnessAntigravity, CollabCallerEnabled: new(true), DesktopPanelEnabled: new(true)},
	} {
		if _, err := a.Harnesses.UpdatePolicy(p); err != nil {
			t.Fatal(err)
		}
	}
	token, err := a.Harnesses.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	principal, ok, err := a.Harnesses.AuthenticateCaller(token)
	if err != nil || !ok {
		t.Fatalf("authenticate caller: ok=%v err=%v", ok, err)
	}
	w, err := a.Workers.Create(context.Background(), workers.CreateInput{
		ActorID: principal.ID, CallerID: principal.CallerID, CollabCallerEpoch: principal.CollabCallerEpoch,
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: t.TempDir(), AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := a.Workers.Send(context.Background(), workers.SendInput{
		ActorID: principal.ID, CallerID: principal.CallerID, CollabCallerEpoch: principal.CollabCallerEpoch,
		WorkerID: w.ID, Prompt: "inspect", PanelThread: thread,
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case emit := <-ready:
		return a, turn, emit
	case <-time.After(5 * time.Second):
		t.Fatal("adapter did not start")
		return nil, workers.Turn{}, nil
	}
}

func TestDesktopPanelDetailIncrementalBudgetRollbackAndLegacyMode(t *testing.T) {
	a, turn, emit := setupPanelDetailTestApp(t, "th-view")

	workersOut, err := a.panelWorkers("th-view", "")
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := workersOut.(map[string]any); m["preview_incremental"] != true {
		t.Fatalf("panelWorkers must advertise preview_incremental=true: %+v", workersOut)
	}

	for i := 1; i <= 6; i++ {
		emit(workers.AdapterEvent{
			Kind:    "commentary",
			ItemID:  "c-" + string(rune('0'+i)),
			Summary: "step",
			Item:    &workers.NativeItem{ItemID: "c-" + string(rune('0'+i)), Text: strings.Repeat("&", 2048)},
		})
	}
	fullPreview := strings.Repeat("<中>", 6000)
	emit(workers.AdapterEvent{Kind: "delta", ItemID: "p-escaped", VisibleDelta: fullPreview})

	var assembled strings.Builder
	var afterSeq int64
	cursor := ""
	sawZeroOrPartial := false
	for step := 0; step < 30; step++ {
		rawView, err := a.panelDetail(turn, afterSeq, workers.PanelPreviewModeIncremental, cursor, nil)
		if err != nil {
			t.Fatalf("step %d panelDetail failed: %v", step, err)
		}
		dv := rawView.(panelDetailView)
		if sz := serializedJSONBytes(dv); sz >= automation.MaxResponse {
			t.Fatalf("step %d exceeded MaxResponse: %d", step, sz)
		}
		if dv.Activity.PreviewTruncated || strings.HasSuffix(dv.Activity.Preview, "...") {
			t.Fatalf("step %d unexpected truncation/ellipsis: %+v", step, dv.Activity)
		}
		for _, c := range dv.Activity.Commentaries {
			if c.Truncated || len(c.Text) != 2048 {
				t.Fatalf("step %d commentary %d unexpectedly truncated: %+v", step, c.Seq, c)
			}
			afterSeq = c.Seq
		}
		if dv.Activity.PreviewHasMore && len(dv.Activity.Preview) < len(fullPreview) {
			sawZeroOrPartial = true
		}
		assembled.WriteString(dv.Activity.Preview)
		cursor = dv.Activity.PreviewCursor
		if !dv.Activity.PreviewHasMore && afterSeq >= 6 {
			break
		}
	}
	if !sawZeroOrPartial || afterSeq != 6 || assembled.String() != fullPreview {
		t.Fatalf("incremental drain mismatch: sawPartial=%v afterSeq=%d got=%d want=%d",
			sawZeroOrPartial, afterSeq, assembled.Len(), len(fullPreview))
	}

	rawLegacy, err := a.panelDetail(turn, 6, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	leg := rawLegacy.(panelDetailView)
	if serializedJSONBytes(leg) >= automation.MaxResponse {
		t.Fatalf("legacy panelDetail exceeded MaxResponse: %d", serializedJSONBytes(leg))
	}
	if !leg.Activity.PreviewTruncated || leg.Activity.PreviewDelta || leg.Activity.PreviewCursor != "" || leg.Activity.PreviewHasMore {
		t.Fatalf("legacy panelDetail leaked incremental fields or missed PreviewTruncated: %+v", leg.Activity)
	}
}
