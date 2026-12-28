package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func newPanelStore(t *testing.T, home string) *Service {
	t.Helper()
	store, err := OpenStore(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	return &Service{store: store, now: func() time.Time { return now }, interactions: newInteractionCoordinator()}
}

func TestPanelSecretPromptNotInProgressLog(t *testing.T) {
	question := InteractionView{
		Kind: InteractionInput, Summary: "private-question",
		Questions: []InteractionQuestion{{ID: "password", IsSecret: true, Question: "private-question"}},
	}
	if text := defaultInteractionProgress(question); text == "" || strings.Contains(text, question.Summary) {
		t.Fatalf("secret question exposed in progress: %q", text)
	}
}

func savePanelTestTurn(t *testing.T, s *Service, seq int, thread, state string) Turn {
	t.Helper()
	start := s.now().Add(time.Duration(seq-10) * time.Minute)
	w := Worker{
		ID: "worker", WorkspaceID: "workspace", State: WorkerIdle, LastTurnSeq: seq,
		HarnessID: harnesses.HarnessAntigravity, NativeSessionID: "native",
		CreatedAt: start, UpdatedAt: start,
	}
	turn := Turn{
		ID: fmt.Sprintf("turn_%d", seq), WorkerID: w.ID, WorkspaceID: w.WorkspaceID,
		HarnessID: w.HarnessID, CallerID: harnesses.HarnessCodex, ActorID: "harness:codex",
		TurnSeq: seq, State: state, PromptPreview: "check", StartedAt: start, UpdatedAt: start,
	}
	if thread != "" {
		turn.panel = &panelAdmission{thread: thread}
	}
	if IsTurnTerminal(state) {
		end := start.Add(10 * time.Second)
		turn.FinishedAt = &end
		turn.UpdatedAt = end
	} else {
		w.State, w.ActiveTurnID = WorkerRunning, turn.ID
	}
	if _, _, err := s.store.SaveNewTurnWithSnapshotCheck(turn, &w, "check", start); err != nil {
		t.Fatal(err)
	}
	return turn
}

func TestPanelWorkersScopeSummaryPagesAndCursorToThread(t *testing.T) {
	s := newPanelStore(t, t.TempDir())
	first := savePanelTestTurn(t, s, 1, "alpha", TurnCompleted)
	other := savePanelTestTurn(t, s, 2, "beta", TurnFailed)
	last := savePanelTestTurn(t, s, 3, "alpha", TurnFailed)
	waiting := savePanelTestTurn(t, s, 4, "beta", TurnWaitingInput)
	workers, err := s.PanelWorkers("alpha")
	if err != nil || len(workers) != 1 {
		t.Fatalf("panel workers = %+v, err=%v", workers, err)
	}
	entry := workers[0]
	if entry.Worker.State != WorkerRunning || entry.Worker.ActiveTurnID != "" || entry.Worker.NativeSessionID != "" || entry.Latest.TurnID != last.ID || entry.Worker.LastTurnSeq != last.TurnSeq {
		t.Fatalf("wrong thread projection: %+v", entry)
	}
	if summary := entry.Summary; summary.TurnCount != 2 || summary.AttentionCount != 1 || summary.TurnsSeconds != 20 || summary.WallSeconds != 130 {
		t.Fatalf("summary: %+v", summary)
	}
	items, more, err := s.PanelTurns("alpha", first.WorkerID, "", false, 1)
	if err != nil || !more || len(items) != 1 || items[0].TurnID != last.ID {
		t.Fatalf("page 1: %+v more=%v err=%v", items, more, err)
	}
	items, more, err = s.PanelTurns("alpha", first.WorkerID, last.ID, false, 1)
	if err != nil || more || len(items) != 1 || items[0].TurnID != first.ID {
		t.Fatalf("page 2: %+v more=%v err=%v", items, more, err)
	}
	items, more, err = s.PanelTurns("alpha", first.WorkerID, "", true, 5)
	if err != nil || more || len(items) != 1 || items[0].TurnID != last.ID {
		t.Fatalf("attention: %+v more=%v err=%v", items, more, err)
	}
	if _, _, err = s.PanelTurns("alpha", first.WorkerID, other.ID, false, 1); testErrCode(err) != "invalid_cursor" {
		t.Fatalf("accepted foreign cursor: %v", err)
	}
	for _, thread := range []string{"alpha", ""} {
		if _, err = s.PanelTurn(thread, waiting.ID); testErrCode(err) != "not_found" {
			t.Fatalf("foreign turn visible to %q: %v", thread, err)
		}
	}
	until := s.now().Add(time.Minute)
	s.interactions.addPendingLocked("req", &pendingInteraction{view: InteractionView{
		Kind: InteractionInput, RequestID: "req", TurnID: waiting.ID, WorkerID: waiting.WorkerID, EscalateAt: &until,
	}})
	for range 2 {
		turn, err := s.PanelTurn("beta", waiting.ID)
		input := turn.PendingInteraction
		if err != nil || input == nil || input.ClaimedByCaller || input.VisibleToHuman || input.EscalateAt == nil || !input.EscalateAt.Equal(until) {
			t.Fatalf("passive read changed interaction: %+v err=%v", input, err)
		}
	}
}

func TestPanelThreadsUpgradeAndRetention(t *testing.T) {
	home := t.TempDir()
	s := newPanelStore(t, home)
	legacy := savePanelTestTurn(t, s, 1, "", TurnCompleted)
	if _, err := s.store.db.Exec("DROP TRIGGER trg_delete_panel_thread; DROP TABLE turn_panel_threads"); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	s = newPanelStore(t, home)
	if _, err := s.store.GetTurn(legacy.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PanelTurn("alpha", legacy.ID); testErrCode(err) != "not_found" {
		t.Fatalf("legacy turn joined panel: %v", err)
	}
	turn := savePanelTestTurn(t, s, 2, "alpha", TurnCompleted)
	if !turn.OpenPanel() {
		t.Fatal("first associated turn did not request a panel")
	}
	body, err := json.Marshal(turn)
	if err != nil || strings.Contains(string(body), "alpha") {
		t.Fatalf("turn exposed panel metadata: %s %v", body, err)
	}
	if err := s.store.SaveTurn(turn); err != nil {
		t.Fatal(err)
	}
	// Simulate an existing installation with associations but no first-open table.
	savePanelTestTurn(t, s, 3, "beta", TurnCompleted)
	if _, err := s.store.db.Exec("DROP TABLE panel_opened_threads"); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	s = newPanelStore(t, home)
	if _, err := s.PanelTurn("alpha", turn.ID); err != nil {
		t.Fatalf("reopened turn: %v", err)
	}
	if err := s.store.DeleteExpiredTerminalTurns(s.now().Add(SummaryRetention), nil); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.store.db.QueryRow("SELECT count(*) FROM turn_panel_threads").Scan(&count); err != nil || count != 0 {
		t.Fatalf("association count after retention = %d err=%v", count, err)
	}
	for i, thread := range []string{"alpha", "beta"} {
		if savePanelTestTurn(t, s, 4+i, thread, TurnCompleted).OpenPanel() {
			t.Fatalf("upgraded conversation %q opened again after history cleanup", thread)
		}
	}
}

func TestPanelFirstOpenConcurrentAndReopen(t *testing.T) {
	home := t.TempDir()
	s := newPanelStore(t, home)
	if err := s.RecordPanelOpen("manual"); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	turns := []Turn{
		{ID: "one", WorkerID: "alpha", StartedAt: s.now(), panel: &panelAdmission{thread: "shared"}},
		{ID: "two", WorkerID: "beta", StartedAt: s.now(), panel: &panelAdmission{thread: "shared"}},
	}
	for _, turn := range turns {
		go func() {
			<-start
			_, _, err := s.store.SaveNewTurnWithSnapshotCheck(turn, nil, "hello", turn.StartedAt)
			results <- err
		}()
	}
	close(start)
	for range turns {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if turns[0].OpenPanel() == turns[1].OpenPanel() {
		t.Fatal("concurrent admissions must request exactly one panel")
	}
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	s = newPanelStore(t, home)
	for _, turn := range turns {
		stored, err := s.PanelTurn("shared", turn.ID)
		if err != nil || stored.OpenPanel() {
			t.Fatalf("stored turn %s: err=%v, open=%v", turn.ID, err, stored.OpenPanel())
		}
	}
	for i, thread := range []string{"manual", "shared", "new"} {
		if savePanelTestTurn(t, s, i+1, thread, TurnCompleted).OpenPanel() != (thread == "new") {
			t.Fatalf("incorrect first-open state after restart for %q", thread)
		}
	}
}

func TestPanelPreviewBoundAndSegmentReset(t *testing.T) {
	p := panelPreview{}
	p.observe(AdapterEvent{Kind: "delta", ItemID: "a", VisibleDelta: strings.Repeat("文", maxPanelPreviewBytes/3+1)})
	p.observe(AdapterEvent{Kind: "delta", ItemID: "a", VisibleDelta: "a"})
	if !p.truncated || p.text.Len() != maxPanelPreviewBytes/3*3 || !utf8.ValidString(p.text.String()) {
		t.Fatalf("UTF8 preview cap: length=%d truncated=%t", p.text.Len(), p.truncated)
	}
	p.observe(AdapterEvent{Kind: "delta", ItemID: "b", VisibleDelta: "new"})
	if p.id != "b" || p.text.String() != "new" || p.truncated || p.revision != 1 {
		t.Fatal("new segment inherited previous text or truncation")
	}
}

func TestPanelDeepSeekACPDeltaStillReportsOnlyBytes(t *testing.T) {
	var event AdapterEvent
	active := &acpActiveTurn{onEvent: func(ev AdapterEvent) { event = ev }}
	session := &acpSession{adapter: &acpWorkerAdapter{dialect: deepseekACPDialect{}}, active: active}
	session.handleSessionUpdate(nil, json.RawMessage(`{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"文字"}}}`))
	if event.Kind != "delta" || event.Bytes != len("文字") || event.VisibleDelta != "" || event.ItemID != "" || active.answerBuf.String() != "文字" {
		t.Fatalf("unexpected DeepSeek delta: %+v", event)
	}
}

func startPanelTestTurn(t *testing.T, caller, target, thread string) (*Service, Turn, func(AdapterEvent), func()) {
	t.Helper()
	ready := make(chan func(AdapterEvent), 1)
	end := make(chan struct{})
	finish := sync.OnceFunc(func() { close(end) })
	adapter := &interactiveFakeAdapter{
		harnessID: target,
		run: func(_ context.Context, _ TurnStartSpec, onEvent func(AdapterEvent)) TurnOutcome {
			ready <- onEvent
			<-end
			return TurnOutcome{State: TurnCompleted, Items: []NativeItem{{ItemID: "answer", Type: "agentMessage", Phase: "final_answer", Text: "A\n\nB"}}}
		},
	}
	s, root := setupInteractiveTestService(t, target, adapter)
	t.Cleanup(finish)
	hs := s.harnesses
	hs.DisableVersionProbe = true
	hs.CmdRunner = func(context.Context, string, ...string) (string, string, error) { return "", "", nil }
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: caller, CollabCallerEnabled: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	token, err := hs.CallerTokenForTest(caller)
	if err != nil {
		t.Fatal(err)
	}
	p, ok, err := hs.AuthenticateCaller(token)
	if err != nil || !ok {
		t.Fatalf("authenticate test caller: %v", err)
	}
	ctx := context.Background()
	w, err := s.Create(ctx, CreateInput{
		ActorID: p.ID, CallerID: p.CallerID, CollabCallerEpoch: p.CollabCallerEpoch,
		HarnessID: target, WorkspaceRoot: root, AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Send(ctx, SendInput{
		ActorID: p.ID, CallerID: p.CallerID, CollabCallerEpoch: p.CollabCallerEpoch,
		WorkerID: w.ID, Prompt: "review", PanelThread: thread,
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case emit := <-ready:
		return s, turn, emit, finish
	case <-time.After(5 * time.Second):
		t.Fatal("adapter did not start")
	}
	return nil, Turn{}, nil, nil
}

func TestPanelDoesNotAttachUnrelatedTurns(t *testing.T) {
	for _, tc := range []struct{ caller, target, thread string }{
		{harnesses.HarnessCodex, harnesses.HarnessAntigravity, ""},
		{harnesses.HarnessCodex, harnesses.HarnessDeepSeek, "alpha"},
		{harnesses.HarnessDeepSeek, harnesses.HarnessAntigravity, "alpha"},
	} {
		t.Run(tc.caller+"-"+tc.target, func(t *testing.T) {
			s, turn, emit, finish := startPanelTestTurn(t, tc.caller, tc.target, tc.thread)
			if turn.OpenPanel() {
				t.Fatal("unrelated dispatch requested a panel")
			}
			emit(AdapterEvent{Kind: "delta", ItemID: "one", VisibleDelta: "not in the panel"})
			if _, err := s.PanelTurn("alpha", turn.ID); testErrCode(err) != "not_found" {
				t.Fatalf("unexpected association: %v", err)
			}
			if a, err := s.PanelActivity(turn.ID, 0); err != nil || a.PreviewID != "" || a.Preview != "" {
				t.Fatalf("unexpected live buffer: %+v err=%v", a, err)
			}
			finish()
			if turn, _, _, err := s.Wait(context.Background(), turn.ID, "", 5*time.Second); err != nil || turn.State != TurnCompleted {
				t.Fatalf("unrelated turn: %s err=%v", turn.State, err)
			}
		})
	}
}

func TestPanelAGYVisibleDeltaToCommentaryAndFinal(t *testing.T) {
	s, turn, onEvent, finish := startPanelTestTurn(t, harnesses.HarnessCodex, harnesses.HarnessAntigravity, "alpha")
	if _, err := s.PanelTurn("alpha", turn.ID); err != nil {
		t.Fatal(err)
	}
	active := &acpActiveTurn{
		turnID: "native", onEvent: onEvent, acceptedSent: true,
		toolKinds: map[string]string{}, toolTitles: map[string]string{}, toolRawInputs: map[string]json.RawMessage{},
	}
	active.dispatched.Store(true)
	session := &acpSession{adapter: &acpWorkerAdapter{dialect: &antigravityACPDialect{}}, active: active, sessionID: "sid"}
	emit := func(update string) {
		session.handleSessionUpdate(nil, json.RawMessage(`{"sessionId":"sid","update":`+update+`}`))
	}
	activity := func(after int64) PanelActivity {
		t.Helper()
		a, err := s.PanelActivity(turn.ID, after)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	emit(`{"sessionUpdate":"agent_message_chunk","content":{"text":"A"}}`)
	first := activity(0)
	emit(`{"sessionUpdate":"agent_thought_chunk","content":{"text":"private_thought"}}`)
	emit(`{"sessionUpdate":"agent_message_chunk","content":{"text":"B"}}`)
	segment := activity(0)
	if first.Preview != "A" || first.PreviewID == "" || segment.PreviewID != first.PreviewID || segment.Preview != "A\n\nB" || segment.PreviewRevision != 2 {
		t.Fatalf("visible preview: %+v -> %+v", first, segment)
	}
	emit(`{"sessionUpdate":"tool_call","kind":"execute","title":"git diff","toolCallId":"tool1"}`)
	emit(`{"sessionUpdate":"tool_call_update","status":"completed","toolCallId":"tool1","content":[{"content":{"text":"raw_output\n[exit code: 2]"}}]}`)
	afterTool := activity(0)
	if afterTool.Preview != "" || len(afterTool.Commentaries) != 1 || afterTool.Commentaries[0].ItemID != segment.PreviewID || afterTool.Commentaries[0].Text != segment.Preview {
		t.Fatalf("preview not replaced by commentary: %+v", afterTool)
	}
	emit(`{"sessionUpdate":"agent_message_chunk","content":{"text":"A"}}`)
	next := activity(afterTool.Commentaries[0].Seq)
	if next.PreviewID == "" || next.PreviewID == segment.PreviewID || next.Preview != "A" || len(next.Commentaries) != 0 {
		t.Fatalf("next segment: %+v", next)
	}
	finish()
	terminal, _, _, err := s.Wait(context.Background(), turn.ID, "", 5*time.Second)
	if err != nil || terminal.State != TurnCompleted || !terminal.AnswerAvailable {
		t.Fatalf("final turn state=%s err=%v", terminal.State, err)
	}
	if a := activity(0); a.Preview != "" || len(a.Commentaries) != 1 {
		t.Fatalf("terminal retained stale preview or lost distinct commentary: %+v", a)
	}
	logs, _, err := s.store.ReadLogs(turn.ID, 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	var events []LogEntry
	for _, entry := range logs {
		if strings.Contains(entry.Summary, "private_thought") || strings.Contains(entry.Summary, "raw_output") || entry.Kind == "delta" {
			t.Fatalf("raw event leaked: %+v", entry)
		}
		if entry.ItemID == "tool1" || entry.Kind == "commentary" {
			events = append(events, entry)
		}
	}
	if len(events) != 3 || events[0].ItemID != first.PreviewID || events[1].ToolStatus != "running" || events[2].ToolStatus != "completed" || events[2].ExitCode == nil || *events[2].ExitCode != 2 {
		t.Fatalf("commentary and tool logs: %+v", events)
	}
}

func TestNonPanelACPTurnPreservesToolStatusAndCommentarySeparation(t *testing.T) {
	s, turn, onEvent, finish := startPanelTestTurn(t, harnesses.HarnessCodex, harnesses.HarnessAntigravity, "")
	active := &acpActiveTurn{
		turnID: "native-nonpanel", onEvent: onEvent, acceptedSent: true,
		toolKinds: map[string]string{}, toolTitles: map[string]string{}, toolRawInputs: map[string]json.RawMessage{},
	}
	active.dispatched.Store(true)
	session := &acpSession{adapter: &acpWorkerAdapter{dialect: &antigravityACPDialect{}}, active: active, sessionID: "sid"}
	emit := func(update string) {
		session.handleSessionUpdate(nil, json.RawMessage(`{"sessionId":"sid","update":`+update+`}`))
	}
	// Emit commentary text matching final answer "A\n\nB" before a tool boundary.
	emit(`{"sessionUpdate":"agent_message_chunk","content":{"text":"A\n\nB"}}`)
	emit(`{"sessionUpdate":"tool_call","kind":"execute","title":"go test","toolCallId":"tool1"}`)
	emit(`{"sessionUpdate":"tool_call_update","status":"completed","toolCallId":"tool1","content":[{"content":{"text":"ok\n[exit code: 0]"}}]}`)
	finish()
	terminal, _, _, err := s.Wait(context.Background(), turn.ID, "", 5*time.Second)
	if err != nil || terminal.State != TurnCompleted {
		t.Fatalf("terminal state=%s err=%v", terminal.State, err)
	}
	logs, _, err := s.store.ReadLogs(turn.ID, 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	var toolDone *LogEntry
	for i := range logs {
		if logs[i].ItemID == "tool1" && logs[i].ToolStatus == "completed" {
			toolDone = &logs[i]
		}
	}
	if toolDone == nil || toolDone.ExitCode == nil || *toolDone.ExitCode != 0 {
		t.Fatalf("non-panel ACP turn missing structured tool status/exit code: %+v", logs)
	}
	archived, _ := s.selectCommentaries(turn.ID, 0, true, 10)
	if len(archived) != 1 || archived[0].Text != "A\n\nB" {
		t.Fatalf("non-panel ACP turn lost tool-separated commentary matching final answer: %+v", archived)
	}
}

func TestArchiveTurnCommentariesRespectsProtocolFlagEvenWhenPanelLinked(t *testing.T) {
	s := &Service{turnCommentaries: map[string][]CommentaryEntry{}}
	nonACP := &runningTurn{
		turnID:                     "codex-panel",
		panelLinked:                true,
		preview:                    &panelPreview{},
		commentarySeparatedByTools: false,
		commentaries:               []CommentaryEntry{{Seq: 1, Text: "same final text"}},
	}
	s.archiveTurnCommentaries(nonACP, "same final text")
	if got, _ := s.selectCommentaries("codex-panel", 0, true, 10); len(got) != 0 {
		t.Fatalf("non-ACP panel turn failed to deduplicate final-matching commentary: %+v", got)
	}
	acpRT := &runningTurn{
		turnID:                     "acp-nonpanel",
		panelLinked:                false,
		commentarySeparatedByTools: true,
		commentaries:               []CommentaryEntry{{Seq: 1, Text: "same final text"}},
	}
	s.archiveTurnCommentaries(acpRT, "same final text")
	if got, _ := s.selectCommentaries("acp-nonpanel", 0, true, 10); len(got) != 1 {
		t.Fatalf("ACP turn dropped tool-separated commentary: %+v", got)
	}
}
