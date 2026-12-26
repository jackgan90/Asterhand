package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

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

	var summaries []string
	_, done, err := adapter.StartTurn(context.Background(), h, TurnStartSpec{Prompt: "test"}, func(ev AdapterEvent) {
		if ev.Summary != "" {
			summaries = append(summaries, ev.Kind+":"+ev.Summary)
		}
	})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	out := <-done
	if out.State != TurnCompleted {
		t.Fatalf("expected completed, got %s", out.State)
	}
	joined := strings.Join(summaries, "\n")
	for _, want := range []string{
		`tool:read C:\repo\alpha.txt`,
		`tool:read C:\repo\alpha.txt (completed)`,
		`edit:write C:\repo\forbidden.txt`,
		`edit:write C:\repo\forbidden.txt (failed: Error: [sandbox: file access denied under read-only mode])`,
		`command:pwsh: Set-Content -Path write_probe.txt -Value OK`,
		`command:pwsh: Set-Content -Path write_probe.txt -Value OK (completed)`,
		`command:pwsh: Set-Content -Path denied.txt -Value BAD`,
		`command:pwsh: Set-Content -Path denied.txt -Value BAD (exit 1)`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in logs:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "DO_NOT_LOG_THIS_BODY") || strings.Contains(joined, "SECRET_FILE_BODY") {
		t.Fatalf("tool log summaries must not leak file body contents:\n%s", joined)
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
