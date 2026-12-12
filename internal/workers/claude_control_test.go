package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestClaudeControlRepliesFollowRequestIDs(t *testing.T) {
	proc := newPipeFakeProc()
	defer proc.finish()
	first, second := make(chan claudeControlReply, 1), make(chan claudeControlReply, 1)
	s := &claudeSession{
		proc: proc,
		pending: map[string]chan claudeControlReply{
			"ctrl_1": first,
			"ctrl_2": second,
		},
	}

	// A late or duplicate response must not complete another request.
	s.handleLine(proc, `{"type":"control_response","response":{"request_id":"ctrl_0","subtype":"success"}}`)
	s.handleLine(proc, `{"type":"control_response","response":{"request_id":"ctrl_2","subtype":"error","error":"interrupted"}}`)
	select {
	case reply := <-second:
		if reply.err == nil || reply.err.Error() != "interrupted" {
			t.Fatalf("second reply = %v, want original error", reply.err)
		}
	default:
		t.Fatal("second reply was not delivered")
	}
	s.handleLine(proc, `{"type":"control_response","response":{"request_id":"ctrl_2","subtype":"success"}}`)
	if len(first) != 0 || len(second) != 0 || len(s.pending) != 1 {
		t.Fatal("late or duplicate response changed the outstanding request")
	}
	s.handleLine(proc, `{"type":"control_response","response":{"request_id":"ctrl_1","subtype":"success"}}`)
	select {
	case reply := <-first:
		if reply.err != nil || len(s.pending) != 0 {
			t.Fatalf("first reply = %v, pending = %d", reply.err, len(s.pending))
		}
	default:
		t.Fatal("first reply was not delivered")
	}
}

func TestClaudeAdapterApprovalAndUserInputBlocking(t *testing.T) {
	cases := []struct {
		name     string
		toolName string
		want     string
	}{
		{"approval", "Bash", TurnBlockedApproval},
		{"user_input", "AskUserQuestion", TurnBlockedUserInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var denied bool
			adapter := &ClaudeAdapter{
				spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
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
								writeJSONLine(p.outW, map[string]any{
									"type": "control_response",
									"response": map[string]any{
										"subtype": "success", "request_id": reqID, "response": map[string]any{},
									},
								})
							case "user":
								writeJSONLine(p.outW, map[string]any{
									"type":       "control_request",
									"request_id": "perm_1",
									"request":    map[string]any{"subtype": "can_use_tool", "tool_name": tc.toolName},
								})
							case "control_response":
								resp, _ := msg["response"].(map[string]any)
								inner, _ := resp["response"].(map[string]any)
								if inner["behavior"] == "deny" {
									denied = true
								}
								writeJSONLine(p.outW, map[string]any{
									"type": "result", "subtype": "success", "is_error": false, "result": "aborted",
								})
							}
						}
					}()
					return p, nil
				},
			}
			handle, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
				WorkerID: "wkr_blk", Executable: "claude.exe", WorkspaceRoot: t.TempDir(), AccessMode: harnesses.AccessWorkspaceWrite,
			})
			if err != nil {
				t.Fatalf("OpenThread: %v", err)
			}
			defer func() { _ = adapter.CloseThread(handle) }()

			_, done, err := adapter.StartTurn(context.Background(), handle, TurnStartSpec{Prompt: "run"}, nil)
			if err != nil {
				t.Fatalf("StartTurn: %v", err)
			}
			out := <-done
			if out.State != tc.want || out.ErrorCode != tc.want {
				t.Fatalf("got state=%s code=%s, want %s", out.State, out.ErrorCode, tc.want)
			}
			if !denied {
				t.Fatalf("expected deny control_response to be sent")
			}
		})
	}
}

func TestClaudeAdapterInterruptAndMissingSession(t *testing.T) {
	// 1. Interrupt
	adapter := &ClaudeAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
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
								"type": "result", "subtype": "success", "is_error": false, "result": "partial text",
							})
						}
					case "user":
						writeJSONLine(p.outW, map[string]any{
							"type": "assistant",
							"message": map[string]any{
								"id":      "msg_p",
								"content": []map[string]any{{"type": "text", "text": "partial before stop"}},
							},
						})
					}
				}
			}()
			return p, nil
		},
	}
	handle, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "wkr_int", Executable: "claude.exe", WorkspaceRoot: t.TempDir(), AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatalf("OpenThread: %v", err)
	}
	defer func() { _ = adapter.CloseThread(handle) }()

	gotText := make(chan struct{}, 1)
	nid, done, err := adapter.StartTurn(context.Background(), handle, TurnStartSpec{Prompt: "essay"}, func(ev AdapterEvent) {
		if ev.Kind == "commentary" {
			select {
			case gotText <- struct{}{}:
			default:
			}
		}
	})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-gotText:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for partial text")
	}
	if err := adapter.InterruptTurn(context.Background(), handle, nid); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	out := <-done
	if out.State != TurnInterrupted {
		t.Fatalf("expected interrupted, got %s", out.State)
	}
	_, _, avail, partial := SelectFinalAnswer(out.State, out.Items)
	if avail || partial != "partial before stop" {
		t.Fatalf("expected partial_output without final answer, got avail=%v partial=%q", avail, partial)
	}

	// 2. Missing resume session
	missingAdapter := &ClaudeAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					var msg map[string]any
					if json.Unmarshal(sc.Bytes(), &msg) != nil {
						continue
					}
					if msg["type"] == "control_request" {
						reqID, _ := msg["request_id"].(string)
						writeJSONLine(p.outW, map[string]any{
							"type":     "control_response",
							"response": map[string]any{"subtype": "success", "request_id": reqID, "response": map[string]any{}},
						})
					} else if msg["type"] == "user" {
						_, _ = p.errW.Write([]byte("No conversation found with session ID: 00000000-0000-4000-8000-000000000099\n"))
						writeJSONLine(p.outW, map[string]any{
							"type": "result", "subtype": "error_during_execution", "is_error": true,
						})
						return
					}
				}
			}()
			return p, nil
		},
	}
	h2, err := missingAdapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "wkr_miss", Executable: "claude.exe", WorkspaceRoot: t.TempDir(),
		AccessMode: harnesses.AccessReadOnly, NativeSessionID: "00000000-0000-4000-8000-000000000099",
	})
	if err != nil {
		t.Fatalf("OpenThread missing: %v", err)
	}
	defer func() { _ = missingAdapter.CloseThread(h2) }()
	_, doneMiss, err := missingAdapter.StartTurn(context.Background(), h2, TurnStartSpec{Prompt: "hi"}, nil)
	if err != nil {
		t.Fatalf("StartTurn missing: %v", err)
	}
	outMiss := <-doneMiss
	if outMiss.State != TurnFailed || outMiss.ErrorCode != "native_session_unrecoverable" {
		t.Fatalf("expected native_session_unrecoverable, got state=%s code=%s msg=%s", outMiss.State, outMiss.ErrorCode, outMiss.ErrorMessage)
	}
}

func TestClaudeAdapterSteerMidTurn(t *testing.T) {
	var mu sync.Mutex
	var userMsgs []string
	adapter := &ClaudeAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			fp := newPipeFakeProc()
			go func() {
				defer fp.finish()
				sc := bufio.NewScanner(fp.inR)
				for sc.Scan() {
					var m map[string]any
					_ = json.Unmarshal([]byte(sc.Text()), &m)
					switch m["type"] {
					case "control_request":
						reqID, _ := m["request_id"].(string)
						_, _ = io.WriteString(fp.outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+reqID+`"}}`+"\n")
					case "user":
						msg, _ := m["message"].(map[string]any)
						content, _ := msg["content"].(string)
						mu.Lock()
						userMsgs = append(userMsgs, content)
						n := len(userMsgs)
						mu.Unlock()
						if n == 1 {
							_, _ = io.WriteString(fp.outW, `{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"Working on step 1"}]}}`+"\n")
						} else {
							_, _ = io.WriteString(fp.outW, `{"type":"result","subtype":"success","is_error":false,"result":"STEERED:`+content+`"}`+"\n")
						}
					}
				}
			}()
			return fp, nil
		},
	}

	h, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "w_cl_steer", Executable: "claude", WorkspaceRoot: t.TempDir(), AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer adapter.CloseThread(h)

	gotComment := make(chan struct{}, 1)
	nid, doneCh, err := adapter.StartTurn(context.Background(), h, TurnStartSpec{Prompt: "start review"}, func(ev AdapterEvent) {
		if ev.Kind == "commentary" {
			select {
			case gotComment <- struct{}{}:
			default:
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-gotComment:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Claude commentary")
	}
	if err := adapter.SteerTurn(context.Background(), h, nid, "check auth.go too"); err != nil {
		t.Fatalf("Claude SteerTurn failed: %v", err)
	}
	out := <-doneCh
	ans, _, _, _ := SelectFinalAnswer(out.State, out.Items)
	if out.State != TurnCompleted || ans != "STEERED:check auth.go too" {
		t.Fatalf("expected STEERED:check auth.go too, got state=%s ans=%q", out.State, ans)
	}
}
