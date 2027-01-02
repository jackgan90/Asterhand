package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type claudeHookedWriter struct {
	base    io.WriteCloser
	mu      sync.Mutex
	onWrite func([]byte) error
}

func (w *claudeHookedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	fn := w.onWrite
	w.mu.Unlock()
	if fn != nil {
		if err := fn(p); err != nil {
			return 0, err
		}
	}
	return w.base.Write(p)
}

func (w *claudeHookedWriter) Close() error { return w.base.Close() }

type claudeHookedProc struct {
	*pipeFakeProc
	stdin   *claudeHookedWriter
	killErr error
	killed  atomic.Int32
}

func newClaudeHookedProc(killErr error) *claudeHookedProc {
	base := newPipeFakeProc()
	return &claudeHookedProc{
		pipeFakeProc: base,
		stdin:        &claudeHookedWriter{base: base.inWriter},
		killErr:      killErr,
	}
}

func (p *claudeHookedProc) Stdin() io.WriteCloser { return p.stdin }
func (p *claudeHookedProc) Kill() error {
	p.killed.Add(1)
	if p.killErr != nil {
		return p.killErr
	}
	return p.pipeFakeProc.Kill()
}

func newDirectClaudeSession(sid string) (*claudeSession, *pipeFakeProc, *claudeActiveTurn, *[]AdapterEvent) {
	proc := newPipeFakeProc()
	tr := newNDJSONRPCTransport(proc, ndjsonTransportConfig{StderrTailBytes: 4096})
	var mu sync.Mutex
	var events []AdapterEvent
	active := &claudeActiveTurn{
		turnID:        "clturn_1",
		attemptTurnID: "clturn_1",
		sessionID:     sid,
		done:          make(chan TurnOutcome, 1),
		onEvent: func(ev AdapterEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}
	sess := &claudeSession{
		sessionID: sid,
		proc:      proc,
		transport: tr,
		pending:   map[string]chan claudeControlReply{},
		active:    active,
	}
	return sess, proc, active, &events
}

func mustMarshalLine(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestClaudeStreamEventPreviewIsolationAndBlockIDs(t *testing.T) {
	const sid = "sid-stream-1"
	sess, proc, active, events := newDirectClaudeSession(sid)
	defer proc.finish()

	feed := func(v any) { sess.handleLine(proc, mustMarshalLine(t, v)) }
	// Wrong session_id frames are ignored completely.
	feed(map[string]any{"type": "stream_event", "session_id": "other-sid", "event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "WRONG_SID"}}})
	feed(map[string]any{"type": "assistant", "session_id": "other-sid", "message": map[string]any{"id": "msg_bad", "content": []map[string]any{{"type": "text", "text": "WRONG_SID"}}}})
	// Top-level message with non-contiguous block indices: 0 whitespace text, 1 thinking, 2 text, 3 tool_use, 4 text.
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_A"}}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text"}}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "   "}}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_stop", "index": 0}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "thinking"}}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "thinking_delta", "text": "SECRET_THINKING"}}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "signature_delta", "signature": "sig"}}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_start", "index": 2, "content_block": map[string]any{"type": "text"}}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_delta", "index": 2, "delta": map[string]any{"type": "text_delta", "text": "Alpha"}}})
	// Interleaved subagent frames (parent_tool_use_id != "") must stay isolated.
	feed(map[string]any{"type": "stream_event", "session_id": sid, "parent_tool_use_id": "tu_sub", "event": map[string]any{"type": "content_block_delta", "index": 2, "delta": map[string]any{"type": "text_delta", "text": "SUBAGENT_LEAK"}}})
	feed(map[string]any{"type": "assistant", "session_id": sid, "parent_tool_use_id": "tu_sub", "message": map[string]any{"id": "msg_sub", "content": []map[string]any{{"type": "text", "text": "SUBAGENT_TEXT"}}}})
	feed(map[string]any{"type": "user", "session_id": sid, "parent_tool_use_id": "tu_sub", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "tu_sub_child"}}}})
	// Tool input_json_delta must not emit VisibleDelta.
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_start", "index": 3, "content_block": map[string]any{"type": "tool_use", "name": "mcp__github__search_issues"}}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_delta", "index": 3, "delta": map[string]any{"type": "input_json_delta", "partial_json": `{"q":"bug"}`}}})
	// Assistant frames: whitespace block (ord 0) skipped, Alpha gets msg_A:text:1, MCP tool gets kind=mcp, Beta gets msg_A:text:2.
	feed(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{"id": "msg_A", "content": []map[string]any{{"type": "text", "text": "  \n"}}}})
	feed(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{"id": "msg_A", "content": []map[string]any{{"type": "text", "text": "Alpha"}}}})
	feed(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{"id": "msg_A", "content": []map[string]any{{"type": "tool_use", "id": "tu_mcp", "name": "mcp__github__search_issues", "input": map[string]any{"q": "bug"}}}}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_start", "index": 4, "content_block": map[string]any{"type": "text"}}})
	feed(map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "content_block_delta", "index": 4, "delta": map[string]any{"type": "text_delta", "text": "Beta"}}})
	feed(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{"id": "msg_A", "content": []map[string]any{{"type": "text", "text": "Beta"}}}})

	var visibleDeltas [][2]string
	var mcpStarted bool
	for _, ev := range *events {
		if ev.VisibleDelta != "" {
			visibleDeltas = append(visibleDeltas, [2]string{ev.ItemID, ev.VisibleDelta})
		}
		if ev.Kind == "mcp" && ev.ItemID == "tu_mcp" && ev.Summary == "MCP: github/search_issues" && ev.ToolStatus == "running" {
			mcpStarted = true
		}
		if strings.Contains(ev.VisibleDelta+ev.Summary, "SECRET_THINKING") || strings.Contains(ev.VisibleDelta+ev.Summary, "SUBAGENT") || strings.Contains(ev.VisibleDelta+ev.Summary, "WRONG_SID") {
			t.Fatalf("leaked isolated frame into event: %+v", ev)
		}
	}
	wantDeltas := [][2]string{{"msg_A:text:0", "   "}, {"msg_A:text:1", "Alpha"}, {"msg_A:text:2", "Beta"}}
	if !slices.Equal(visibleDeltas, wantDeltas) {
		t.Fatalf("visibleDeltas = %v, want %v", visibleDeltas, wantDeltas)
	}
	if !mcpStarted {
		t.Fatalf("expected mcp tool_use event, got %+v", *events)
	}
	if len(active.items) != 2 || active.items[0].ItemID != "msg_A:text:1" || active.items[0].Phase != "commentary" || active.items[1].ItemID != "msg_A:text:2" {
		t.Fatalf("unexpected active items: %+v", active.items)
	}
	if k, s := summarizeClaudeToolUse("NotebookEdit", json.RawMessage(`{"notebook_path":"nb.ipynb"}`)); k != "edit" || s != "NotebookEdit nb.ipynb" {
		t.Fatalf("NotebookEdit summary = (%q, %q)", k, s)
	}
	if k, s := summarizeClaudeToolUse("mcp__solo", json.RawMessage(`{}`)); k != "mcp" || s != "MCP: mcp__solo" {
		t.Fatalf("mcp__solo summary = (%q, %q)", k, s)
	}
}

func TestClaudeCommentaryVsFinalAndInterruptedSemantics(t *testing.T) {
	runCase := func(t *testing.T, feedFn func(sess *claudeSession, proc *pipeFakeProc, active *claudeActiveTurn)) TurnOutcome {
		t.Helper()
		sess, proc, active, _ := newDirectClaudeSession("sid-sem")
		defer proc.finish()
		feedFn(sess, proc, active)
		return <-active.done
	}
	emit := func(t *testing.T, sess *claudeSession, proc *pipeFakeProc, v any) {
		sess.handleLine(proc, mustMarshalLine(t, v))
	}

	// 1. Pre-tool commentary -> tool -> interrupt: pre-tool stays commentary, NOT partialOutput.
	out1 := runCase(t, func(sess *claudeSession, proc *pipeFakeProc, active *claudeActiveTurn) {
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m1", "content": []map[string]any{{"type": "text", "text": "Checking files..."}}}})
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m1", "content": []map[string]any{{"type": "tool_use", "id": "t1", "name": "Read", "input": map[string]any{"file_path": "a.go"}}}}})
		active.interrupted = true
		emit(t, sess, proc, map[string]any{"type": "result", "session_id": "sid-sem", "is_error": false, "result": ""})
	})
	if _, _, avail, partial, ids := selectFinalAnswerWithItems(out1.State, out1.Items); avail || partial != "" || len(ids) != 0 {
		t.Fatalf("case 1 leaked pre-tool commentary as partialOutput: avail=%v partial=%q ids=%v", avail, partial, ids)
	}

	// 1b. Pre-tool commentary -> content_block_start(tool_use) -> interrupt mid-input (no assistant(tool_use)): still commentary, NOT partialOutput.
	out1b := runCase(t, func(sess *claudeSession, proc *pipeFakeProc, active *claudeActiveTurn) {
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m1", "content": []map[string]any{{"type": "text", "text": "Preparing file edit..."}}}})
		emit(t, sess, proc, map[string]any{"type": "stream_event", "session_id": "sid-sem", "event": map[string]any{"type": "content_block_start", "index": 2, "content_block": map[string]any{"type": "tool_use", "name": "Write"}}})
		emit(t, sess, proc, map[string]any{"type": "stream_event", "session_id": "sid-sem", "event": map[string]any{"type": "content_block_delta", "index": 2, "delta": map[string]any{"type": "input_json_delta", "partial_json": `{"file_path":"a.go"`}}})
		active.interrupted = true
		emit(t, sess, proc, map[string]any{"type": "result", "session_id": "sid-sem", "is_error": false, "result": ""})
	})
	if _, _, avail, partial, ids := selectFinalAnswerWithItems(out1b.State, out1b.Items); avail || partial != "" || len(ids) != 0 {
		t.Fatalf("case 1b leaked pre-tool commentary interrupted mid-tool-input: avail=%v partial=%q ids=%v", avail, partial, ids)
	}

	// 2. Pre-tool commentary -> tool -> empty success result: NOT promoted to final answer.
	out2 := runCase(t, func(sess *claudeSession, proc *pipeFakeProc, _ *claudeActiveTurn) {
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m1", "content": []map[string]any{{"type": "text", "text": "Running check"}}}})
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m1", "content": []map[string]any{{"type": "tool_use", "id": "t1", "name": "Read", "input": map[string]any{"file_path": "a.go"}}}}})
		emit(t, sess, proc, map[string]any{"type": "result", "session_id": "sid-sem", "is_error": false, "result": ""})
	})
	if ans, _, avail, _, ids := selectFinalAnswerWithItems(out2.State, out2.Items); avail || ans != "" || len(ids) != 0 {
		t.Fatalf("case 2 promoted pre-tool commentary: avail=%v ans=%q ids=%v", avail, ans, ids)
	}

	// 3. Pre-tool -> tool -> 2 post-tool blocks -> interrupt: last block selected as partialOutput.
	out3 := runCase(t, func(sess *claudeSession, proc *pipeFakeProc, active *claudeActiveTurn) {
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m1", "content": []map[string]any{{"type": "text", "text": "Step 1"}, {"type": "tool_use", "id": "t1", "name": "Read", "input": map[string]any{"file_path": "a.go"}}}}})
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m2", "content": []map[string]any{{"type": "text", "text": "Draft 1"}, {"type": "text", "text": "Draft 2"}}}})
		active.interrupted = true
		emit(t, sess, proc, map[string]any{"type": "result", "session_id": "sid-sem", "is_error": false, "result": ""})
	})
	if _, _, avail, partial, ids := selectFinalAnswerWithItems(out3.State, out3.Items); avail || partial != "Draft 2" || !slices.Equal(ids, []string{"m2:text:1"}) {
		t.Fatalf("case 3 mismatch: avail=%v partial=%q ids=%v", avail, partial, ids)
	}

	// 4. Pre-tool commentary identical text to final answer: only post-tool ID archived-deduped.
	out4 := runCase(t, func(sess *claudeSession, proc *pipeFakeProc, _ *claudeActiveTurn) {
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m1", "content": []map[string]any{{"type": "text", "text": "Done"}, {"type": "tool_use", "id": "t1", "name": "Read", "input": map[string]any{"file_path": "a.go"}}}}})
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m2", "content": []map[string]any{{"type": "text", "text": "Done"}}}})
		emit(t, sess, proc, map[string]any{"type": "result", "session_id": "sid-sem", "is_error": false, "result": "Done"})
	})
	ans4, src4, avail4, _, ids4 := selectFinalAnswerWithItems(out4.State, out4.Items)
	if !avail4 || src4 != AnswerSourceFinal || ans4 != "Done" || !slices.Equal(ids4, []string{"m2:text:0"}) {
		t.Fatalf("case 4 mismatch: avail=%v src=%s ans=%q ids=%v", avail4, src4, ans4, ids4)
	}

	// 5. Multi-block \n\n final answer: both trailing IDs upgraded & stripped from archived commentaries while pre-tool stays.
	out5 := runCase(t, func(sess *claudeSession, proc *pipeFakeProc, _ *claudeActiveTurn) {
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m1", "content": []map[string]any{{"type": "text", "text": "Pre"}, {"type": "tool_use", "id": "t1", "name": "Read", "input": map[string]any{"file_path": "a.go"}}}}})
		emit(t, sess, proc, map[string]any{"type": "assistant", "session_id": "sid-sem", "message": map[string]any{"id": "m2", "content": []map[string]any{{"type": "text", "text": "Part A"}, {"type": "text", "text": "Part B"}}}})
		emit(t, sess, proc, map[string]any{"type": "result", "session_id": "sid-sem", "is_error": false, "result": "Part A\n\nPart B"})
	})
	ans5, src5, avail5, _, ids5 := selectFinalAnswerWithItems(out5.State, out5.Items)
	if !avail5 || src5 != AnswerSourceFinal || ans5 != "Part A\n\nPart B" || !slices.Equal(ids5, []string{"m2:text:0", "m2:text:1"}) {
		t.Fatalf("case 5 mismatch: avail=%v src=%s ans=%q ids=%v", avail5, src5, ans5, ids5)
	}
	svc := &Service{turnCommentaries: map[string][]CommentaryEntry{}}
	rt := &runningTurn{
		turnID:      "t-multi",
		panelLinked: true,
		commentaries: []CommentaryEntry{
			{itemID: "m1:text:0", Seq: 1, Text: "Pre"},
			{itemID: "m2:text:0", Seq: 2, Text: "Part A"},
			{itemID: "m2:text:1", Seq: 3, Text: "Part B"},
		},
	}
	svc.archiveTurnCommentaries(rt, ans5, ids5)
	if kept := svc.turnCommentaries["t-multi"]; len(kept) != 1 || kept[0].itemID != "m1:text:0" {
		t.Fatalf("archiveTurnCommentaries must strip all trailing answer_item_ids and keep pre-tool: %+v", kept)
	}
}

func TestClaudeCanUseToolMetaAndNormalization(t *testing.T) {
	bashReq := parseClaudeInteractionRequestWithMeta(claudeCanUseToolMeta{
		ToolName:       "Bash",
		DecisionReason: "Command requires explicit approval",
		BlockedPath:    `C:\outside\secret.txt`,
	}, json.RawMessage(`{"command":"type C:\\outside\\secret.txt","description":"Inspect marker"}`))
	if bashReq.Reason != "Command requires explicit approval — Inspect marker" || !slices.Contains(bashReq.Paths, `C:\outside\secret.txt`) {
		t.Fatalf("unexpected Bash normalization: %+v", bashReq)
	}

	writeIncomplete := parseClaudeInteractionRequestWithMeta(claudeCanUseToolMeta{ToolName: "Write"}, json.RawMessage(`{}`))
	if !writeIncomplete.ScopeIncomplete {
		t.Fatalf("Write without path must set ScopeIncomplete: %+v", writeIncomplete)
	}
	if risk := EvaluateInteractionRisk(t.TempDir(), t.TempDir(), harnesses.AccessWorkspaceWrite, writeIncomplete); risk.RiskLevel != "high" {
		t.Fatalf("ScopeIncomplete Write risk = %q, want high", risk.RiskLevel)
	}

	for _, tc := range []struct {
		name       string
		meta       claudeCanUseToolMeta
		input      string
		wantWrite  []string
		wantRead   []string
		wantNet    bool
		wantTarget string
	}{
		{"Edit", claudeCanUseToolMeta{ToolName: "Edit"}, `{"file_path":"pkg/a.go"}`, []string{"pkg/a.go"}, nil, false, ""},
		{"NotebookEdit", claudeCanUseToolMeta{ToolName: "NotebookEdit", BlockedPath: "outside.ipynb"}, `{"notebook_path":"a.ipynb"}`, []string{"a.ipynb", "outside.ipynb"}, nil, false, ""},
		{"Read", claudeCanUseToolMeta{ToolName: "Read"}, `{"file_path":"docs/spec.md"}`, nil, []string{"docs/spec.md"}, false, ""},
		{"Glob", claudeCanUseToolMeta{ToolName: "Glob"}, `{"path":"internal/workers"}`, nil, []string{"internal/workers"}, false, ""},
		{"Grep", claudeCanUseToolMeta{ToolName: "Grep"}, `{"path":"web/panel"}`, nil, []string{"web/panel"}, false, ""},
		{"WebFetch", claudeCanUseToolMeta{ToolName: "WebFetch"}, `{"url":"https://user:pass@api.example.com:8443/files/src%2Fmain.go?token=secret#frag"}`, nil, nil, true, "https://api.example.com:8443/files/src%2Fmain.go"},
		{"WebSearch", claudeCanUseToolMeta{ToolName: "WebSearch"}, `{"query":"golang escaped path"}`, nil, nil, true, ""},
	} {
		got := parseClaudeInteractionRequestWithMeta(tc.meta, json.RawMessage(tc.input))
		if !slices.Equal(got.WritePaths, tc.wantWrite) || !slices.Equal(got.ReadPaths, tc.wantRead) ||
			got.NetworkRequested != tc.wantNet || got.NetworkTarget != tc.wantTarget || got.ScopeIncomplete {
			t.Fatalf("%s normalization mismatch: %+v", tc.name, got)
		}
		if strings.Contains(got.Summary, "secret") || strings.Contains(got.Summary, "pass") {
			t.Fatalf("%s summary leaked credentials/query: %q", tc.name, got.Summary)
		}
	}

	// End-to-end handleControlRequest passes outer can_use_tool metadata to InteractionHandler.
	sess, proc, active, _ := newDirectClaudeSession("sid-ctrl")
	defer proc.finish()
	gotReq := make(chan InteractionRequest, 1)
	active.onInteraction = func(_ context.Context, req InteractionRequest) (InteractionDecision, error) {
		gotReq <- req
		return InteractionDecision{Decision: DecisionAllowOnce}, nil
	}
	go func() { _, _ = io.Copy(io.Discard, proc.inR) }()
	sess.handleLine(proc, mustMarshalLine(t, map[string]any{
		"type":       "control_request",
		"request_id": "req_ctrl_1",
		"request": map[string]any{
			"subtype":         "can_use_tool",
			"tool_name":       "Write",
			"decision_reason": "Outside allowed working directories",
			"blocked_path":    `C:\tmp\blocked.txt`,
			"input":           map[string]any{"file_path": `C:\tmp\blocked.txt`},
		},
	}))
	ireq := <-gotReq
	if ireq.Reason != "Outside allowed working directories" || !slices.Equal(ireq.WritePaths, []string{`C:\tmp\blocked.txt`}) {
		t.Fatalf("handleControlRequest dropped can_use_tool meta: %+v", ireq)
	}
}

func TestClaudeScopeIncompleteDisablesSessionAutoApprove(t *testing.T) {
	decided := make(chan InteractionDecision, 1)
	svc, hs, ws := setupTestService(t, nil)
	claudeExe := filepath.Join(t.TempDir(), "claude.exe")
	if err := os.WriteFile(claudeExe, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	svc.adapters[harnesses.HarnessClaudeCode] = &panelHarnessAdapter{
		id: harnesses.HarnessClaudeCode,
		fakeAdapter: &fakeAdapter{
			startFn: func(_ context.Context, _ ThreadHandle, spec TurnStartSpec, _ func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				ch := make(chan TurnOutcome, 1)
				go func() {
					ireq := parseClaudeInteractionRequestWithMeta(claudeCanUseToolMeta{ToolName: "Write"}, json.RawMessage(`{}`))
					d, _ := spec.OnInteraction(context.Background(), ireq)
					decided <- d
					ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: "cl-scope-1"}
				}()
				return "cl-scope-1", ch, nil
			},
		},
	}
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: harnesses.HarnessClaudeCode, CollabWorkerEnabled: new(true), AllowWorkspaceWrite: new(true), ManualPath: &claudeExe,
	}); err != nil {
		t.Fatal(err)
	}
	w, err := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman, Alias: "cl-scope",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Pre-enable SessionAutoApprove: ScopeIncomplete Write must NOT be auto-approved and must mark AllowSessionOK=false.
	w.SessionAutoApprove = true
	if err := svc.store.SaveWorker(w); err != nil {
		t.Fatal(err)
	}
	trn, err := svc.Send(context.Background(), SendInput{OperationID: "op_scope_1", WorkerID: w.ID, Prompt: "write"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(svc.ListHumanInteractions()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	items := svc.ListHumanInteractions()
	if len(items) != 1 || items[0].AllowSessionOK || items[0].RiskLevel != "high" {
		t.Fatalf("ScopeIncomplete Write must enter human queue with AllowSessionOK=false and risk=high: %+v", items)
	}
	if _, err := svc.DecideInteractionHuman(items[0].RequestID, InteractionDecision{Decision: DecisionAllowSession, Actor: "human"}); err == nil {
		t.Fatal("ScopeIncomplete Write must reject allow_session decision")
	}
	if _, err := svc.DecideInteractionHuman(items[0].RequestID, InteractionDecision{Decision: DecisionDeny, Message: "no path", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.Wait(context.Background(), trn.ID, ws.ID, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	waitWorkerTurnReleased(t, svc, trn.ID)
	if d := <-decided; d.Decision != DecisionDeny {
		t.Fatalf("expected human deny, got %+v", d)
	}
}

func TestClaudeSteerConcurrencyAndInFlightGuard(t *testing.T) {
	adapter := NewClaudeAdapter()
	// 1. Write error rolls back steerInFlight and leaves steered=false (LocalClose=false).
	sess, _, active, _ := newDirectClaudeSession("sid-st")
	hp := newClaudeHookedProc(nil)
	defer hp.finish()
	sess.proc = hp
	sess.transport = newNDJSONRPCTransport(hp, ndjsonTransportConfig{StderrTailBytes: 4096})
	h := ThreadHandle{ProcessRef: sess}

	hp.stdin.onWrite = func([]byte) error { return errors.New("write boom") }
	if err := adapter.SteerTurn(context.Background(), h, active.turnID, "fail once"); err == nil {
		t.Fatal("expected write error")
	}
	sess.handleLine(hp, mustMarshalLine(t, map[string]any{"type": "result", "session_id": "sid-st", "is_error": false, "result": "ok"}))
	if out := <-active.done; out.LocalClose {
		t.Fatalf("failed steer write must not trigger LocalClose: %+v", out)
	}
	// Inactive turn rejected before write (0 bytes written).
	var wrote int
	hp.stdin.onWrite = func([]byte) error { wrote++; return nil }
	if err := adapter.SteerTurn(context.Background(), h, active.turnID, "too late"); err == nil || wrote != 0 {
		t.Fatalf("inactive turn steer err=%v wrote=%d", err, wrote)
	}

	// 2. Steer + tool_result + second failed steer still sets LocalClose=true (conservative eviction).
	active2 := &claudeActiveTurn{turnID: "clturn_2", sessionID: "sid-st", done: make(chan TurnOutcome, 1)}
	sess.mu.Lock()
	sess.active = active2
	sess.mu.Unlock()
	go func() { _, _ = io.Copy(io.Discard, hp.inR) }()
	hp.stdin.onWrite = nil
	if err := adapter.SteerTurn(context.Background(), h, "clturn_2", "steer 1"); err != nil {
		t.Fatalf("steer 1 failed: %v", err)
	}
	// tool_result must NOT clear steered flag.
	sess.handleLine(hp, mustMarshalLine(t, map[string]any{"type": "user", "session_id": "sid-st", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "tu_1"}}}}))
	hp.stdin.onWrite = func([]byte) error { return errors.New("second fail") }
	_ = adapter.SteerTurn(context.Background(), h, "clturn_2", "steer 2 fail")
	sess.handleLine(hp, mustMarshalLine(t, map[string]any{"type": "result", "session_id": "sid-st", "is_error": false, "result": "done"}))
	if out := <-active2.done; !out.LocalClose {
		t.Fatalf("steered turn after tool_result must still set LocalClose=true: %+v", out)
	}

	// 3. In-flight steer blocked in Stdin().Write when handleResult arrives sets LocalClose=true.
	active3 := &claudeActiveTurn{turnID: "clturn_3", sessionID: "sid-st", done: make(chan TurnOutcome, 1)}
	sess.mu.Lock()
	sess.active = active3
	sess.mu.Unlock()
	writeEntered := make(chan struct{})
	releaseWrite := make(chan struct{})
	hp.stdin.onWrite = func([]byte) error {
		close(writeEntered)
		<-releaseWrite
		return nil
	}
	steerDone := make(chan error, 1)
	go func() { steerDone <- adapter.SteerTurn(context.Background(), h, "clturn_3", "in-flight") }()
	<-writeEntered
	sess.handleLine(hp, mustMarshalLine(t, map[string]any{"type": "result", "session_id": "sid-st", "is_error": false, "result": "finished-mid-steer"}))
	out3 := <-active3.done
	close(releaseWrite)
	<-steerDone
	if !out3.LocalClose {
		t.Fatalf("in-flight steer at result must set LocalClose=true: %+v", out3)
	}
}

type claudeSteerTestHarness struct {
	mu          sync.Mutex
	spawns      [][]string
	procs       []*claudeHookedProc
	holdTurn    chan struct{}
	releaseTurn chan struct{}
	releaseOnce sync.Once
	holdNext    atomic.Bool
}

func (h *claudeSteerTestHarness) releaseCurrent() {
	h.mu.Lock()
	relCh := h.releaseTurn
	h.mu.Unlock()
	if relCh != nil {
		h.releaseOnce.Do(func() { close(relCh) })
	}
}

func (h *claudeSteerTestHarness) armHold(t *testing.T) {
	t.Helper()
	h.mu.Lock()
	h.holdTurn = make(chan struct{})
	h.releaseTurn = make(chan struct{})
	h.releaseOnce = sync.Once{}
	h.mu.Unlock()
	h.holdNext.Store(true)
	t.Cleanup(h.releaseCurrent)
}

func (h *claudeSteerTestHarness) waitHeldAndRelease(t *testing.T, svc *Service, turnID, wsID string, onHeld func()) {
	t.Helper()
	h.mu.Lock()
	holdCh := h.holdTurn
	h.mu.Unlock()
	select {
	case <-holdCh:
	case <-time.After(5 * time.Second):
		h.releaseCurrent()
		t.Fatalf("timed out waiting for turn %s to reach held state", turnID)
	}
	waitTurnSteerable(t, svc, turnID, wsID)
	onHeld()
	h.releaseCurrent()
}

func waitTurnSteerable(t *testing.T, svc *Service, turnID, wsID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		trn, err := svc.GetTurn(turnID, wsID)
		svc.mu.Lock()
		rt := svc.activeTurns[turnID]
		ready := err == nil && trn.State == TurnRunning && rt != nil && rt.handle != nil && rt.nativeTurnID != ""
		svc.mu.Unlock()
		if ready {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for turn %s to become steerable", turnID)
}

func newClaudeSteerServiceFixture(t *testing.T) (*Service, harnesses.DelegatedWorkspace, Worker, *claudeSteerTestHarness) {
	t.Helper()
	h := &claudeSteerTestHarness{}
	adapter := &ClaudeAdapter{
		spawn: func(_ string, args []string, _ string, _ []string) (workerProcess, error) {
			p := newClaudeHookedProc(nil)
			t.Cleanup(p.finish)
			h.mu.Lock()
			h.spawns = append(h.spawns, append([]string(nil), args...))
			h.procs = append(h.procs, p)
			h.mu.Unlock()
			var sid string
			for i := 0; i < len(args)-1; i++ {
				if args[i] == "--session-id" || args[i] == "--resume" {
					sid = args[i+1]
				}
			}
			go func() {
				defer p.finish()
				var inTurn atomic.Bool
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					var m map[string]any
					if json.Unmarshal(sc.Bytes(), &m) != nil {
						continue
					}
					if m["type"] == "control_request" {
						reqID, _ := m["request_id"].(string)
						writeJSONLine(p.outW, map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": reqID}})
					} else if m["type"] == "user" {
						if !inTurn.CompareAndSwap(false, true) {
							continue // Consume mid-turn steer frame without starting a second turn.
						}
						if h.holdNext.CompareAndSwap(true, false) {
							h.mu.Lock()
							holdCh, relCh := h.holdTurn, h.releaseTurn
							h.mu.Unlock()
							go func() {
								writeJSONLine(p.outW, map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "message_start", "message": map[string]any{"id": "m1"}}})
								close(holdCh)
								<-relCh
								inTurn.Store(false)
								writeJSONLine(p.outW, map[string]any{"type": "result", "session_id": sid, "is_error": false, "result": "ok"})
							}()
							continue
						}
						writeJSONLine(p.outW, map[string]any{"type": "stream_event", "session_id": sid, "event": map[string]any{"type": "message_start", "message": map[string]any{"id": "m1"}}})
						inTurn.Store(false)
						writeJSONLine(p.outW, map[string]any{"type": "result", "session_id": sid, "is_error": false, "result": "ok"})
					}
				}
			}()
			return p, nil
		},
	}
	svc, hs, ws := setupTestService(t, nil)
	svc.adapters[harnesses.HarnessClaudeCode] = adapter
	claudeExe := filepath.Join(t.TempDir(), "claude.exe")
	if err := os.WriteFile(claudeExe, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: harnesses.HarnessClaudeCode, CollabWorkerEnabled: new(true), ManualPath: &claudeExe,
	}); err != nil {
		t.Fatal(err)
	}
	w, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws.RootPath, Alias: "cl-evict"})
	if err != nil {
		t.Fatal(err)
	}
	return svc, ws, w, h
}

func TestClaudeSteerServiceEvictionResumeAndPrecedence(t *testing.T) {
	svc, ws, w, h := newClaudeSteerServiceFixture(t)

	// Turns 1 & 2 (unsteered) reuse the same resident process.
	for i, op := range []string{"op_t1", "op_t2"} {
		turn, err := svc.Send(context.Background(), SendInput{OperationID: op, WorkerID: w.ID, Prompt: "plain"})
		if err != nil {
			t.Fatalf("turn %d send: %v", i+1, err)
		}
		if got, _, _, err := svc.Wait(context.Background(), turn.ID, ws.ID, 5*time.Second); err != nil || got.State != TurnCompleted {
			t.Fatalf("turn %d wait: state=%s err=%v", i+1, got.State, err)
		}
		waitWorkerTurnReleased(t, svc, turn.ID)
	}
	if len(h.spawns) != 1 {
		t.Fatalf("expected 1 spawn across 2 unsteered turns, got %d", len(h.spawns))
	}

	// Turn 3 (steered) completes, calls ForceKill + evicts resident; Turn 4 respawns with --resume.
	h.armHold(t)
	t3, err := svc.Send(context.Background(), SendInput{OperationID: "op_t3", WorkerID: w.ID, Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	h.waitHeldAndRelease(t, svc, t3.ID, ws.ID, func() {
		if _, err := svc.SteerTurn(context.Background(), SteerInput{TurnID: t3.ID, WorkspaceID: ws.ID, Text: "adjust"}); err != nil {
			t.Errorf("SteerTurn: %v", err)
		}
	})
	if got3, _, _, err := svc.Wait(context.Background(), t3.ID, ws.ID, 5*time.Second); err != nil || got3.State != TurnCompleted {
		t.Fatalf("turn 3 wait: state=%s err=%v", got3.State, err)
	}
	waitWorkerTurnReleased(t, svc, t3.ID)
	if h.procs[0].killed.Load() == 0 {
		t.Fatal("steered turn must call ForceKill on resident process")
	}
	t4, err := svc.Send(context.Background(), SendInput{OperationID: "op_t4", WorkerID: w.ID, Prompt: "next"})
	if err != nil {
		t.Fatal(err)
	}
	if got4, _, _, err := svc.Wait(context.Background(), t4.ID, ws.ID, 5*time.Second); err != nil || got4.State != TurnCompleted {
		t.Fatalf("turn 4 wait: state=%s err=%v", got4.State, err)
	}
	waitWorkerTurnReleased(t, svc, t4.ID)
	if len(h.spawns) != 2 || !slices.Contains(h.spawns[1], "--resume") {
		t.Fatalf("expected respawn with --resume after steered eviction, spawns=%v", h.spawns)
	}

	// ForceKill failure on steered turn enters reconciliation_required (process_stop_unconfirmed).
	h.procs[1].killErr = errors.New("job still alive")
	h.armHold(t)
	t5, err := svc.Send(context.Background(), SendInput{OperationID: "op_t5", WorkerID: w.ID, Prompt: "stop-err"})
	if err != nil {
		t.Fatal(err)
	}
	h.waitHeldAndRelease(t, svc, t5.ID, ws.ID, func() {
		if _, err := svc.SteerTurn(context.Background(), SteerInput{TurnID: t5.ID, WorkspaceID: ws.ID, Text: "trigger"}); err != nil {
			t.Errorf("SteerTurn 5: %v", err)
		}
	})
	if got5, _, _, err := svc.Wait(context.Background(), t5.ID, ws.ID, 5*time.Second); err != nil || got5.State != TurnReconcile || got5.ErrorCode != "process_stop_unconfirmed" {
		t.Fatalf("expected process_stop_unconfirmed reconciliation, got state=%s code=%s err=%v", got5.State, got5.ErrorCode, err)
	}
	waitWorkerTurnReleased(t, svc, t5.ID)
}

func TestClaudeSteerLocalClosePreservesContextUnconfirmedPrecedence(t *testing.T) {
	killed := atomic.Int32{}
	claudeA := &multiHarnessAdapter{
		id: harnesses.HarnessClaudeCode,
		fakeAdapter: fakeAdapter{
			startFn: func(_ context.Context, _ ThreadHandle, _ TurnStartSpec, _ func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				ch := make(chan TurnOutcome, 1)
				// Simulate a steered turn ending with LocalClose=true BEFORE any native turn_accepted evidence.
				ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: "cl-ctx-1", LocalClose: true}
				return "cl-ctx-1", ch, nil
			},
			forceKillFn: func(ThreadHandle) error {
				killed.Add(1)
				return nil
			},
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{}, claudeA)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "prior topic", "prior answer")
	w, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessClaudeCode,
		WorkspaceRoot: ws.RootPath,
		Alias:         "cl-ctx",
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	trn, err := svc.Send(context.Background(), SendInput{OperationID: "op_ctx_1", WorkerID: w.ID, Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	got, _, _, err := svc.Wait(context.Background(), trn.ID, ws.ID, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != TurnReconcile || got.ErrorCode != "context_delivery_unconfirmed" || killed.Load() == 0 {
		t.Fatalf("expected context_delivery_unconfirmed precedence + ForceKill, got state=%s code=%s killed=%d", got.State, got.ErrorCode, killed.Load())
	}
}

func TestPanelMixedThreeTargetsIncludesClaudeCode(t *testing.T) {
	makeStart := func(nativeID, itemID, text string) func(context.Context, ThreadHandle, TurnStartSpec, func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
		return func(_ context.Context, _ ThreadHandle, _ TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			ch := make(chan TurnOutcome, 1)
			go func() {
				it := NativeItem{ItemID: itemID, Type: "agentMessage", Phase: "final_answer", Text: text}
				onEvent(AdapterEvent{Kind: "item", ItemID: it.ItemID, Phase: "final_answer", Summary: text, Item: &it})
				ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: nativeID, Items: []NativeItem{it}}
			}()
			return nativeID, ch, nil
		}
	}
	svc, hs, ws := setupTestService(t, &fakeAdapter{startFn: makeStart("cx-1", "cx-item", "codex ok")})
	stubDir := t.TempDir()
	for _, h := range []struct {
		id, exe, nt, item, txt string
	}{
		{harnesses.HarnessAntigravity, "agy.exe", "agy-1", "agy-item", "agy ok"},
		{harnesses.HarnessClaudeCode, "claude.exe", "cl-1", "msg_cl:text:0", "claude ok"},
	} {
		exePath := filepath.Join(stubDir, h.exe)
		if err := os.WriteFile(exePath, []byte("stub"), 0600); err != nil {
			t.Fatal(err)
		}
		svc.adapters[h.id] = &panelHarnessAdapter{fakeAdapter: &fakeAdapter{startFn: makeStart(h.nt, h.item, h.txt)}, id: h.id}
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: h.id, CollabWorkerEnabled: new(true), ManualPath: &exePath}); err != nil {
			t.Fatal(err)
		}
	}
	wAGY, _ := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessAntigravity, WorkspaceRoot: ws.RootPath, Alias: "a"})
	wCodex, _ := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "b"})
	wClaude, _ := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessClaudeCode, WorkspaceRoot: ws.RootPath, Alias: "c"})

	t1, err := svc.Send(context.Background(), SendInput{OperationID: "op_mix1", WorkerID: wClaude.ID, CallerID: harnesses.HarnessAntigravity, PanelThread: "th-mix3", Prompt: "cl"})
	if err != nil || !t1.OpenPanel() {
		t.Fatalf("first dispatch (claude) must open panel: err=%v open=%v", err, t1.OpenPanel())
	}
	t2, err := svc.Send(context.Background(), SendInput{OperationID: "op_mix2", WorkerID: wCodex.ID, CallerID: harnesses.HarnessAntigravity, PanelThread: "th-mix3", Prompt: "cx"})
	if err != nil || t2.OpenPanel() {
		t.Fatalf("second dispatch (codex) must not reopen panel: err=%v open=%v", err, t2.OpenPanel())
	}
	t3, err := svc.Send(context.Background(), SendInput{OperationID: "op_mix3", WorkerID: wAGY.ID, CallerID: harnesses.HarnessAntigravity, PanelThread: "th-mix3", Prompt: "ag"})
	if err != nil || t3.OpenPanel() {
		t.Fatalf("third dispatch (agy) must not reopen panel: err=%v open=%v", err, t3.OpenPanel())
	}
	for _, tid := range []string{t1.ID, t2.ID, t3.ID} {
		_, _, _, _ = svc.Wait(context.Background(), tid, ws.ID, 5*time.Second)
	}
	workersList, err := svc.PanelWorkers("th-mix3")
	if err != nil || len(workersList) != 3 {
		t.Fatalf("expected 3 mixed workers in shared thread, got %+v err=%v", workersList, err)
	}
	loadedClaude, err := svc.PanelTurn("th-mix3", t1.ID)
	if err != nil || !slices.Equal(loadedClaude.PanelAnswerItemIDs(), []string{"msg_cl:text:0"}) {
		t.Fatalf("Claude panel answer_item_ids mismatch: turn=%+v err=%v", loadedClaude, err)
	}
}
