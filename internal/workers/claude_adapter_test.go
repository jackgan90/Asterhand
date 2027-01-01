package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func assertClaudeWorkerSettings(t *testing.T, args []string, memoryDisabled bool) {
	t.Helper()
	for _, flag := range []string{"--chrome", "--no-chrome", "--bare", "--safe-mode", "--restricted", "--no-session-persistence"} {
		if slices.Contains(args, flag) {
			t.Fatalf("unexpected worker flag %s", flag)
		}
	}
	i := slices.Index(args, "--settings")
	if i < 0 || i+1 >= len(args) || slices.Contains(args[i+1:], "--settings") {
		t.Fatalf("expected one inline --settings value in %v", args)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(args[i+1]), &got); err != nil {
		t.Fatalf("invalid worker settings: %v", err)
	}
	want := map[string]any{"deniedMcpServers": []any{map[string]any{"serverName": "asterhand"}}}
	if memoryDisabled {
		want["autoMemoryEnabled"] = false
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("worker settings = %v, want %v", got, want)
	}
}

func TestClaudeAdapterBuildArgsAndAntiRecursion(t *testing.T) {
	ro := buildClaudeArgs(ThreadOpenSpec{
		AccessMode: harnesses.AccessReadOnly,
		RoleHint:   "Be concise",
	}, "11111111-1111-4111-8111-111111111111", false, "claude-sonnet", "low")

	assertClaudeWorkerSettings(t, ro, false)
	joined := strings.Join(ro, " ")
	for _, want := range []string{
		"--include-partial-messages",
		"--tools Read,Glob,Grep,AskUserQuestion",
		"--allowed-tools Read,Glob,Grep",
		"--permission-mode default",
		"--permission-prompt-tool stdio",
		`--mcp-config {"mcpServers":{}}`,
		"--strict-mcp-config",
		"--model claude-sonnet",
		"--effort low",
		"--append-system-prompt Be concise",
		"--session-id 11111111-1111-4111-8111-111111111111",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in args: %s", want, joined)
		}
	}

	wwAuto := buildClaudeArgs(ThreadOpenSpec{
		AccessMode: harnesses.AccessWorkspaceWrite,
	}, "22222222-2222-4222-8222-222222222222", true, "", "")
	joinedAuto := strings.Join(wwAuto, " ")
	assertClaudeWorkerSettings(t, wwAuto, false)
	for _, want := range []string{
		"--include-partial-messages",
		"--tools Read,Glob,Grep,Edit,Write,Bash,AskUserQuestion",
		"--permission-mode auto",
		"--permission-prompt-tool stdio",
		"--resume 22222222-2222-4222-8222-222222222222",
	} {
		if !strings.Contains(joinedAuto, want) {
			t.Fatalf("expected %q in default auto workspace_write args: %s", want, joinedAuto)
		}
	}
	if strings.Contains(joinedAuto, "--allowed-tools") {
		t.Fatalf("auto mode must not restrict tools with --allowed-tools: %s", joinedAuto)
	}
	if slices.Contains(wwAuto, "--strict-mcp-config") || slices.Contains(wwAuto, "--mcp-config") {
		t.Fatalf("workspace_write auto must preserve user MCPs (no --strict-mcp-config/--mcp-config): %v", wwAuto)
	}

	wwAsk := buildClaudeArgs(ThreadOpenSpec{
		AccessMode:   harnesses.AccessWorkspaceWrite,
		ApprovalMode: ApprovalModeAskHuman,
	}, "22222222-2222-4222-8222-222222222222", true, "", "")
	joinedAsk := strings.Join(wwAsk, " ")
	for _, want := range []string{
		"--include-partial-messages",
		"--tools Read,Glob,Grep,Edit,Write,Bash,AskUserQuestion",
		"--allowed-tools Read,Glob,Grep,Bash(git status*),Bash(git diff*),Bash(git log*)",
		"--permission-mode acceptEdits",
		"--permission-prompt-tool stdio",
		"--resume 22222222-2222-4222-8222-222222222222",
	} {
		if !strings.Contains(joinedAsk, want) {
			t.Fatalf("expected %q in ask_human workspace_write args: %s", want, joinedAsk)
		}
	}
	allowedIdx := strings.Index(joinedAsk, "--allowed-tools ")
	permIdx := strings.Index(joinedAsk, " --permission-mode")
	if allowedIdx < 0 || permIdx <= allowedIdx {
		t.Fatalf("missing --allowed-tools segment in ask_human args: %s", joinedAsk)
	}
	allowedSeg := joinedAsk[allowedIdx:permIdx]
	for _, forbid := range []string{"Bash(python *)", "Write", "Edit", "Bash(node *)"} {
		if strings.Contains(allowedSeg, forbid) {
			t.Fatalf("ask_human --allowed-tools must not pre-approve %q: %s", forbid, allowedSeg)
		}
	}

	if slices.Contains(wwAsk, "--strict-mcp-config") || slices.Contains(wwAsk, "--mcp-config") {
		t.Fatalf("workspace_write ask_human must preserve user MCPs (no --strict-mcp-config/--mcp-config): %v", wwAsk)
	}

	roMCP := buildClaudeArgs(ThreadOpenSpec{
		AccessMode: harnesses.AccessReadOnly,
		RoleHint:   "Be concise",
		ReadOnlyMCP: &ReadOnlyMCPEndpoint{
			URL:         "http://127.0.0.1:45123/mcp",
			BearerToken: "claude-tok",
			ServerName:  ReadOnlyMCPServerName,
			ToolName:    ReadOnlyMCPToolName,
		},
	}, "33333333-3333-4333-8333-333333333333", false, "", "")
	if !slices.Contains(roMCP, "--strict-mcp-config") {
		t.Fatalf("read_only MCP must pass --strict-mcp-config to block pre-approved user MCPs: %v", roMCP)
	}
	joinedRoMCP := strings.Join(roMCP, " ")
	for _, want := range []string{
		"--tools Read,Glob,Grep,AskUserQuestion",
		"--allowed-tools Read,Glob,Grep," + ClaudeReadOnlyMCPToolName,
		"--mcp-config ",
		`"type":"http"`,
		"http://127.0.0.1:45123/mcp",
		"Bearer claude-tok",
		"mcp__asterhand_ro__readonly_exec",
	} {
		if !strings.Contains(joinedRoMCP, want) {
			t.Fatalf("expected %q in read_only MCP args: %s", want, joinedRoMCP)
		}
	}
	if kind, summary := summarizeClaudeToolUse(ClaudeReadOnlyMCPToolName, json.RawMessage(`{"command":"git log -2 --oneline"}`)); kind != "command" || summary != "readonly_exec: git log -2 --oneline" {
		t.Fatalf("unexpected Claude readonly_exec summary: kind=%q summary=%q", kind, summary)
	}
}

func TestClaudeAdapterStreamLifecycleAndModelRespawn(t *testing.T) {
	var mu sync.Mutex
	var spawnArgs [][]string
	turnIdx := 0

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
						writeJSONLine(p.outW, map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{},
							},
						})
					case "user":
						mu.Lock()
						turnIdx++
						n := turnIdx
						mu.Unlock()
						writeJSONLine(p.outW, map[string]any{
							"type": "system", "subtype": "init", "model": "claude-test",
						})
						writeJSONLine(p.outW, map[string]any{
							"type": "assistant",
							"message": map[string]any{
								"id": "msg_1",
								"content": []map[string]any{
									{"type": "thinking"},
									{"type": "tool_use", "id": "tu_1", "name": "Read", "input": map[string]any{"file_path": "main.go"}},
									{"type": "text", "text": "Inspecting code"},
								},
							},
						})
						writeJSONLine(p.outW, map[string]any{
							"type": "user",
							"message": map[string]any{
								"role": "user",
								"content": []map[string]any{
									{"type": "tool_result", "tool_use_id": "tu_1", "content": "ok"},
								},
							},
						})
						writeJSONLine(p.outW, map[string]any{
							"type": "result", "subtype": "success", "is_error": false,
							"result": "FINAL_ANSWER_" + string(rune('0'+n)),
						})
					}
				}
			}()
			return p, nil
		},
	}

	handle, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID:      "wkr_1",
		Executable:    "claude.exe",
		WorkspaceRoot: t.TempDir(),
		AccessMode:    harnesses.AccessReadOnly,
		Model:         "claude-sonnet",
	})
	if err != nil {
		t.Fatalf("OpenThread: %v", err)
	}
	if handle.NativeSessionID == "" {
		t.Fatalf("expected pre-assigned UUID session ID")
	}
	defer func() { _ = adapter.CloseThread(handle) }()

	// Turn 1
	var events []AdapterEvent
	_, done1, err := adapter.StartTurn(context.Background(), handle, TurnStartSpec{Prompt: "first"}, func(ev AdapterEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	out1 := <-done1
	if out1.State != TurnCompleted {
		t.Fatalf("turn 1 state=%s err=%s", out1.State, out1.ErrorMessage)
	}
	ans1, src1, avail1, _ := SelectFinalAnswer(out1.State, out1.Items)
	if !avail1 || src1 != AnswerSourceFinal || ans1 != "FINAL_ANSWER_1" {
		t.Fatalf("unexpected answer1: avail=%v src=%s ans=%q", avail1, src1, ans1)
	}
	if len(events) < 4 {
		t.Fatalf("expected structured events, got %+v", events)
	}
	foundToolStart := false
	foundToolEnd := false
	foundToolDone := false
	for _, ev := range events {
		if ev.ItemID == "tu_1" && ev.Kind == "tool" && ev.ToolStatus == "running" && ev.Summary == "Read main.go" {
			foundToolStart = true
		}
		if ev.ItemID == "tu_1" && ev.Kind == "tool" && ev.ToolStatus == "completed" && ev.Summary == "Read main.go" {
			foundToolEnd = true
		}
		if ev.Kind == "progress" && ev.Summary == "Tool completed; waiting for model..." {
			foundToolDone = true
		}
	}
	if !foundToolStart || !foundToolEnd || !foundToolDone {
		t.Fatalf("expected Claude tool start/end + progress events (start=%v end=%v prog=%v), got %+v",
			foundToolStart, foundToolEnd, foundToolDone, events)
	}

	// Turn 2 reuses resident process
	_, done2, err := adapter.StartTurn(context.Background(), handle, TurnStartSpec{Prompt: "second"}, nil)
	if err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	out2 := <-done2
	ans2, _, _, _ := SelectFinalAnswer(out2.State, out2.Items)
	if ans2 != "FINAL_ANSWER_2" {
		t.Fatalf("expected FINAL_ANSWER_2, got %q", ans2)
	}
	mu.Lock()
	spawnsAfter2 := len(spawnArgs)
	mu.Unlock()
	if spawnsAfter2 != 1 {
		t.Fatalf("expected 1 spawn across 2 same-model turns, got %d", spawnsAfter2)
	}

	// Turn 3 overrides model -> respawns with --resume <sid> --model claude-opus
	_, done3, err := adapter.StartTurn(context.Background(), handle, TurnStartSpec{Prompt: "third", Model: "claude-opus"}, nil)
	if err != nil {
		t.Fatalf("StartTurn 3: %v", err)
	}
	out3 := <-done3
	ans3, _, _, _ := SelectFinalAnswer(out3.State, out3.Items)
	if ans3 != "FINAL_ANSWER_3" {
		t.Fatalf("expected FINAL_ANSWER_3, got %q", ans3)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(spawnArgs) != 2 {
		t.Fatalf("expected respawn on model change, spawns=%d", len(spawnArgs))
	}
	joined2 := strings.Join(spawnArgs[1], " ")
	if !strings.Contains(joined2, "--resume "+handle.NativeSessionID) || !strings.Contains(joined2, "--model claude-opus") {
		t.Fatalf("expected --resume and --model claude-opus in respawn args: %s", joined2)
	}
}

func TestClaudeLongRoleHintUsesPromptFileAndCleansUp(t *testing.T) {
	longRole := strings.Repeat("Strict architecture review checklist line.\n", 1600) // ~67 KiB (> Windows 32,767 UTF-16 limit)
	var (
		capturedArgs []string
		hintFilePath string
	)
	adapter := &ClaudeAdapter{
		spawn: func(executable string, args []string, workdir string, env []string) (workerProcess, error) {
			capturedArgs = append([]string(nil), args...)
			for i := 0; i < len(args)-1; i++ {
				if args[i] == "--append-system-prompt-file" {
					hintFilePath = args[i+1]
				}
			}
			fp := newPipeFakeProc()
			go func() {
				defer fp.finish()
				sc := bufio.NewScanner(fp.inR)
				for sc.Scan() {
					var m map[string]any
					_ = json.Unmarshal([]byte(sc.Text()), &m)
					if m["type"] == "control_request" {
						reqID, _ := m["request_id"].(string)
						_, _ = io.WriteString(fp.outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+reqID+`"}}`+"\n")
					}
				}
			}()
			return fp, nil
		},
	}

	h, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "w_cl_long_role", Executable: "claude.exe", WorkspaceRoot: t.TempDir(),
		AccessMode: harnesses.AccessReadOnly, RoleHint: longRole,
	})
	if err != nil {
		t.Fatalf("OpenThread with 67 KiB role_hint failed: %v", err)
	}
	if slices.Contains(capturedArgs, "--append-system-prompt") || hintFilePath == "" {
		t.Fatalf("expected --append-system-prompt-file without inline --append-system-prompt, args=%v", capturedArgs)
	}
	content, err := os.ReadFile(hintFilePath)
	if err != nil || string(content) != strings.TrimSpace(longRole) {
		t.Fatalf("prompt file mismatch: err=%v gotLen=%d wantLen=%d", err, len(content), len(strings.TrimSpace(longRole)))
	}
	if err := adapter.CloseThread(h); err != nil {
		t.Fatalf("CloseThread failed: %v", err)
	}
	if _, err := os.Stat(hintFilePath); !os.IsNotExist(err) {
		t.Fatalf("expected temp role_hint file %q removed on CloseThread, stat err=%v", hintFilePath, err)
	}
}
