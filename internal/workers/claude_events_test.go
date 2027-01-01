package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestClaudeReplacedProcessCannotCompleteResumedTurn(t *testing.T) {
	old, current := newPipeFakeProc(), newPipeFakeProc()
	defer old.finish()
	defer current.finish()
	var events []string
	turn := &claudeActiveTurn{
		turnID: "current", attemptTurnID: "attempt", sessionID: "resumed",
		done:    make(chan TurnOutcome, 1),
		onEvent: func(ev AdapterEvent) { events = append(events, ev.Kind) },
	}
	s := &claudeSession{proc: current, sessionID: turn.sessionID, active: turn}

	// A model change resumes the same session ID in a different process.
	s.handleLine(old, `{"type":"assistant","session_id":"resumed","message":{"id":"old","content":[{"type":"text","text":"stale"}]}}`)
	s.handleLine(old, `{"type":"result","session_id":"resumed","is_error":false,"result":"obsolete"}`)
	s.onProcessExit(old, io.EOF)
	if s.closed || s.active != turn || len(events) != 0 || len(turn.done) != 0 {
		t.Fatalf("old process affected resumed turn: closed=%t events=%v", s.closed, events)
	}

	s.handleLine(current, `{"type":"result","session_id":"resumed","is_error":false,"result":"current reply"}`)
	select {
	case out := <-turn.done:
		if out.State != TurnCompleted || out.NativeTurnID != turn.turnID || len(out.Items) != 1 || out.Items[0].Text != "current reply" {
			t.Fatalf("unexpected resumed result: %+v", out)
		}
	default:
		t.Fatal("resumed turn did not complete")
	}
	if len(events) != 2 || events[0] != "turn_accepted" || events[1] != "item" {
		t.Fatalf("unexpected events: %v", events)
	}
}

func TestClaudeAdapterStreamEventHeartbeatAndResumeAfterInterrupt(t *testing.T) {
	var mu sync.Mutex
	var spawnArgs [][]string

	adapter := &ClaudeAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			mu.Lock()
			spawnArgs = append(spawnArgs, append([]string(nil), args...))
			mu.Unlock()
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					var msg map[string]any
					if json.Unmarshal(sc.Bytes(), &msg) != nil {
						continue
					}
					switch msg["type"] {
					case "control_request":
						reqID, _ := msg["request_id"].(string)
						req, _ := msg["request"].(map[string]any)
						writeJSONLine(p.outW, map[string]any{
							"type":     "control_response",
							"response": map[string]any{"subtype": "success", "request_id": reqID, "response": map[string]any{}},
						})
						if req["subtype"] == "interrupt" {
							writeJSONLine(p.outW, map[string]any{
								"type": "result", "subtype": "success", "is_error": false, "result": "",
							})
						}
					case "user":
						if len(spawnArgs) == 1 {
							writeJSONLine(p.outW, map[string]any{
								"type":  "stream_event",
								"event": map[string]any{"type": "content_block_start", "content_block": map[string]any{"type": "tool_use", "name": "Write"}},
							})
							writeJSONLine(p.outW, map[string]any{
								"type":  "stream_event",
								"event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "input_json_delta", "partial_json": "{\"content\":\"abc\"}"}},
							})
						} else {
							writeJSONLine(p.outW, map[string]any{
								"type": "result", "subtype": "success", "is_error": false, "result": "RESUMED_OK",
							})
						}
					}
				}
			}()
			return p, nil
		},
	}

	h, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "wkr_hb", Executable: "claude.exe", WorkspaceRoot: t.TempDir(),
		AccessMode: harnesses.AccessWorkspaceWrite, ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatalf("OpenThread: %v", err)
	}
	defer func() { _ = adapter.CloseThread(h) }()

	gotDelta := make(chan int, 2)
	gotProg := make(chan string, 2)
	nid, done1, err := adapter.StartTurn(context.Background(), h, TurnStartSpec{Prompt: "big write"}, func(ev AdapterEvent) {
		if ev.Kind == "delta" && ev.Bytes > 0 {
			select {
			case gotDelta <- ev.Bytes:
			default:
			}
		}
		if ev.Kind == "progress" && ev.Summary != "" {
			select {
			case gotProg <- ev.Summary:
			default:
			}
		}
	})
	if err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	select {
	case b := <-gotDelta:
		if b <= 0 {
			t.Fatalf("expected positive stream_event bytes, got %d", b)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for stream_event heartbeat")
	}
	select {
	case prog := <-gotProg:
		if prog != "Generating Write tool input..." {
			t.Fatalf("expected Write progress summary, got %q", prog)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for content_block_start progress")
	}
	if err := adapter.InterruptTurn(context.Background(), h, nid); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	out1 := <-done1
	if out1.State != TurnInterrupted {
		t.Fatalf("expected interrupted turn 1, got %s", out1.State)
	}

	// Turn 2 changes effort after interrupted Turn 1 -> MUST respawn with --resume (NOT --session-id!).
	_, done2, err := adapter.StartTurn(context.Background(), h, TurnStartSpec{Prompt: "retry", ReasoningEffort: "low"}, nil)
	if err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	out2 := <-done2
	ans2, _, _, _ := SelectFinalAnswer(out2.State, out2.Items)
	if out2.State != TurnCompleted || ans2 != "RESUMED_OK" {
		t.Fatalf("expected RESUMED_OK, got state=%s ans=%q", out2.State, ans2)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(spawnArgs) != 2 {
		t.Fatalf("expected 2 spawns, got %d", len(spawnArgs))
	}
	joined2 := strings.Join(spawnArgs[1], " ")
	if !strings.Contains(joined2, "--resume "+h.NativeSessionID) || strings.Contains(joined2, "--session-id") {
		t.Fatalf("respawn after interrupted turn must use --resume (not --session-id): %s", joined2)
	}
}

// TestR3P14ClaudeStrictBlockValidationAndResultAckBeforeBlocked verifies that
// Claude rejects empty thinking/tool_use/unknown blocks as turn_accepted AND
// emits turn_accepted on explicit is_error=false result even when blocked/interrupted.
func TestR3P14ClaudeStrictBlockValidationAndResultAckBeforeBlocked(t *testing.T) {
	var accepted atomic.Int32
	p := newPipeFakeProc()
	cs := &claudeSession{
		proc:      p,
		sessionID: "cl_sid_strict",
		active: &claudeActiveTurn{
			attemptTurnID: "turn_cl_strict",
			onEvent: func(ev AdapterEvent) {
				if ev.Kind == "turn_accepted" {
					accepted.Add(1)
				}
			},
		},
	}
	// Empty thinking, empty tool_use, and unknown block with msg ID must NOT emit turn_accepted.
	cs.handleAssistant(p, json.RawMessage(`{"id":"m1","content":[{"type":"thinking"}]}`), true)
	cs.handleAssistant(p, json.RawMessage(`{"id":"m2","content":[{"type":"tool_use"}]}`), true)
	cs.handleAssistant(p, json.RawMessage(`{"id":"m3","content":[{"type":"tool_use","name":"Read"}]}`), true)
	cs.handleAssistant(p, json.RawMessage(`{"id":"m4","content":[{"type":"unknown_empty"}]}`), true)
	if accepted.Load() != 0 {
		t.Fatalf("empty/unknown Claude assistant blocks must NOT emit turn_accepted, got %d", accepted.Load())
	}
	// Valid thinking block with text DOES emit turn_accepted.
	cs.handleAssistant(p, json.RawMessage(`{"id":"m5","content":[{"type":"thinking","thinking":"analyzing code"}]}`), true)
	if accepted.Load() != 1 {
		t.Fatalf("valid thinking block should emit turn_accepted once, got %d", accepted.Load())
	}

	// Explicit is_error=false matching result MUST emit turn_accepted even when active.blockedCode != "".
	var resAccepted atomic.Int32
	act := &claudeActiveTurn{
		turnID:        "ct_blocked",
		attemptTurnID: "turn_cl_blocked",
		blockedCode:   TurnBlockedApproval,
		blockedMsg:    "blocked",
		done:          make(chan TurnOutcome, 1),
		onEvent: func(ev AdapterEvent) {
			if ev.Kind == "turn_accepted" {
				resAccepted.Add(1)
			}
		},
	}
	cs.active = act
	cs.handleResult(p, "success", false, true, "partial", nil, true)
	out := <-act.done
	if out.State != TurnBlockedApproval || resAccepted.Load() != 1 {
		t.Fatalf("expected TurnBlockedApproval with turn_accepted=1 on matching is_error=false result, got state=%s accepted=%d", out.State, resAccepted.Load())
	}
}

// TestFinal1ClaudeWrongSessionFramesDroppedBeforeMutatingActive verifies that
// once a Claude turn has a target sessionID, explicit wrong-session assistant
// and result frames are dropped completely without mutating or finishing s.active.
func TestFinal1ClaudeWrongSessionFramesDroppedBeforeMutatingActive(t *testing.T) {
	proc := &blockingStdinProc{}
	var (
		mu          sync.Mutex
		acceptedCnt int
		events      []AdapterEvent
	)
	active := &claudeActiveTurn{
		turnID:        "clt_real",
		attemptTurnID: "turn_real",
		sessionID:     "cl_sid_real",
		done:          make(chan TurnOutcome, 1),
		onEvent: func(ev AdapterEvent) {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, ev)
			if ev.Kind == "turn_accepted" {
				acceptedCnt++
			}
		},
	}
	sess := &claudeSession{
		proc:      proc,
		sessionID: "cl_sid_real",
		active:    active,
		pending:   map[string]chan claudeControlReply{},
	}

	// 1. Correct session message_start confirms turn_accepted.
	sess.handleLine(proc, `{"type":"stream_event","session_id":"cl_sid_real","event":{"type":"message_start"}}`)
	mu.Lock()
	gotAcc := acceptedCnt
	mu.Unlock()
	if gotAcc != 1 {
		t.Fatalf("expected turn_accepted=1 after matching message_start, got %d", gotAcc)
	}

	// 2. Explicit wrong-session assistant & result frames must be ignored completely.
	sess.handleLine(proc, `{"type":"assistant","session_id":"cl_sid_other","message":{"id":"m_wrong","content":[{"type":"text","text":"WRONG_SESSION_TEXT"}]}}`)
	sess.handleLine(proc, `{"type":"result","session_id":"cl_sid_other","subtype":"success","is_error":false,"result":"WRONG_SESSION_ANSWER"}`)

	sess.mu.Lock()
	stillActive := sess.active == active
	itemCount := len(active.items)
	sess.mu.Unlock()
	if !stillActive {
		t.Fatal("wrong-session result must not clear s.active")
	}
	if itemCount != 0 {
		t.Fatalf("wrong-session assistant/result mutated active.items: %+v", active.items)
	}
	select {
	case out := <-active.done:
		t.Fatalf("wrong-session result must not finish active turn, got %+v", out)
	default:
	}
	mu.Lock()
	for _, ev := range events {
		if strings.Contains(ev.Summary, "WRONG_SESSION") || (ev.Item != nil && strings.Contains(ev.Item.Text, "WRONG_SESSION")) {
			mu.Unlock()
			t.Fatalf("wrong-session frame leaked event: %+v", ev)
		}
	}
	mu.Unlock()

	// 3. Matching session result completes the turn cleanly with its own answer.
	sess.handleLine(proc, `{"type":"result","session_id":"cl_sid_real","subtype":"success","is_error":false,"result":"REAL_SESSION_ANSWER"}`)
	select {
	case out := <-active.done:
		if out.State != TurnCompleted {
			t.Fatalf("expected TurnCompleted, got %+v", out)
		}
		ans, _, avail, _ := SelectFinalAnswer(out.State, out.Items)
		if !avail || ans != "REAL_SESSION_ANSWER" {
			t.Fatalf("unexpected final answer: avail=%v ans=%q items=%+v", avail, ans, out.Items)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for matching session result to finish turn")
	}
}

func TestClaudeToolResultFailureAndContentRedaction(t *testing.T) {
	proc := newPipeFakeProc()
	defer proc.finish()
	var events []AdapterEvent
	sess := &claudeSession{
		proc:      proc,
		sessionID: "cl_sid_tr",
		active: &claudeActiveTurn{
			turnID:    "clt_tr",
			sessionID: "cl_sid_tr",
			done:      make(chan TurnOutcome, 1),
			onEvent: func(ev AdapterEvent) {
				events = append(events, ev)
			},
		},
	}

	sess.handleLine(proc, `{"type":"assistant","session_id":"cl_sid_tr","message":{"id":"m1","content":[{"type":"tool_use","id":"tu_ok","name":"Read","input":{"file_path":"README.md"}},{"type":"tool_use","id":"tu_err","name":"Bash","input":{"command":"go test ./..."}}]}}`)
	sess.handleLine(proc, `{"type":"user","session_id":"cl_sid_tr","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_ok","is_error":false,"content":"SECRET_FILE_LINE_SHOULD_NOT_APPEAR"},{"type":"tool_result","tool_use_id":"tu_err","is_error":true,"content":[{"type":"text","text":"SECRET_ERROR_STDERR_TOKEN=sk-12345"}]}]}}`)

	var okDone, errDone bool
	for _, ev := range events {
		if strings.Contains(ev.Summary, "SECRET_FILE_LINE") || strings.Contains(ev.Summary, "SECRET_ERROR_STDERR") || strings.Contains(ev.Summary, "sk-12345") {
			t.Fatalf("Claude tool_result content leaked into event summary: %+v", ev)
		}
		if ev.ItemID == "tu_ok" && ev.Kind == "tool" && ev.ToolStatus == "completed" && ev.Summary == "Read README.md" {
			okDone = true
		}
		if ev.ItemID == "tu_err" && ev.Kind == "command" && ev.ToolStatus == "failed" && ev.Summary == "Bash: go test ./..." {
			errDone = true
		}
	}
	if !okDone || !errDone {
		t.Fatalf("expected structured completed & failed Claude tool_result events (ok=%v err=%v), got %+v", okDone, errDone, events)
	}
}
