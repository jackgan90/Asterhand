package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type panelHarnessAdapter struct {
	*fakeAdapter
	id string
}

func (a *panelHarnessAdapter) HarnessID() string { return a.id }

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
	turn.panelAnswerItemIDs = []string{"ans-1", "ans-2"}
	body, err := json.Marshal(turn)
	if err != nil || strings.Contains(string(body), "alpha") || strings.Contains(string(body), "ans-1") {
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
	reopened, err := s.PanelTurn("alpha", turn.ID)
	if err != nil {
		t.Fatalf("reopened turn: %v", err)
	}
	if ids := reopened.PanelAnswerItemIDs(); len(ids) != 2 || ids[0] != "ans-1" || ids[1] != "ans-2" {
		t.Fatalf("reopened turn lost panel answer_item_ids: %v", ids)
	}
	if err := s.store.DeleteExpiredTerminalTurns(s.now().Add(SummaryRetention), nil); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.store.db.QueryRow("SELECT count(*) FROM turn_panel_threads").Scan(&count); err != nil || count != 0 {
		t.Fatalf("association count after retention = %d err=%v", count, err)
	}
	if err := s.store.db.QueryRow("SELECT count(*) FROM turn_panel_answer_items").Scan(&count); err != nil || count != 0 {
		t.Fatalf("answer_item_ids count after retention = %d err=%v", count, err)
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
	// Completed partial_answer for the active preview item clears live preview mid-turn
	// (e.g., Codex empty-phase agentMessage completed before subsequent tool calls),
	// whereas an unrelated item_id leaves the active preview untouched.
	p.observe(AdapterEvent{Kind: "partial_answer", ItemID: "other", Phase: "partial_answer", Summary: "ignored"})
	if p.id != "b" || p.text.String() != "new" {
		t.Fatalf("unrelated partial_answer cleared active preview: %+v", p)
	}
	p.observe(AdapterEvent{Kind: "partial_answer", ItemID: "b", Phase: "partial_answer", Summary: "new"})
	if p.id != "" || p.text.Len() != 0 || p.truncated || p.revision != 0 {
		t.Fatalf("matching partial_answer did not clear active preview cleanly: id=%q text=%q rev=%d", p.id, p.text.String(), p.revision)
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
			if a, err := s.PanelActivity(turn.ID, PanelActivityOptions{}); err != nil || a.PreviewID != "" || a.Preview != "" {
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
		a, err := s.PanelActivity(turn.ID, PanelActivityOptions{AfterCommentarySeq: after})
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
	if len(events) != 3 || events[0].ItemID != first.PreviewID || events[1].ToolStatus != "running" || events[2].ToolStatus != "failed" || events[2].ExitCode == nil || *events[2].ExitCode != 2 {
		t.Fatalf("commentary and tool logs: %+v", events)
	}
}

func TestPanelPreviewSurvivesAutoApprovalRunningEvent(t *testing.T) {
	var preview panelPreview
	preview.observe(AdapterEvent{Kind: "delta", ItemID: "msg-1", VisibleDelta: "Streaming draft"})
	preview.observe(AdapterEvent{Kind: "approval_auto", ItemID: "review:r1", ToolStatus: "running", Summary: "Codex Guardian reviewing: go test"})
	if preview.id != "msg-1" || preview.text.String() != "Streaming draft" {
		t.Fatalf("approval_auto running event must not clear active preview, got id=%q text=%q", preview.id, preview.text.String())
	}
	preview.observe(AdapterEvent{Kind: "command", ItemID: "cmd-1", ToolStatus: "running", Summary: "go test"})
	if preview.id != "" || preview.text.Len() != 0 {
		t.Fatalf("tool running event must still clear active preview, got id=%q text=%q", preview.id, preview.text.String())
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
		commentaries:               []CommentaryEntry{{Seq: 1, itemID: "m1", Text: "same final text"}},
	}
	s.archiveTurnCommentaries(nonACP, "same final text", []string{"m1"})
	if got, _ := s.selectCommentaries("codex-panel", 0, true, 10); len(got) != 0 {
		t.Fatalf("non-ACP panel turn failed to deduplicate final-matching commentary: %+v", got)
	}
	// Panel Codex turn: explicit commentary with DIFFERENT item_id from final_answer
	// must be preserved even when its text happens to match final_answer.
	codexExplicit := &runningTurn{
		turnID:                     "codex-panel-explicit",
		panelLinked:                true,
		preview:                    &panelPreview{},
		commentarySeparatedByTools: false,
		commentaries:               []CommentaryEntry{{Seq: 1, itemID: "c-explicit", Text: "Done."}},
	}
	s.archiveTurnCommentaries(codexExplicit, "Done.", []string{"final-item"})
	if got, _ := s.selectCommentaries("codex-panel-explicit", 0, true, 10); len(got) != 1 || got[0].itemID != "c-explicit" {
		t.Fatalf("panel Codex explicit commentary with same text was erroneously dropped: %+v", got)
	}
	// Non-panel Claude Code turn: partial_answer has native msg.ID while final_answer
	// has turnID+"_final". Text equality dedup must stay active to prevent duplicate wait output.
	claudeNonPanel := &runningTurn{
		turnID:                     "claude-nonpanel",
		panelLinked:                false,
		commentarySeparatedByTools: false,
		commentaries:               []CommentaryEntry{{Seq: 1, itemID: "msg_native_1", Text: "Final Claude answer"}},
	}
	s.archiveTurnCommentaries(claudeNonPanel, "Final Claude answer", []string{"claude_turn_final"})
	if got, _ := s.selectCommentaries("claude-nonpanel", 0, true, 10); len(got) != 0 {
		t.Fatalf("Claude non-panel turn regressed duplicate commentary: %+v", got)
	}
	acpRT := &runningTurn{
		turnID:                     "acp-nonpanel",
		panelLinked:                false,
		commentarySeparatedByTools: true,
		commentaries:               []CommentaryEntry{{Seq: 1, Text: "same final text"}},
	}
	s.archiveTurnCommentaries(acpRT, "same final text", nil)
	if got, _ := s.selectCommentaries("acp-nonpanel", 0, true, 10); len(got) != 1 {
		t.Fatalf("ACP turn dropped tool-separated commentary: %+v", got)
	}
}

func TestPanelCapabilityMatrixAnswerItemIDsAndCleanupTrigger(t *testing.T) {
	probe := &Service{}
	for _, allowed := range [][2]string{
		{harnesses.HarnessCodex, harnesses.HarnessAntigravity},
		{harnesses.HarnessCodex, harnesses.HarnessCodex},
		{harnesses.HarnessCodex, harnesses.HarnessClaudeCode},
		{harnesses.HarnessAntigravity, harnesses.HarnessCodex},
		{harnesses.HarnessAntigravity, harnesses.HarnessAntigravity},
		{harnesses.HarnessAntigravity, harnesses.HarnessClaudeCode},
	} {
		if !probe.supportsPanelView(allowed[0], allowed[1]) {
			t.Fatalf("capable pair (%s -> %s) must be allowed", allowed[0], allowed[1])
		}
	}
	for _, disallowed := range [][2]string{
		{harnesses.HarnessCodex, harnesses.HarnessDeepSeek},
		{harnesses.HarnessAntigravity, harnesses.HarnessDeepSeek},
		{harnesses.HarnessClaudeCode, harnesses.HarnessCodex},
		{harnesses.HarnessDeepSeek, harnesses.HarnessAntigravity},
	} {
		if probe.supportsPanelView(disallowed[0], disallowed[1]) {
			t.Fatalf("incapable pair (%s -> %s) must be rejected", disallowed[0], disallowed[1])
		}
	}

	// Verify selectFinalAnswerWithItems across all 4 candidate branches.
	if _, src, avail, _, ids := selectFinalAnswerWithItems(TurnCompleted, []NativeItem{
		{ItemID: "c1", Type: "agentMessage", Phase: "commentary", Text: "checking"},
		{ItemID: "f1", Type: "agentMessage", Phase: "final_answer", Text: "part1"},
		{ItemID: "f2", Type: "agentMessage", Phase: "final_answer", Text: "part2"},
	}); src != AnswerSourceFinal || !avail || len(ids) != 2 || ids[0] != "f1" || ids[1] != "f2" {
		t.Fatalf("explicit final_answer items mismatch: src=%s avail=%v ids=%v", src, avail, ids)
	}
	if _, src, avail, _, ids := selectFinalAnswerWithItems(TurnCompleted, []NativeItem{
		{ItemID: "c1", Type: "agentMessage", Phase: "commentary", Text: "step"},
		{ItemID: "u1", Type: "agentMessage", Phase: "", Text: "fallback answer"},
	}); src != AnswerSourceFallback || !avail || len(ids) != 1 || ids[0] != "u1" {
		t.Fatalf("empty-phase fallback items mismatch: src=%s avail=%v ids=%v", src, avail, ids)
	}
	if _, src, avail, _, ids := selectFinalAnswerWithItems(TurnCompleted, []NativeItem{
		{ItemID: "p1", Type: "agentMessage", Phase: "partial_answer", Text: "partial fallback"},
	}); src != AnswerSourceFallback || !avail || len(ids) != 1 || ids[0] != "p1" {
		t.Fatalf("partial_answer fallback items mismatch: src=%s avail=%v ids=%v", src, avail, ids)
	}
	if _, src, avail, partial, ids := selectFinalAnswerWithItems(TurnInterrupted, []NativeItem{
		{ItemID: "c1", Type: "agentMessage", Phase: "commentary", Text: "step"},
		{ItemID: "u2", Type: "agentMessage", Phase: "", Text: "interrupted draft"},
	}); src != AnswerSourceNone || avail || partial != "interrupted draft" || len(ids) != 1 || ids[0] != "u2" {
		t.Fatalf("interrupted partialOutput items mismatch: src=%s avail=%v partial=%q ids=%v", src, avail, partial, ids)
	}

	// End-to-end panel binding for both same-vendor (codex->codex, agy->agy)
	// and cross-vendor (antigravity->codex) pairs plus mixed-target thread listing.
	var nextItems []NativeItem
	var nextState = TurnCompleted
	makeStartFn := func(nativeID string) func(context.Context, ThreadHandle, TurnStartSpec, func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
		return func(_ context.Context, _ ThreadHandle, _ TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			ch := make(chan TurnOutcome, 1)
			items := append([]NativeItem(nil), nextItems...)
			st := nextState
			go func() {
				for _, it := range items {
					if it.Phase == "commentary" || it.Phase == "" {
						onEvent(AdapterEvent{Kind: "commentary", ItemID: it.ItemID, Phase: it.Phase, Summary: it.Text, Item: &it})
					} else if it.Phase == "final_answer" {
						onEvent(AdapterEvent{Kind: "final_answer", ItemID: it.ItemID, Phase: it.Phase, Summary: it.Text, Item: &it})
					}
				}
				ch <- TurnOutcome{State: st, NativeTurnID: nativeID, Items: items}
			}()
			return nativeID, ch, nil
		}
	}
	fa := &fakeAdapter{startFn: makeStartFn("codex-nt")}
	svc, hs, ws := setupTestService(t, fa)
	agyExe := filepath.Join(t.TempDir(), "agy.exe")
	if err := os.WriteFile(agyExe, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	svc.adapters[harnesses.HarnessAntigravity] = &panelHarnessAdapter{
		fakeAdapter: &fakeAdapter{startFn: makeStartFn("agy-nt")},
		id:          harnesses.HarnessAntigravity,
	}
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: harnesses.HarnessAntigravity, CollabWorkerEnabled: new(true), ManualPath: &agyExe,
	}); err != nil {
		t.Fatal(err)
	}
	w, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "codex-rev"})
	if err != nil {
		t.Fatal(err)
	}
	wAGY, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessAntigravity, WorkspaceRoot: ws.RootPath, Alias: "agy-rev"})
	if err != nil {
		t.Fatal(err)
	}

	// Same-vendor pair (codex -> codex) binds panel thread and opens on first dispatch.
	nextItems = []NativeItem{{ItemID: "self-1", Type: "agentMessage", Phase: "final_answer", Text: "self"}}
	selfTurn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_self", WorkerID: w.ID, CallerID: harnesses.HarnessCodex, PanelThread: "th-self", Prompt: "self",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !selfTurn.OpenPanel() {
		t.Fatal("codex -> codex first dispatch must bind desktop panel and set OpenPanel")
	}
	_, _, _, _ = svc.Wait(context.Background(), selfTurn.ID, ws.ID, 5*time.Second)
	if selfLoaded, err := svc.PanelTurn("th-self", selfTurn.ID); err != nil || len(selfLoaded.PanelAnswerItemIDs()) != 1 || selfLoaded.PanelAnswerItemIDs()[0] != "self-1" {
		t.Fatalf("codex -> codex panel turn/answer_item_ids mismatch: turn=%+v err=%v", selfLoaded, err)
	}

	// Mixed targets in one Antigravity conversation (codex + antigravity):
	// first dispatch opens the panel, second joins the same directory without reopening.
	nextItems = []NativeItem{
		{ItemID: "c-note", Type: "agentMessage", Phase: "commentary", Text: "Final text"},
		{ItemID: "m-empty", Type: "agentMessage", Phase: "", Text: "Final text"},
	}
	agTurn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_ag", WorkerID: w.ID, CallerID: harnesses.HarnessAntigravity, PanelThread: "th-ag", Prompt: "review",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !agTurn.OpenPanel() {
		t.Fatal("antigravity -> codex first dispatch must set OpenPanel")
	}
	_, _, _, _ = svc.Wait(context.Background(), agTurn.ID, ws.ID, 5*time.Second)
	nextItems = []NativeItem{{ItemID: "ag-self-1", Type: "agentMessage", Phase: "final_answer", Text: "agy reply"}}
	agSelfTurn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_ag_self", WorkerID: wAGY.ID, CallerID: harnesses.HarnessAntigravity, PanelThread: "th-ag", Prompt: "check",
	})
	if err != nil {
		t.Fatal(err)
	}
	if agSelfTurn.OpenPanel() {
		t.Fatal("second dispatch in already-opened conversation must not reopen panel")
	}
	_, _, _, _ = svc.Wait(context.Background(), agSelfTurn.ID, ws.ID, 5*time.Second)
	if mixed, err := svc.PanelWorkers("th-ag"); err != nil || len(mixed) != 2 {
		t.Fatalf("expected both codex and antigravity workers in shared thread, got %+v err=%v", mixed, err)
	}
	loaded, err := svc.PanelTurn("th-ag", agTurn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ids := loaded.PanelAnswerItemIDs(); len(ids) != 1 || ids[0] != "m-empty" {
		t.Fatalf("expected persisted answer_item_ids=[m-empty], got %v", ids)
	}
	// Verify public JSON serialization of Turn does NOT leak panelAnswerItemIDs.
	rawTurn, _ := json.Marshal(loaded)
	if strings.Contains(string(rawTurn), "m-empty") || strings.Contains(string(rawTurn), "answer_item") {
		t.Fatalf("public Turn JSON leaked panel answer_item_ids: %s", rawTurn)
	}
	// Deleting the turn must cascade-delete turn_panel_answer_items via trg_delete_panel_answer_items.
	if _, err := svc.store.db.Exec("DELETE FROM turns WHERE turn_id=?", agTurn.ID); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := svc.store.db.QueryRow("SELECT count(*) FROM turn_panel_answer_items WHERE turn_id=?", agTurn.ID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("trg_delete_panel_answer_items left %d orphan rows (err=%v)", remaining, err)
	}
}

func TestPanelIncrementalPreviewMultiChunkSkipAndLegacy(t *testing.T) {
	s, turn, emit, finish := startPanelTestTurn(t, harnesses.HarnessAntigravity, harnesses.HarnessCodex, "th-inc")
	defer finish()

	unit := "中文实时预览段落 `internal/workers/service_panel_activity.go`\n"
	longBody := strings.Repeat(unit, (80<<10)/len(unit)+1)
	emit(AdapterEvent{Kind: "delta", ItemID: "seg-1", VisibleDelta: longBody})

	var assembled strings.Builder
	cursor := ""
	chunks := 0
	for {
		a, err := s.PanelActivity(turn.ID, PanelActivityOptions{
			PreviewMode:   PanelPreviewModeIncremental,
			PreviewCursor: cursor,
		})
		if err != nil {
			t.Fatalf("chunk %d failed: %v", chunks, err)
		}
		if (chunks == 0 && a.PreviewDelta) || (chunks > 0 && !a.PreviewDelta) {
			t.Fatalf("chunk %d unexpected PreviewDelta=%v", chunks, a.PreviewDelta)
		}
		if a.PreviewTruncated || a.PreviewCursor == "" {
			t.Fatalf("unexpected truncation or empty cursor at chunk %d: %+v", chunks, a)
		}
		assembled.WriteString(a.Preview)
		cursor = a.PreviewCursor
		chunks++
		if !a.PreviewHasMore {
			break
		}
		if chunks > 16 {
			t.Fatalf("too many chunks for 80 KiB body")
		}
	}
	if chunks < 3 || assembled.String() != longBody {
		t.Fatalf("expected >=3 chunks matching exact body: chunks=%d got=%d want=%d", chunks, assembled.Len(), len(longBody))
	}

	idle, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: cursor})
	if err != nil || !idle.PreviewDelta || idle.Preview != "" || idle.PreviewCursor != cursor || idle.PreviewHasMore || idle.PreviewTruncated {
		t.Fatalf("caught-up poll mismatch: %+v err=%v", idle, err)
	}

	skipped, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeSkip})
	if err != nil || skipped.Preview != "" || skipped.PreviewID != "" || skipped.PreviewCursor != "" || skipped.PreviewDelta || skipped.PreviewHasMore || skipped.PreviewTruncated {
		t.Fatalf("skip mode must omit preview: %+v err=%v", skipped, err)
	}

	legacy, err := s.PanelActivity(turn.ID, PanelActivityOptions{})
	if err != nil || !legacy.PreviewTruncated || legacy.PreviewDelta || legacy.PreviewCursor != "" || legacy.PreviewHasMore || len(legacy.Preview) == 0 || len(legacy.Preview) > maxPanelPreviewChunkBytes {
		t.Fatalf("legacy mode mismatch: len=%d %+v err=%v", len(legacy.Preview), legacy, err)
	}
}

func TestPanelIncrementalPreviewSegmentResetValidationAndCap(t *testing.T) {
	s, turn, emit, finish := startPanelTestTurn(t, harnesses.HarnessAntigravity, harnesses.HarnessCodex, "th-inc-cap")
	defer finish()

	// Same-ItemID restart after clear allocates a new segmentSeq and resets cleanly.
	emit(AdapterEvent{Kind: "delta", ItemID: "seg-1", VisibleDelta: "initial-text"})
	first, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeIncremental})
	if err != nil || first.PreviewCursor == "" {
		t.Fatalf("initial read failed: %+v err=%v", first, err)
	}
	emit(AdapterEvent{Kind: "command", ItemID: "cmd-1", ToolStatus: "running", Summary: "go test"})
	cleared, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: first.PreviewCursor})
	if err != nil || cleared.Preview != "" || cleared.PreviewID != "" || cleared.PreviewCursor != "" || cleared.PreviewDelta {
		t.Fatalf("cleared segment mismatch: %+v err=%v", cleared, err)
	}
	emit(AdapterEvent{Kind: "delta", ItemID: "seg-1", VisibleDelta: "restarted-same-id"})
	restarted, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: first.PreviewCursor})
	if err != nil || restarted.PreviewDelta || restarted.Preview != "restarted-same-id" || restarted.PreviewCursor == "" || restarted.PreviewCursor == first.PreviewCursor {
		t.Fatalf("stale cursor after same-ID restart must reset to offset 0: %+v err=%v", restarted, err)
	}

	// Empty ItemID segment receives monotonic segmentSeq and supports incremental continuation.
	emit(AdapterEvent{Kind: "command", ItemID: "cmd-2", ToolStatus: "running", Summary: "go vet"})
	emit(AdapterEvent{Kind: "delta", ItemID: "", VisibleDelta: "anon-1"})
	a1, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeIncremental})
	if err != nil || a1.PreviewDelta || a1.Preview != "anon-1" || a1.PreviewCursor == "" {
		t.Fatalf("empty ItemID initial read failed: %+v err=%v", a1, err)
	}
	emit(AdapterEvent{Kind: "delta", ItemID: "", VisibleDelta: "-2"})
	a2, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: a1.PreviewCursor})
	if err != nil || !a2.PreviewDelta || a2.Preview != "-2" {
		t.Fatalf("empty ItemID incremental read failed: %+v err=%v", a2, err)
	}

	// Invalid cursors/modes return invalid_parameters.
	emit(AdapterEvent{Kind: "delta", ItemID: "utf8-seg", VisibleDelta: "中文测试"})
	u1, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeIncremental})
	if err != nil {
		t.Fatal(err)
	}
	segPrefix, _, _ := strings.Cut(u1.PreviewCursor, ":")
	for _, opts := range []PanelActivityOptions{
		{PreviewMode: "unknown"},
		{PreviewCursor: u1.PreviewCursor},
		{PreviewMode: PanelPreviewModeSkip, PreviewCursor: u1.PreviewCursor},
		{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: "bad"},
		{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: "0:0"},
		{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: segPrefix + ":-1"},
		{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: segPrefix + ":+1"},
		{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: segPrefix + ":1"},
		{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: segPrefix + ":999"},
	} {
		if _, err := s.PanelActivity(turn.ID, opts); testErrCode(err) != "invalid_parameters" {
			t.Fatalf("opts=%+v expected invalid_parameters, got %v", opts, err)
		}
	}

	// True 2 MiB overflow only reports PreviewTruncated on the final chunk and at the end boundary.
	emit(AdapterEvent{Kind: "delta", ItemID: "cap-seg", VisibleDelta: strings.Repeat("A", MaxResultBytes+128)})
	firstCap, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeIncremental})
	if err != nil || !firstCap.PreviewHasMore || firstCap.PreviewTruncated {
		t.Fatalf("intermediate chunk of 2 MiB overflow must not report PreviewTruncated early: %+v err=%v", firstCap, err)
	}
	capSeg, _, _ := strings.Cut(firstCap.PreviewCursor, ":")
	tailCur := capSeg + ":" + strings.Split(formatPreviewCursor(1, MaxResultBytes-16), ":")[1]
	lastCap, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: tailCur})
	if err != nil || !lastCap.PreviewDelta || lastCap.PreviewHasMore || !lastCap.PreviewTruncated || len(lastCap.Preview) != 16 {
		t.Fatalf("final chunk of 2 MiB overflow must set PreviewTruncated=true: %+v err=%v", lastCap, err)
	}
	atEndCap, err := s.PanelActivity(turn.ID, PanelActivityOptions{PreviewMode: PanelPreviewModeIncremental, PreviewCursor: lastCap.PreviewCursor})
	if err != nil || !atEndCap.PreviewDelta || atEndCap.Preview != "" || atEndCap.PreviewHasMore || !atEndCap.PreviewTruncated {
		t.Fatalf("poll at 2 MiB end must keep PreviewTruncated=true: %+v err=%v", atEndCap, err)
	}
}
