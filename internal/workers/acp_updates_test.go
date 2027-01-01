package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestACPUpdateIdentityAndDispatch(t *testing.T) {
	ag := NewAntigravityAdapter()
	for _, tc := range []struct {
		name           string
		adapter        *acpWorkerAdapter
		strictIdentity bool
		wantText       string
		wantEvents     []string
	}{
		{"DeepSeek", NewDeepSeekAdapter(), false, "abc", []string{"delta", "turn_accepted", "delta", "delta"}},
		{"Antigravity", &ag.acpWorkerAdapter, true, "bc", []string{"turn_accepted", "delta", "delta"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc := newPipeFakeProc()
			defer proc.finish()
			var events []string
			active := &acpActiveTurn{sessionID: "current", attemptTurnID: "attempt"}
			s := &acpSession{adapter: tc.adapter, proc: proc, sessionID: active.sessionID, active: active}
			active.onEvent = func(ev AdapterEvent) {
				if !s.mu.TryLock() {
					t.Fatal("event callback invoked while holding session lock")
				}
				s.mu.Unlock()
				if ev.Kind == "turn_accepted" && (ev.NativeSessionID != "current" || ev.AttemptTurnID != "attempt") {
					t.Fatalf("wrong acceptance identity: %+v", ev)
				}
				events = append(events, ev.Kind)
			}
			const verified = `{"sessionId":"current","update":{"sessionUpdate":"agent_message_chunk","content":{"text":"b"}}}`
			if tc.strictIdentity {
				s.handleSessionUpdate(proc, []byte(verified))
			}
			active.dispatched.Store(true)
			s.handleSessionUpdate(proc, []byte(`{"sessionId":"other","update":{"sessionUpdate":"agent_message_chunk","content":{"text":"x"}}}`))
			s.handleSessionUpdate(proc, []byte(`{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"a"}}}`))
			s.handleSessionUpdate(proc, []byte(verified))
			s.handleSessionUpdate(proc, []byte(`{"sessionId":"current","update":{"sessionUpdate":"agent_message_chunk","content":{"text":"c"}}}`))
			if tc.strictIdentity {
				active.interrupted = true
				s.handleSessionUpdate(proc, []byte(verified))
			}
			if got := active.answerBuf.String(); got != tc.wantText || !slices.Equal(events, tc.wantEvents) {
				t.Fatalf("got text %q, events %v, want %q, %v", got, events, tc.wantText, tc.wantEvents)
			}
		})
	}
}

func TestDeepSeekAdapterToolCallSummariesAndFailureReason(t *testing.T) {
	adapter := &DeepSeekAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					var msg struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					if json.Unmarshal(sc.Bytes(), &msg) != nil {
						continue
					}
					switch msg.Method {
					case "initialize":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
					case "session/new":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": "dsh-logs"}})
					case "session/prompt":
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call",
								"toolCallId":    "tc_read",
								"title":         "read",
								"status":        "in_progress",
								"rawInput":      map[string]any{"file_path": `C:\repo\alpha.txt`},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc_read",
								"status":        "completed",
								"content": []map[string]any{
									{"type": "content", "content": map[string]any{"type": "text", "text": "SECRET_FILE_BODY"}},
								},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call",
								"toolCallId":    "tc_write",
								"title":         "write",
								"status":        "in_progress",
								"rawInput":      map[string]any{"file_path": `C:\repo\forbidden.txt`, "content": "DO_NOT_LOG_THIS_BODY"},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc_write",
								"status":        "failed",
								"content": []map[string]any{
									{"type": "content", "content": map[string]any{"type": "text", "text": "Error: [sandbox: file access denied under read-only mode]\nsecond line detail"}},
								},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call",
								"toolCallId":    "tc_pwsh",
								"title":         "pwsh",
								"status":        "in_progress",
								"rawInput":      map[string]any{"command": `Set-Content -Path write_probe.txt -Value OK`},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc_pwsh",
								"status":        "completed",
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call",
								"toolCallId":    "tc_pwsh_fail",
								"title":         "pwsh",
								"status":        "in_progress",
								"rawInput":      map[string]any{"command": `Set-Content -Path denied.txt -Value BAD`},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc_pwsh_fail",
								"status":        "completed",
								"content": []map[string]any{
									{"type": "content", "content": map[string]any{"type": "text", "text": "Set-Content : Access denied\n[exit code: 1]"}},
								},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "DONE"},
							}},
						})
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
					case "session/close":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
					}
				}
			}()
			return p, nil
		},
	}

	h, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "wkr_logs", Executable: "dsh.cmd", WorkspaceRoot: t.TempDir(), AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatalf("OpenThread: %v", err)
	}
	defer func() { _ = adapter.CloseThread(h) }()

	var events []AdapterEvent
	_, done, err := adapter.StartTurn(context.Background(), h, TurnStartSpec{Prompt: "test"}, func(ev AdapterEvent) {
		if ev.Summary != "" {
			events = append(events, ev)
		}
	})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	out := <-done
	if out.State != TurnCompleted {
		t.Fatalf("expected completed, got %s", out.State)
	}
	var summaries []string
	var sawReadDone, sawWriteFail, sawPwshDone, sawPwshExit1 bool
	for _, ev := range events {
		summaries = append(summaries, ev.Kind+":"+ev.Summary)
		switch {
		case ev.ItemID == "tc_read" && ev.ToolStatus == "completed":
			sawReadDone = ev.Summary == `read C:\repo\alpha.txt`
		case ev.ItemID == "tc_write" && ev.ToolStatus == "failed":
			sawWriteFail = ev.Summary == `write C:\repo\forbidden.txt (sandbox: read-only mode)`
		case ev.ItemID == "tc_pwsh" && ev.ToolStatus == "completed":
			sawPwshDone = ev.Summary == `pwsh: Set-Content -Path write_probe.txt -Value OK`
		case ev.ItemID == "tc_pwsh_fail" && ev.ToolStatus == "failed" && ev.ExitCode != nil && *ev.ExitCode == 1:
			sawPwshExit1 = ev.Summary == `pwsh: Set-Content -Path denied.txt -Value BAD`
		}
	}
	joined := strings.Join(summaries, "\n")
	if !sawReadDone || !sawWriteFail || !sawPwshDone || !sawPwshExit1 {
		t.Fatalf("missing structured ACP tool completion assertions: read=%v writeFail=%v pwshDone=%v pwshExit1=%v\nevents=%+v",
			sawReadDone, sawWriteFail, sawPwshDone, sawPwshExit1, events)
	}
	if strings.Contains(joined, "(completed)") || strings.Contains(joined, "(exit 1)") {
		t.Fatalf("ACP summaries must not duplicate structured status/exit suffixes:\n%s", joined)
	}
	if strings.Contains(joined, "DO_NOT_LOG_THIS_BODY") || strings.Contains(joined, "SECRET_FILE_BODY") {
		t.Fatalf("tool log summaries must not leak file body contents:\n%s", joined)
	}
}

func TestACPNativeFailureRedactsSensitiveContentAndProgress(t *testing.T) {
	s, turn, onEvent, finish := startPanelTestTurn(t, harnesses.HarnessCodex, harnesses.HarnessAntigravity, "")
	active := &acpActiveTurn{
		turnID: "native-redact", onEvent: onEvent, acceptedSent: true,
		toolKinds: map[string]string{}, toolTitles: map[string]string{}, toolRawInputs: map[string]json.RawMessage{},
	}
	active.dispatched.Store(true)
	session := &acpSession{adapter: &acpWorkerAdapter{dialect: &antigravityACPDialect{}}, active: active, sessionID: "sid"}
	emit := func(update string) {
		session.handleSessionUpdate(nil, json.RawMessage(`{"sessionId":"sid","update":`+update+`}`))
	}

	assertProgressClean := func(step string, badTokens ...string) {
		t.Helper()
		turnNow, err := s.store.GetTurn(turn.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range badTokens {
			if strings.Contains(turnNow.Progress, bad) {
				t.Fatalf("%s: turn.progress leaked sensitive text %q: %q", step, bad, turnNow.Progress)
			}
		}
	}

	// 1. Generic Error: prefix carrying API key secret must be redacted.
	emit(`{"sessionUpdate":"tool_call","kind":"execute","title":"curl","toolCallId":"tc_err_secret"}`)
	emit(`{"sessionUpdate":"tool_call_update","status":"failed","toolCallId":"tc_err_secret","content":[{"content":{"text":"Error: invalid API key provided: sk-secret-99999"}}]}`)
	assertProgressClean("generic Error", "sk-secret-99999")

	// 2. Structured rawOutput.error/message carrying secrets or non-diagnostic payloads must be redacted.
	emit(`{"sessionUpdate":"tool_call","kind":"execute","title":"deploy","toolCallId":"tc_raw_secret"}`)
	emit(`{"sessionUpdate":"tool_call_update","status":"failed","toolCallId":"tc_raw_secret","rawOutput":{"error":"Bearer tok_secret_abc","message":"UNSAFE_PAYLOAD_MARKER"}}`)
	assertProgressClean("rawOutput secret", "tok_secret_abc", "UNSAFE_PAYLOAD_MARKER")

	// 3. Ordinary file/command first line on native failure must not leak.
	emit(`{"sessionUpdate":"tool_call","kind":"read","title":"read secret.env","toolCallId":"tc_plain_secret"}`)
	emit(`{"sessionUpdate":"tool_call_update","status":"failed","toolCallId":"tc_plain_secret","content":[{"content":{"text":"SUPER_SECRET_FIRST_LINE_123\nline2"}}]}`)
	assertProgressClean("plain first line", "SUPER_SECRET_FIRST_LINE_123")

	// 4. Sandbox brackets with signed URLs across ALL THREE candidate sources (rawOutput.error, rawOutput.message, content)
	//    must map to fixed safe diagnostic categories and never echo raw URLs or signature params.
	emit(`{"sessionUpdate":"tool_call","kind":"execute","title":"fetch1","toolCallId":"tc_sb_err"}`)
	emit(`{"sessionUpdate":"tool_call_update","status":"failed","toolCallId":"tc_sb_err","rawOutput":{"error":"Error: [sandbox: access denied for https://files.invalid/read?sig=CANARY_ERR]"}}`)
	assertProgressClean("sandbox rawOutput.error", "CANARY_ERR", "files.invalid")

	emit(`{"sessionUpdate":"tool_call","kind":"execute","title":"fetch2","toolCallId":"tc_sb_msg"}`)
	emit(`{"sessionUpdate":"tool_call_update","status":"failed","toolCallId":"tc_sb_msg","rawOutput":{"message":"[sandbox: blocked https://files.invalid/put?sig=CANARY_MSG]"}}`)
	assertProgressClean("sandbox rawOutput.message", "CANARY_MSG", "files.invalid")

	emit(`{"sessionUpdate":"tool_call","kind":"execute","title":"fetch3","toolCallId":"tc_sb_content"}`)
	emit(`{"sessionUpdate":"tool_call_update","status":"failed","toolCallId":"tc_sb_content","content":[{"content":{"text":"Error: [sandbox: write blocked for https://files.invalid/obj?sig=CANARY_CONTENT]"}}]}`)
	assertProgressClean("sandbox content", "CANARY_CONTENT", "files.invalid")

	// 5. Safe permission diagnostic still surfaces cleanly without raw command echo.
	emit(`{"sessionUpdate":"tool_call","kind":"execute","title":"pwsh","toolCallId":"tc_perm"}`)
	emit(`{"sessionUpdate":"tool_call_update","status":"failed","toolCallId":"tc_perm","content":[{"content":{"text":"permission check failed for unsandboxed \"echo SAFE_CMD\": denied"}}]}`)
	assertProgressClean("permission check", "SAFE_CMD")

	finish()
	_, _, _, _ = s.Wait(context.Background(), turn.ID, "", 5*time.Second)

	logs, _, err := s.store.ReadLogs(turn.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{
		"sk-secret-99999", "tok_secret_abc", "UNSAFE_PAYLOAD_MARKER",
		"SUPER_SECRET_FIRST_LINE_123", "SAFE_CMD",
		"CANARY_ERR", "CANARY_MSG", "CANARY_CONTENT", "files.invalid",
	}
	sawPerm, sawSBErr, sawSBMsg, sawSBContent := false, false, false, false
	for _, entry := range logs {
		for _, bad := range forbidden {
			if strings.Contains(entry.Summary, bad) {
				t.Fatalf("log leaked sensitive text %q: %+v", bad, entry)
			}
		}
		if entry.ItemID == "tc_perm" && entry.ToolStatus == "failed" && strings.Contains(entry.Summary, "(permission check failed)") {
			sawPerm = true
		}
		if entry.ItemID == "tc_sb_err" && entry.ToolStatus == "failed" && strings.Contains(entry.Summary, "(sandbox: access denied)") {
			sawSBErr = true
		}
		if entry.ItemID == "tc_sb_msg" && entry.ToolStatus == "failed" && strings.Contains(entry.Summary, "(sandbox: blocked)") {
			sawSBMsg = true
		}
		if entry.ItemID == "tc_sb_content" && entry.ToolStatus == "failed" && strings.Contains(entry.Summary, "(sandbox: blocked)") {
			sawSBContent = true
		}
	}
	if !sawPerm || !sawSBErr || !sawSBMsg || !sawSBContent {
		t.Fatalf("missing normalized diagnostics in logs: perm=%v sbErr=%v sbMsg=%v sbContent=%v\nlogs=%+v",
			sawPerm, sawSBErr, sawSBMsg, sawSBContent, logs)
	}
}

func TestDeepSeekAdapterMultiStageCommentaryAndParagraphSeparation(t *testing.T) {
	adapter := &DeepSeekAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					var msg struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					if json.Unmarshal(sc.Bytes(), &msg) != nil {
						continue
					}
					switch msg.Method {
					case "initialize":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
					case "session/new":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": "dsh-stage"}})
					case "session/prompt":
						// Stage 1 pre-tool commentary
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "Inspecting requested files."},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call", "toolCallId": "tc1", "title": "glob", "status": "in_progress",
								"rawInput": map[string]any{"pattern": "*.txt"},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call_update", "toolCallId": "tc1", "status": "completed",
							}},
						})
						// Stage 2 pre-tool commentary
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "Files discovered. Now reading both files."},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call", "toolCallId": "tc2", "title": "read", "status": "in_progress",
								"rawInput": map[string]any{"file_path": "alpha.txt"},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "tool_call_update", "toolCallId": "tc2", "status": "completed",
							}},
						})
						// Final answer split by an intermediate thought chunk (must separate with \n\n, not glue!)
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "Inspection complete."},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "agent_thought_chunk",
								"content":       map[string]any{"type": "text", "text": "double check"},
							}},
						})
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "All checks passed."},
							}},
						})
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
					case "session/close":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
					}
				}
			}()
			return p, nil
		},
	}

	h, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "wkr_stage", Executable: "dsh.cmd", WorkspaceRoot: t.TempDir(), AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatalf("OpenThread: %v", err)
	}
	defer func() { _ = adapter.CloseThread(h) }()

	var commentaryLogs []string
	_, done, err := adapter.StartTurn(context.Background(), h, TurnStartSpec{Prompt: "inspect"}, func(ev AdapterEvent) {
		if ev.Kind == "commentary" {
			commentaryLogs = append(commentaryLogs, ev.Summary)
		}
	})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	out := <-done
	if out.State != TurnCompleted {
		t.Fatalf("expected completed, got %s", out.State)
	}
	ans, src, avail, _ := SelectFinalAnswer(out.State, out.Items)
	wantAns := "Inspection complete.\n\nAll checks passed."
	if !avail || src != AnswerSourceFinal || ans != wantAns {
		t.Fatalf("expected clean separated final answer %q, got avail=%v src=%s ans=%q", wantAns, avail, src, ans)
	}
	if len(commentaryLogs) != 2 || commentaryLogs[0] != "Inspecting requested files." || commentaryLogs[1] != "Files discovered. Now reading both files." {
		t.Fatalf("expected pre-tool transitions logged as commentary, got %+v", commentaryLogs)
	}
}
