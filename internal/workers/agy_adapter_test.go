package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestAgyLaunchEnvironment(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("managed worker environment filtering is Windows-only")
	}
	t.Setenv("HTTPS_PROXY", "http://test-proxy.invalid")
	t.Setenv("ASTERHAND_CALLER_TOKEN", "secret-token")
	t.Setenv("ASTERHAND_MANAGED_HARNESS", "caller")
	env := agyWorkerEnv()
	for _, item := range env {
		if strings.HasPrefix(item, "ASTERHAND_CALLER_TOKEN=") {
			t.Fatalf("leaked caller token env: %s", item)
		}
	}
	for _, expected := range []string{"HTTPS_PROXY=http://test-proxy.invalid", "ASTERHAND_MANAGED_WORKER=1", "ASTERHAND_MANAGED_HARNESS=antigravity"} {
		if !slices.Contains(env, expected) {
			t.Errorf("missing %s", expected)
		}
	}
}

func TestAgyRPCErrorMapsLoginRequired(t *testing.T) {
	a := NewAntigravityAdapter()
	s := acpSession{adapter: &a.acpWorkerAdapter}
	if err := s.acpRPCError(-32000, "Authentication required: please sign in"); !errors.Is(err, errAgyLoginRequired) {
		t.Fatalf("unexpected login error: %v", err)
	}
	if err := s.acpRPCError(-32603, "turn waiting for permission"); !strings.Contains(err.Error(), "-32603") || !strings.Contains(err.Error(), "waiting for permission") {
		t.Fatalf("unexpected RPC error: %v", err)
	}
}

func TestAgyLaunchGuards(t *testing.T) {
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	for _, tc := range []struct {
		name string
		spec ThreadOpenSpec
		want string
	}{
		{"gui_exe", ThreadOpenSpec{Executable: filepath.Join("Programs", "Antigravity", "Antigravity.exe"), WorkspaceRoot: ws, AccessMode: harnesses.AccessReadOnly}, "Antigravity.exe"},
		{"bad_access", ThreadOpenSpec{Executable: "agy", WorkspaceRoot: ws, AccessMode: "full_admin"}, "unsupported_access_mode"},
		{"disabled_memory", ThreadOpenSpec{Executable: "agy", WorkspaceRoot: ws, AccessMode: harnesses.AccessReadOnly, MemoryMode: MemoryModeDisabled}, "unsupported_memory_mode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.OpenThread(context.Background(), tc.spec)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestAgyOpenThreadLifecycleModesAndNativeSteer(t *testing.T) {
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	var (
		mu             sync.Mutex
		capturedArgs   []string
		capturedCwd    string
		capturedAppend string
		capturedModes  []string
		promptCount    int
	)
	steerGate := make(chan struct{})
	firstPromptSeen := make(chan struct{})

	a.spawn = func(_ string, args []string, cwd string, _ []string) (workerProcess, error) {
		mu.Lock()
		capturedArgs = append([]string(nil), args...)
		capturedCwd = cwd
		mu.Unlock()
		p := newPipeFakeProc()
		go func() {
			defer p.finish()
			enc := json.NewEncoder(p.outW)
			sc := bufio.NewScanner(p.inR)
			mode := "default"
			model := "gemini-4-neon"
			effort := "high"
			var activePromptID int
			opts := func() any {
				return []map[string]any{
					{"id": "mode", "currentValue": mode, "options": []map[string]string{{"value": "default"}, {"value": "accept-edits"}, {"value": "auto"}}},
					{"id": "model", "currentValue": model, "options": []map[string]string{{"value": "gemini-4-neon"}, {"value": "gemini-pro-orchestrator"}}},
					{"id": "thought_level", "currentValue": effort, "options": []map[string]string{{"value": "high"}, {"value": "low"}}},
				}
			}
			for sc.Scan() {
				var msg struct {
					ID     int             `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				switch msg.Method {
				case "initialize":
					var ip struct {
						ClientCapabilities struct {
							Elicitation struct {
								Form map[string]any `json:"form"`
							} `json:"elicitation"`
						} `json:"clientCapabilities"`
					}
					_ = json.Unmarshal(msg.Params, &ip)
					if ip.ClientCapabilities.Elicitation.Form == nil {
						t.Errorf("missing elicitation.form client capability")
					}
					_ = enc.Encode(map[string]any{
						"id": msg.ID,
						"result": map[string]any{
							"protocolVersion": 1,
							"agentCapabilities": map[string]any{
								"_meta": map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": true}}},
							},
						},
					})
				case "session/new":
					var sp struct {
						Meta struct {
							Antigravity struct {
								SystemPrompt struct {
									Append string `json:"append"`
								} `json:"systemPrompt"`
							} `json:"antigravity"`
						} `json:"_meta"`
					}
					_ = json.Unmarshal(msg.Params, &sp)
					mu.Lock()
					capturedAppend = sp.Meta.Antigravity.SystemPrompt.Append
					mu.Unlock()
					_ = enc.Encode(map[string]any{
						"id": msg.ID,
						"result": map[string]any{
							"sessionId": "sid-1",
							"models": map[string]any{
								"availableModels": []map[string]string{
									{"modelId": "gemini-4-neon-high"},
									{"modelId": "gemini-4-neon-low"},
								},
							},
							"modes": map[string]any{
								"currentModeId":  "default",
								"availableModes": []map[string]string{{"id": "default"}, {"id": "accept-edits"}, {"id": "auto"}},
							},
							"configOptions": opts(),
						},
					})
				case "session/set_config_option":
					var cp struct {
						ConfigID string `json:"configId"`
						Value    string `json:"value"`
					}
					_ = json.Unmarshal(msg.Params, &cp)
					switch cp.ConfigID {
					case "mode":
						mode = cp.Value
						mu.Lock()
						capturedModes = append(capturedModes, mode)
						mu.Unlock()
					case "model":
						model = cp.Value
					case "thought_level":
						effort = cp.Value
					}
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"configOptions": opts()}})
				case "session/prompt":
					var pp struct {
						Prompt []struct{ Text string } `json:"prompt"`
					}
					_ = json.Unmarshal(msg.Params, &pp)
					mu.Lock()
					promptCount++
					n := promptCount
					mu.Unlock()
					if n == 1 {
						activePromptID = msg.ID
						_ = enc.Encode(map[string]any{
							"method": "session/update",
							"params": map[string]any{
								"sessionId": "sid-1",
								"update":    map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc1", "name": "run_command", "kind": "execute", "title": "git status", "rawInput": map[string]string{"CommandLine": "git status"}},
							},
						})
						close(firstPromptSeen)
					} else if n == 2 && strings.Contains(pp.Prompt[0].Text, "reject-me") {
						// Simulate agy acp rejecting concurrent steer during permission wait.
						_ = enc.Encode(map[string]any{
							"id":    msg.ID,
							"error": map[string]any{"code": -32603, "message": "the running prompt is waiting for a permission"},
						})
					} else if n == 3 {
						// Simulate native agy acp handoff: resolve prompt #1 immediately, complete turn on prompt #3.
						_ = enc.Encode(map[string]any{"id": activePromptID, "result": map[string]string{"stopReason": "end_turn"}})
						select {
						case <-steerGate:
						case <-p.Done():
							return
						}
						_ = enc.Encode(map[string]any{
							"method": "session/update",
							"params": map[string]any{
								"sessionId": "sid-1",
								"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "steered:" + pp.Prompt[0].Text}},
							},
						})
						_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]string{"stopReason": "end_turn"}})
					}
				case "session/close":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{}})
				}
			}
		}()
		return p, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	h, err := a.OpenThread(ctx, ThreadOpenSpec{
		WorkerID:        "w1",
		Executable:      "agy",
		WorkspaceRoot:   ws,
		AccessMode:      harnesses.AccessWorkspaceWrite,
		ApprovalMode:    ApprovalModeAskHuman,
		RoleHint:        "Act as senior reviewer.",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseThread(h)

	mu.Lock()
	if capturedCwd != ws || slices.Contains(capturedArgs, "--gemini-dir") || slices.Contains(capturedArgs, "--sandbox") || slices.Contains(capturedArgs, "--agent") {
		t.Fatalf("unexpected launch cwd=%q args=%v", capturedCwd, capturedArgs)
	}
	if capturedAppend != "Act as senior reviewer." {
		t.Fatalf("expected RoleHint in _meta.antigravity.systemPrompt.append, got %q", capturedAppend)
	}
	if !slices.Equal(capturedModes, []string{"accept-edits"}) {
		t.Fatalf("expected ask_human -> accept-edits mode, got %v", capturedModes)
	}
	mu.Unlock()

	events := make(chan AdapterEvent, 20)
	var resolvedModel, resolvedEffort string
	turnID, done, err := a.StartTurn(ctx, h, TurnStartSpec{
		Prompt:        "check repo",
		AttemptTurnID: "att-1",
		Model:         "gemini-4-neon-low",
		OnConfigResolved: func(m, e string) error {
			resolvedModel, resolvedEffort = m, e
			return nil
		},
	}, func(ev AdapterEvent) { events <- ev })
	if err != nil {
		t.Fatal(err)
	}
	if resolvedModel != "gemini-4-neon-low" || resolvedEffort != "low" {
		t.Fatalf("unexpected resolved config: %s / %s", resolvedModel, resolvedEffort)
	}

	<-firstPromptSeen

	// Rejected steer must return error WITHOUT terminating the running turn.
	if err := a.SteerTurn(ctx, h, turnID, "reject-me"); err == nil || !strings.Contains(err.Error(), "-32603") {
		t.Fatalf("expected -32603 steer rejection, got %v", err)
	}
	select {
	case out := <-done:
		t.Fatalf("turn terminated prematurely after rejected steer: %+v", out)
	default:
	}

	// Accepted native steer hands off turn waiter and returns nil immediately.
	if err := a.SteerTurn(ctx, h, turnID, "STEER_OK_42"); err != nil {
		t.Fatalf("expected native steer success, got %v", err)
	}
	close(steerGate)
	out := <-done
	if out.State != TurnCompleted || len(out.Items) != 1 || out.Items[0].Text != "steered:STEER_OK_42" {
		t.Fatalf("unexpected steered turn outcome: %+v", out)
	}

	// Verify native tool timeline summary was preserved (not stripped!).
	close(events)
	sawCommand := false
	for ev := range events {
		if ev.Kind == "command" && strings.Contains(ev.Summary, "git status") {
			sawCommand = true
		}
	}
	if !sawCommand {
		t.Fatal("expected native command timeline event containing 'git status'")
	}

	// Verify read_only launch creates ephemeral --add-dir agent file without touching workspace.
	aRO := NewAntigravityAdapter()
	var roArgs []string
	var roAgentBody string
	aRO.spawn = func(_ string, args []string, cwd string, _ []string) (workerProcess, error) {
		roArgs = append([]string(nil), args...)
		if cwd != ws {
			t.Errorf("read_only cwd=%q, want %q", cwd, ws)
		}
		idx := slices.Index(args, "--add-dir")
		if idx >= 0 && idx+1 < len(args) {
			b, err := os.ReadFile(filepath.Join(args[idx+1], ".agents", "agents", agyReadOnlyAgentName+".md"))
			if err != nil {
				t.Errorf("missing read-only agent file: %v", err)
			}
			roAgentBody = string(b)
		}
		return nil, errors.New("stop after capture")
	}
	_, _ = aRO.OpenThread(ctx, ThreadOpenSpec{WorkerID: "w-ro", Executable: "agy", WorkspaceRoot: ws, AccessMode: harnesses.AccessReadOnly})
	if !slices.Contains(roArgs, "--agent") || slices.Contains(roArgs, "--gemini-dir") ||
		!strings.Contains(roAgentBody, "read_file") || strings.Contains(roAgentBody, "edit_file") || strings.Contains(roAgentBody, "run_command") {
		t.Fatalf("unexpected read-only launch args=%v body=%q", roArgs, roAgentBody)
	}
}

func TestAgyReadOnlySessionInjectsHTTPMCPAndReleasesOnClose(t *testing.T) {
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	var (
		mu             sync.Mutex
		capturedNew    map[string]any
		capturedResume map[string]any
	)
	a.spawn = func(_ string, args []string, _ string, _ []string) (workerProcess, error) {
		if slices.Contains(args, "--gemini-dir") {
			t.Errorf("read_only AGY must not isolate --gemini-dir: %v", args)
		}
		fp := newPipeFakeProc()
		go func() {
			defer fp.finish()
			enc := json.NewEncoder(fp.outW)
			sc := bufio.NewScanner(fp.inR)
			for sc.Scan() {
				var msg struct {
					ID     int            `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				switch msg.Method {
				case "initialize":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					mu.Lock()
					capturedNew = msg.Params
					mu.Unlock()
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "sid-mcp"}})
				case "session/resume":
					mu.Lock()
					capturedResume = msg.Params
					mu.Unlock()
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "sid-mcp"}})
				case "session/close":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{}})
				}
			}
		}()
		return fp, nil
	}

	var released atomic.Int32
	ep := &ReadOnlyMCPEndpoint{
		URL:         "http://127.0.0.1:43210/mcp",
		BearerToken: "tok-secret-1",
		ServerName:  ReadOnlyMCPServerName,
		ToolName:    ReadOnlyMCPToolName,
		Release:     func() { released.Add(1) },
	}
	h, err := a.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "w-mcp", Executable: "agy", WorkspaceRoot: ws,
		AccessMode: harnesses.AccessReadOnly, ReadOnlyMCP: ep,
	})
	if err != nil {
		t.Fatalf("OpenThread(new): %v", err)
	}
	if err := a.CloseThread(h); err != nil {
		t.Fatalf("CloseThread: %v", err)
	}
	if released.Load() != 1 {
		t.Fatalf("expected ReadOnlyMCP released once on CloseThread, got %d", released.Load())
	}

	ep2 := &ReadOnlyMCPEndpoint{
		URL:         "http://127.0.0.1:43211/mcp",
		BearerToken: "tok-secret-2",
		ServerName:  ReadOnlyMCPServerName,
		ToolName:    ReadOnlyMCPToolName,
	}
	h2, err := a.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "w-mcp", Executable: "agy", WorkspaceRoot: ws,
		AccessMode: harnesses.AccessReadOnly, NativeSessionID: "sid-mcp", ReadOnlyMCP: ep2,
	})
	if err != nil {
		t.Fatalf("OpenThread(resume): %v", err)
	}
	_ = a.CloseThread(h2)

	for label, payload := range map[string]map[string]any{"session/new": capturedNew, "session/resume": capturedResume} {
		raw, _ := json.Marshal(payload["mcpServers"])
		s := string(raw)
		if !strings.Contains(s, `"type":"http"`) || !strings.Contains(s, `"name":"asterhand_ro"`) || !strings.Contains(s, "Bearer tok-secret-") {
			t.Fatalf("%s missing HTTP MCP server config: %s", label, s)
		}
	}
}

func TestAgyReconcileSkipsProcessSpawnAndAdmitResumeBlocksRevokedLaunch(t *testing.T) {
	// P2-2:
	// 1) ReconcileTurn on Antigravity skips spawning a process because InspectThreadTurns is unsupported.
	// 2) AdmitResume rejection kills child and fails OpenThread cleanly.
	a := NewAntigravityAdapter()
	spawnCalls := 0
	a.spawn = func(_ string, _ []string, _ string, _ []string) (workerProcess, error) {
		spawnCalls++
		return newPipeFakeProc(), nil
	}
	svc, ws := setupInteractiveTestService(t, harnesses.HarnessAntigravity, a)
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_rec_agy", HarnessID: harnesses.HarnessAntigravity, WorkspaceRoot: ws,
		AccessMode: harnesses.AccessWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	w.NativeSessionID = "sid-existing"
	if err := svc.store.SaveWorker(w); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	turnRow := Turn{
		ID: "turn_rec_agy", WorkerID: w.ID, WorkspaceID: w.WorkspaceID, HarnessID: harnesses.HarnessAntigravity,
		State: TurnReconcile, ClientCorrelationID: "corr-1", StartedAt: now, UpdatedAt: now,
	}
	if err := svc.store.SaveTurn(turnRow); err != nil {
		t.Fatal(err)
	}
	got, err := svc.ReconcileTurn(context.Background(), turnRow.ID)
	if err != nil || got.State != TurnReconcile {
		t.Fatalf("expected TurnReconcile unchanged, got %+v err=%v", got, err)
	}
	if spawnCalls != 0 {
		t.Fatalf("ReconcileTurn must NOT spawn agy when InspectThreadTurns is unsupported (spawnCalls=%d)", spawnCalls)
	}

	// Verify AdmitResume rejection aborts OpenThread and cleans up child.
	_, err = a.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID:      "w-admit",
		Executable:    "agy",
		WorkspaceRoot: ws,
		AccessMode:    harnesses.AccessReadOnly,
		AdmitResume: func(_ context.Context, proc workerProcess, resume func() error) error {
			return errors.New("forbidden: revoked before resume")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "revoked before resume") {
		t.Fatalf("expected AdmitResume revocation error, got %v", err)
	}
}

func TestAgyIdleExitRespawnUsesCurrentTurnContext(t *testing.T) {
	// P2-4: After Turn 1 completes and Turn 1's context is cancelled, an idle agy process exiting
	// must respawn cleanly using Turn 2's fresh context instead of Turn 1's cancelled context.
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	var spawnCount atomic.Int32
	var firstProc *pipeFakeProc

	a.spawn = func(_ string, _ []string, _ string, _ []string) (workerProcess, error) {
		n := spawnCount.Add(1)
		fp := newPipeFakeProc()
		if n == 1 {
			firstProc = fp
		}
		go func() {
			defer fp.finish()
			enc := json.NewEncoder(fp.outW)
			sc := bufio.NewScanner(fp.inR)
			for sc.Scan() {
				var msg struct {
					ID     int    `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				switch msg.Method {
				case "initialize":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new", "session/resume":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "sid-respawn"}})
				case "session/prompt":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]string{"stopReason": "end_turn"}})
				case "session/close":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{}})
				}
			}
		}()
		return fp, nil
	}

	turn1Ctx, turn1Cancel := context.WithCancel(context.Background())
	h, err := a.OpenThread(turn1Ctx, ThreadOpenSpec{
		WorkerID:      "w-respawn",
		Executable:    "agy",
		WorkspaceRoot: ws,
		AccessMode:    harnesses.AccessReadOnly,
		AdmitResume: func(curCtx context.Context, _ workerProcess, resume func() error) error {
			if err := curCtx.Err(); err != nil {
				return err
			}
			return resume()
		},
	})
	if err != nil {
		t.Fatalf("Turn 1 OpenThread: %v", err)
	}
	defer a.CloseThread(h)

	_, done1, err := a.StartTurn(turn1Ctx, h, TurnStartSpec{Prompt: "turn 1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := <-done1; out.State != TurnCompleted {
		t.Fatalf("Turn 1 failed: %+v", out)
	}
	// Cancel Turn 1 context (as service_runner defer rt.signalCancel does) and let idle proc exit!
	turn1Cancel()
	firstProc.finish()
	sess := h.ProcessRef.(*acpSession)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		closed := sess.closed
		sess.mu.Unlock()
		if closed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	turn2Ctx, turn2Cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer turn2Cancel()
	_, done2, err := a.StartTurn(turn2Ctx, h, TurnStartSpec{Prompt: "turn 2"}, nil)
	if err != nil {
		t.Fatalf("Turn 2 respawn failed with fresh ctx: %v", err)
	}
	if out := <-done2; out.State != TurnCompleted {
		t.Fatalf("Turn 2 failed: %+v", out)
	}
	if spawnCount.Load() != 2 {
		t.Fatalf("expected 2 spawns (initial + idle respawn), got %d", spawnCount.Load())
	}
}
