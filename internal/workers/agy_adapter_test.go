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

type acpExitedRoot struct {
	*pipeFakeProc
	err    error
	killed bool
}

func (p *acpExitedRoot) Kill() error {
	p.killed = true
	p.finish()
	return p.err
}

func TestAgyRPCErrorMapsLoginRequired(t *testing.T) {
	a := NewAntigravityAdapter()
	s := deepseekSession{adapter: &a.acpWorkerAdapter}
	if err := s.acpRPCError(-32000, "Authentication required: please sign in"); !errors.Is(err, errAgyLoginRequired) {
		t.Fatalf("unexpected login error: %v", err)
	}
	if err := s.acpRPCError(-32603, "turn waiting for permission"); !strings.Contains(err.Error(), "-32603") || !strings.Contains(err.Error(), "waiting for permission") {
		t.Fatalf("unexpected RPC error: %v", err)
	}
}

func TestACPExitedRootRequiresJobStopBeforeCloseOrRespawn(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		p := &acpExitedRoot{pipeFakeProc: newPipeFakeProc()}
		p.finish()
		if !confirmed {
			p.err = errors.New("live descendant")
		}
		spawned := false
		a := &DeepSeekAdapter{spawn: func(string, []string, string, []string) (workerProcess, error) {
			spawned = true
			return nil, errors.New("test replacement")
		}}
		s := &deepseekSession{adapter: a, proc: p, closed: true}
		h := ThreadHandle{ProcessRef: s}
		if err := a.CloseThread(h); !errors.Is(err, p.err) || !p.killed {
			t.Fatalf("close: %v, killed %v", err, p.killed)
		}
		p.killed = false
		_, _, err := a.StartTurn(context.Background(), h, TurnStartSpec{}, nil)
		if !errors.Is(err, ErrPreStartFailed) || !p.killed || spawned != confirmed {
			t.Fatalf("respawn: err=%v reaped=%v spawned=%v", err, p.killed, spawned)
		}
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

func TestAgyExactBaseModelTakesPrecedenceOverVariantSuffix(t *testing.T) {
	const want = "gemini-pro-orchestrator-neon"
	s := &deepseekSession{
		closed:       true,
		currentModel: want,
		modelOptions: map[string]string{want: want, "gemini-pro-orchestrator": "gemini-pro-orchestrator"},
		agyModels:    map[string]string{want: want},
	}
	if err := s.applyAgyOverrides(context.Background(), want, ""); err != nil {
		t.Fatal("a standalone model was misinterpreted as a reasoning variant", err)
	}
}

func TestAgyModeResolutionMatchesClaudeCode(t *testing.T) {
	fullModes := map[string]bool{"default": true, "accept-edits": true, "auto": true, "plan": true}
	noAutoModes := map[string]bool{"default": true, "accept-edits": true, "plan": true}
	for _, tc := range []struct {
		access, approval string
		modes            map[string]bool
		wantACP, wantEff string
	}{
		{harnesses.AccessReadOnly, ApprovalModeDenyEscalation, fullModes, "default", ApprovalModeDenyEscalation},
		{harnesses.AccessWorkspaceWrite, "", fullModes, "auto", ApprovalModeAuto},
		{harnesses.AccessWorkspaceWrite, ApprovalModeAuto, fullModes, "auto", ApprovalModeAuto},
		{harnesses.AccessWorkspaceWrite, ApprovalModeAuto, noAutoModes, "accept-edits", ApprovalModeAskHuman},
		{harnesses.AccessWorkspaceWrite, ApprovalModeAskHuman, fullModes, "accept-edits", ApprovalModeAskHuman},
		{harnesses.AccessWorkspaceWrite, ApprovalModeStrictDeny, fullModes, "default", ApprovalModeStrictDeny},
	} {
		gotACP, gotEff := resolveAgyTargetMode(tc.access, tc.approval, tc.modes)
		if gotACP != tc.wantACP || gotEff != tc.wantEff {
			t.Errorf("%s/%s: got (%q,%q), want (%q,%q)", tc.access, tc.approval, gotACP, gotEff, tc.wantACP, tc.wantEff)
		}
	}
}

func TestAgyReadOnlyAndClaudeGitCommandFilters(t *testing.T) {
	for _, okCmd := range []string{
		"git status --short",
		"git diff HEAD~1",
		"git diff -- .",
		"git log -n 5 --oneline",
		"rg TODO .",
		"rg TODO internal/",
		"Select-String -Path src\\* -Pattern foo -Recurse",
		"Get-ChildItem -Recurse | Select-Object -First 20",
		"git branch",
		"git branch -a",
		"git branch --show-current",
		"git branch --list feat/*",
		"git tag",
		"git tag -l v*",
		"go list ./...",
	} {
		if !isSafeReadOnlyAgyCommand(okCmd) {
			t.Errorf("expected read-only safe command: %q", okCmd)
		}
	}
	for _, badCmd := range []string{
		"git commit -m x",
		"git checkout -- .",
		"git branch new-branch",
		"git branch -D feat",
		"git tag v1.0.0",
		"git tag -a v1.0.0 -m release",
		"git status > out.txt",
		"git status && del foo.txt",
		"git status; Remove-Item foo.txt",
		"rg foo | Set-Content bar.txt",
		"git -c core.pager=calc status",
		"powershell -Command 'Set-Content x y'",
	} {
		if isSafeReadOnlyAgyCommand(badCmd) {
			t.Errorf("expected mutating/unsafe command to be blocked: %q", badCmd)
		}
	}
	ws := t.TempDir()
	nodeHome := t.TempDir()
	if commandTouchesHardRedline("git diff -- .", ws, nodeHome) {
		t.Fatal("git diff -- . inside normal workspace must NOT trigger hard redline")
	}
	if commandTouchesHardRedline("rg TODO .", ws, nodeHome) {
		t.Fatal("rg TODO . inside normal workspace must NOT trigger hard redline")
	}
	if !commandTouchesHardRedline("Get-Content "+filepath.Join(nodeHome, "node.json"), ws, nodeHome) {
		t.Fatal("command referencing nodeHome must trigger hard redline")
	}
	if !commandTouchesHardRedline("rg secret ~/.ssh/id_rsa", ws, nodeHome) {
		t.Fatal("command referencing ~/.ssh must trigger hard redline")
	}
	if pathsTouchHardRedline([]string{"."}, ws, nodeHome) {
		t.Fatal("relative '.' path inside normal workspace must NOT trigger hard redline")
	}
	if !pathsTouchHardRedline([]string{filepath.Join(nodeHome, "secrets.json")}, ws, nodeHome) {
		t.Fatal("nodeHome path must trigger hard redline")
	}
	for _, okGit := range []string{"git status", "git status --short", "git diff main", "git log -n 3"} {
		if !isClaudeAlignedReadOnlyGitCommand(okGit) {
			t.Errorf("expected claude-aligned read-only git: %q", okGit)
		}
	}
	for _, badGit := range []string{"git status && echo x", "git status | cat", "git commit -m a", "git show HEAD"} {
		if isClaudeAlignedReadOnlyGitCommand(badGit) {
			t.Errorf("expected rejected claude-aligned git: %q", badGit)
		}
	}
}

func TestAgyPermissionPoliciesAndCancelTurn(t *testing.T) {
	p := newPipeFakeProc()
	defer p.finish()
	a := NewAntigravityAdapter()
	var cancelled bool
	turnCtx, turnCancel := context.WithCancel(context.Background())
	defer turnCancel()
	active := &deepseekActiveTurn{
		sessionID:  "s1",
		turnCtx:    turnCtx,
		turnCancel: turnCancel,
		onInteraction: func(_ context.Context, req InteractionRequest) (InteractionDecision, error) {
			if strings.Contains(req.Command, "strict_trigger") {
				return InteractionDecision{Decision: DecisionCancelTurn, Actor: "policy", Message: "strict_deny policy"}, nil
			}
			return InteractionDecision{Decision: DecisionAllowOnce, Actor: "human"}, nil
		},
	}
	s := &deepseekSession{proc: p, adapter: &a.acpWorkerAdapter, active: active, sessionID: "s1"}
	dec := json.NewDecoder(p.inR)

	sendPerm := func(access, approval, name, kind string, rawInput map[string]any) (string, string) {
		s.openSpec.AccessMode = access
		s.openSpec.ApprovalMode = approval
		raw, _ := json.Marshal(map[string]any{
			"sessionId": "s1",
			"toolCall":  map[string]any{"name": name, "kind": kind, "rawInput": rawInput},
			"options":   []map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "deny", "kind": "reject_once"}},
		})
		go s.handleAgyServerRequest(p, json.RawMessage(`"perm-1"`), "session/request_permission", raw)
		var resp struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Result struct {
				Outcome struct {
					Outcome  string `json:"outcome"`
					OptionID string `json:"optionId"`
				} `json:"outcome"`
			} `json:"result"`
		}
		if err := dec.Decode(&resp); err != nil {
			t.Fatal(err)
		}
		return resp.Result.Outcome.Outcome, resp.Result.Outcome.OptionID
	}

	// 1. Recursive asterhand MCP is always denied even in workspace_write.
	if _, opt := sendPerm(harnesses.AccessWorkspaceWrite, ApprovalModeAskHuman, "mcp_asterhand_workers_create", "other", nil); opt != "deny" {
		t.Fatalf("expected asterhand MCP deny, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessWorkspaceWrite, ApprovalModeAskHuman, "call_mcp_tool", "other", map[string]any{"ServerName": "asterhand", "ToolName": "workers_send"}); opt != "deny" {
		t.Fatalf("expected call_mcp_tool asterhand deny, got %q", opt)
	}
	// 2. read_only allows safe inspection commands (including '.' inside workspace), denies edits, mutating commands, and nodeHome.
	s.openSpec.WorkspaceRoot = t.TempDir()
	s.openSpec.NodeHome = t.TempDir()
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "run_command", "execute", map[string]any{"CommandLine": "git status --short"}); opt != "allow" {
		t.Fatalf("expected read_only git status allow, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "run_command", "execute", map[string]any{"CommandLine": "rg TODO ."}); opt != "allow" {
		t.Fatalf("expected read_only rg TODO . allow, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "run_command", "execute", map[string]any{"CommandLine": "Get-Content " + filepath.Join(s.openSpec.NodeHome, "node.json")}); opt != "deny" {
		t.Fatalf("expected read_only nodeHome read deny, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "run_command", "execute", map[string]any{"CommandLine": "git branch oops"}); opt != "deny" {
		t.Fatalf("expected read_only git branch create deny, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "run_command", "execute", map[string]any{"CommandLine": "git commit -m bad"}); opt != "deny" {
		t.Fatalf("expected read_only mutating git deny, got %q", opt)
	}
	if _, opt := sendPerm(harnesses.AccessReadOnly, ApprovalModeDenyEscalation, "edit_file", "edit", map[string]any{"Path": "hello.txt"}); opt != "deny" {
		t.Fatalf("expected read_only edit deny, got %q", opt)
	}
	// 3. workspace_write + ask_human (including auto downgraded to ask_human) auto-allows git diff without hitting interaction handler.
	s.agyEffectiveApproval = ApprovalModeAskHuman
	if _, opt := sendPerm(harnesses.AccessWorkspaceWrite, ApprovalModeAuto, "run_command", "execute", map[string]any{"CommandLine": "git diff HEAD"}); opt != "allow" {
		t.Fatalf("expected downgraded auto->ask_human git diff allow, got %q", opt)
	}
	s.agyEffectiveApproval = ""
	// 4. DecisionCancelTurn (strict_deny) sends outcome=cancelled AND session/cancel notification + sets TurnBlockedApproval.
	outcome, _ := sendPerm(harnesses.AccessWorkspaceWrite, ApprovalModeStrictDeny, "run_command", "execute", map[string]any{"CommandLine": "echo strict_trigger"})
	if outcome != "cancelled" {
		t.Fatalf("expected cancelled outcome on strict_deny, got %q", outcome)
	}
	var cancelNotif struct {
		Method string `json:"method"`
	}
	if err := dec.Decode(&cancelNotif); err != nil || cancelNotif.Method != "session/cancel" {
		t.Fatalf("expected session/cancel notification, got %+v err=%v", cancelNotif, err)
	}
	s.mu.Lock()
	cancelled = active.blockedCode == TurnBlockedApproval
	s.mu.Unlock()
	if !cancelled {
		t.Fatalf("expected blockedCode=%s, got %q", TurnBlockedApproval, active.blockedCode)
	}
}

func TestAgyElicitationMultiQuestionAndCancel(t *testing.T) {
	p := newPipeFakeProc()
	defer p.finish()
	a := NewAntigravityAdapter()
	var gotReq InteractionRequest
	decision := InteractionDecision{
		Decision: DecisionAnswer,
		Answers: map[string][]string{
			"q1": {"Blue"},
			"q2": {"Custom answer"},
		},
	}
	active := &deepseekActiveTurn{
		sessionID: "s1",
		turnCtx:   context.Background(),
		onInteraction: func(_ context.Context, req InteractionRequest) (InteractionDecision, error) {
			gotReq = req
			return decision, nil
		},
	}
	s := &deepseekSession{proc: p, adapter: &a.acpWorkerAdapter, active: active, sessionID: "s1"}
	dec := json.NewDecoder(p.inR)

	params := json.RawMessage(`{
		"sessionId":"s1",
		"toolCallId":"call_q",
		"mode":"form",
		"message":"The agent has 2 questions.",
		"requestedSchema":{
			"type":"object",
			"properties":{
				"q1":{"type":"string","title":"Preferred color","oneOf":[{"const":"1","title":"Red"},{"const":"2","title":"Blue"}]},
				"q1_other":{"type":"string","title":"Other"},
				"q2":{"type":"string","title":"Mode","oneOf":[{"const":"1","title":"Fast"},{"const":"2","title":"Thorough"}]},
				"q2_other":{"type":"string","title":"Other"}
			}
		}
	}`)
	go s.handleAgyServerRequest(p, json.RawMessage(`"elicit-1"`), "elicitation/create", params)
	var resp struct {
		ID     string `json:"id"`
		Result struct {
			Action  string            `json:"action"`
			Content map[string]string `json:"content"`
		} `json:"result"`
	}
	if err := dec.Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if len(gotReq.Questions) != 2 || gotReq.Questions[0].ID != "q1" || gotReq.Questions[1].ID != "q2" {
		t.Fatalf("unexpected parsed questions: %+v", gotReq.Questions)
	}
	if resp.Result.Action != "accept" || resp.Result.Content["q1"] != "2" || resp.Result.Content["q2_other"] != "Custom answer" {
		t.Fatalf("unexpected elicitation reply: %+v", resp)
	}

	// Verify single-textbox fallback dec.Text populates the first unanswered question (q2) rather than dropping it.
	decision = InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"q1": {"Red"}},
		Text:     "Fallback custom for q2",
	}
	go s.handleAgyServerRequest(p, json.RawMessage(`"elicit-fb"`), "elicitation/create", params)
	var fbResp struct {
		Result struct {
			Action  string            `json:"action"`
			Content map[string]string `json:"content"`
		} `json:"result"`
	}
	if err := dec.Decode(&fbResp); err != nil {
		t.Fatal(err)
	}
	if fbResp.Result.Action != "accept" || fbResp.Result.Content["q1"] != "1" || fbResp.Result.Content["q2_other"] != "Fallback custom for q2" {
		t.Fatalf("unexpected fallback elicitation reply: %+v", fbResp)
	}

	// Verify human DecisionCancelTurn cancels turn and sends session/cancel once.
	decision = InteractionDecision{Decision: DecisionCancelTurn, Actor: "human"}
	go s.handleAgyServerRequest(p, json.RawMessage(`"elicit-2"`), "elicitation/create", params)
	var cancelResp struct {
		Result struct {
			Action string `json:"action"`
		} `json:"result"`
	}
	if err := dec.Decode(&cancelResp); err != nil || cancelResp.Result.Action != "cancel" {
		t.Fatalf("expected cancel elicitation response, got %+v err=%v", cancelResp, err)
	}
	var cancelNotif struct {
		Method string `json:"method"`
	}
	if err := dec.Decode(&cancelNotif); err != nil || cancelNotif.Method != "session/cancel" {
		t.Fatalf("expected session/cancel after elicitation cancel, got %+v err=%v", cancelNotif, err)
	}
	s.mu.Lock()
	wasInterrupted := active.interrupted
	// Simulate next turn active on same session: a late cancel for Turn 1 must NOT send session/cancel again.
	turn2 := &deepseekActiveTurn{turnID: "t2", sessionID: "s1"}
	s.active = turn2
	s.mu.Unlock()
	if !wasInterrupted {
		t.Fatal("expected active.interrupted=true after human elicitation cancel")
	}
	if err := s.sendTurnCancelOnce(p, active, "s1"); err != nil {
		t.Fatal(err)
	}
	if turn2.cancelSent {
		t.Fatal("stale turn cancel must not mark turn2 cancelled")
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
	if !slices.Contains(roArgs, "--agent") || !strings.Contains(roAgentBody, "read_file") || strings.Contains(roAgentBody, "edit_file") {
		t.Fatalf("unexpected read-only launch args=%v body=%q", roArgs, roAgentBody)
	}
}

func TestAgySteerTimeoutKeepsTrackingSteerRPCAndInterruptNeverOrdersCancelBeforePrompt(t *testing.T) {
	// P1-1: If caller's steer context expires after dispatchPrompt writes session/prompt #2,
	// waitPromptWithSteer must keep tracking prompt #2 so prompt #1's handoff end_turn does NOT
	// prematurely finish the turn and release the write lock.
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	firstPromptSeen := make(chan struct{})
	steerPromptSeen := make(chan struct{})
	allowHandoff := make(chan struct{})
	allowSteerFinish := make(chan struct{})
	var mu sync.Mutex
	var wireMethods []string

	a.spawn = func(_ string, _ []string, _ string, _ []string) (workerProcess, error) {
		p := newPipeFakeProc()
		go func() {
			defer p.finish()
			enc := json.NewEncoder(p.outW)
			sc := bufio.NewScanner(p.inR)
			var prompt1ID int
			promptCount := 0
			for sc.Scan() {
				var msg struct {
					ID     int             `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				mu.Lock()
				wireMethods = append(wireMethods, msg.Method)
				mu.Unlock()
				switch msg.Method {
				case "initialize":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "sid-steer"}})
				case "session/prompt":
					promptCount++
					if promptCount == 1 {
						prompt1ID = msg.ID
						close(firstPromptSeen)
					} else if promptCount == 2 {
						close(steerPromptSeen)
						go func(p1, p2 int) {
							select {
							case <-allowHandoff:
							case <-p.Done():
								return
							}
							_ = enc.Encode(map[string]any{"id": p1, "result": map[string]string{"stopReason": "end_turn"}})
							select {
							case <-allowSteerFinish:
							case <-p.Done():
								return
							}
							_ = enc.Encode(map[string]any{
								"method": "session/update",
								"params": map[string]any{
									"sessionId": "sid-steer",
									"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "completed-after-timeout"}},
								},
							})
							_ = enc.Encode(map[string]any{"id": p2, "result": map[string]string{"stopReason": "end_turn"}})
						}(prompt1ID, msg.ID)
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
	h, err := a.OpenThread(ctx, ThreadOpenSpec{WorkerID: "w-st", Executable: "agy", WorkspaceRoot: ws, AccessMode: harnesses.AccessWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseThread(h)

	turnID, done, err := a.StartTurn(ctx, h, TurnStartSpec{Prompt: "first"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-firstPromptSeen

	// Steer with a short caller ctx that expires after the prompt hits the wire, BEFORE handoff resolves.
	shortCtx, shortCancel := context.WithCancel(ctx)
	steerErrCh := make(chan error, 1)
	go func() {
		steerErrCh <- a.SteerTurn(shortCtx, h, turnID, "late-steer")
	}()
	<-steerPromptSeen
	shortCancel()
	if sErr := <-steerErrCh; !errors.Is(sErr, context.Canceled) {
		t.Fatalf("expected context.Canceled from short steer caller, got %v", sErr)
	}

	// Now let prompt #1 resolve handoff. The turn MUST NOT finish yet!
	close(allowHandoff)
	select {
	case out := <-done:
		t.Fatalf("turn prematurely completed on superseded prompt handoff: %+v", out)
	case <-time.After(120 * time.Millisecond):
	}

	// Now let prompt #2 finish -> turn completes with prompt #2's answer.
	close(allowSteerFinish)
	out := <-done
	if out.State != TurnCompleted || len(out.Items) != 1 || out.Items[0].Text != "completed-after-timeout" {
		t.Fatalf("unexpected outcome after steer handoff: %+v", out)
	}

	// P1-2: After InterruptTurn, queued or concurrent SteerTurn must NEVER write session/prompt after session/cancel.
	sess := h.ProcessRef.(*deepseekSession)
	sess.mu.Lock()
	cancelledTurn := &deepseekActiveTurn{turnID: "t-cancel", sessionID: "sid-steer", interrupted: true}
	sess.active = cancelledTurn
	sess.mu.Unlock()
	if err := sess.steerBeforeWriteGuard(cancelledTurn, nil); err == nil {
		t.Fatal("expected steerBeforeWriteGuard to reject interrupted turn")
	}
	mu.Lock()
	seenCancel := false
	for _, m := range wireMethods {
		if m == "session/cancel" {
			seenCancel = true
		} else if seenCancel && m == "session/prompt" {
			t.Fatalf("observed session/prompt written after session/cancel: %v", wireMethods)
		}
	}
	mu.Unlock()
}

func TestAgyStaleDefaultModelAllowsTurnOverrideAndRestoresModelDefaultEffort(t *testing.T) {
	// P2-6 & P2-7:
	// - Native default model ("orchestrator") has NO thought_level.
	// - Worker default model is stale ("removed-model"), yet Turn 1 overrides with "gemini-4-neon" (which defaults to high).
	// - Turn 2 overrides effort to "low".
	// - Turn 3 omits effort on "gemini-4-neon" -> must restore "high" (not stick on "low").
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	var (
		mu             sync.Mutex
		observedEffort []string
	)
	a.spawn = func(_ string, _ []string, _ string, _ []string) (workerProcess, error) {
		p := newPipeFakeProc()
		go func() {
			defer p.finish()
			enc := json.NewEncoder(p.outW)
			sc := bufio.NewScanner(p.inR)
			model := "orchestrator"
			effort := ""
			opts := func() any {
				res := []map[string]any{
					{"id": "mode", "currentValue": "auto", "options": []map[string]string{{"value": "default"}, {"value": "auto"}}},
					{"id": "model", "currentValue": model, "options": []map[string]string{{"value": "orchestrator"}, {"value": "gemini-4-neon"}}},
				}
				if model == "gemini-4-neon" {
					res = append(res, map[string]any{
						"id": "thought_level", "currentValue": effort,
						"options": []map[string]string{{"value": "low"}, {"value": "high"}},
					})
				}
				return res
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
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "sid-m", "configOptions": opts()}})
				case "session/set_config_option":
					var cp struct {
						ConfigID string `json:"configId"`
						Value    string `json:"value"`
					}
					_ = json.Unmarshal(msg.Params, &cp)
					if cp.ConfigID == "model" {
						model = cp.Value
						if model == "gemini-4-neon" && effort == "" {
							effort = "high"
						}
					} else if cp.ConfigID == "thought_level" {
						effort = cp.Value
					}
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"configOptions": opts()}})
				case "session/prompt":
					mu.Lock()
					observedEffort = append(observedEffort, effort)
					mu.Unlock()
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]string{"stopReason": "end_turn"}})
				case "session/close":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{}})
				}
			}
		}()
		return p, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Worker has stale default model "removed-model" — OpenThread MUST succeed so per-turn overrides work!
	h, err := a.OpenThread(ctx, ThreadOpenSpec{
		WorkerID:      "w-stale",
		Executable:    "agy",
		WorkspaceRoot: ws,
		AccessMode:    harnesses.AccessWorkspaceWrite,
		Model:         "removed-model",
	})
	if err != nil {
		t.Fatalf("OpenThread should not fail on stale worker default model: %v", err)
	}
	defer a.CloseThread(h)

	runTurn := func(model, effort string) {
		_, done, err := a.StartTurn(ctx, h, TurnStartSpec{Prompt: "hi", Model: model, ReasoningEffort: effort}, nil)
		if err != nil {
			t.Fatalf("StartTurn(%q,%q): %v", model, effort, err)
		}
		if out := <-done; out.State != TurnCompleted {
			t.Fatalf("StartTurn(%q,%q) state=%s err=%s", model, effort, out.State, out.ErrorMessage)
		}
	}
	runTurn("gemini-4-neon", "")
	runTurn("gemini-4-neon", "low")
	runTurn("gemini-4-neon", "")

	mu.Lock()
	got := append([]string(nil), observedEffort...)
	mu.Unlock()
	if !slices.Equal(got, []string{"high", "low", "high"}) {
		t.Fatalf("expected effort sequence [high low high], got %v", got)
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
