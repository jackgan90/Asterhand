package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

const (
	m0AgentMain  = "main"
	m0AgentRoleA = "role_r_0123456789abcdef"
	m0AgentRoleB = "role_r_fedcba9876543210"
	m0AgentRoleC = "role_r_1111222233334444"
)

// TestMultiRolePreflightM0_IdentityCompat verifies M0-7 part 1 directly against
// the locked OpenClaw 2026.10.7 native identity-file parser & merger.
func TestMultiRolePreflightM0_IdentityCompat(t *testing.T) {
	node, entry := resolvePinnedRuntimeForPreflight(t)
	openclawDist := filepath.Join(filepath.Dir(entry), "dist")
	matches, err := filepath.Glob(filepath.Join(openclawDist, "identity-file-*.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	var identityMod string
	for _, candidate := range matches {
		if strings.Contains(filepath.Base(candidate), "runtime") {
			continue
		}
		raw, rerr := os.ReadFile(candidate)
		if rerr == nil && bytes.Contains(raw, []byte("parseIdentityMarkdown")) {
			identityMod = candidate
			break
		}
	}
	if identityMod == "" {
		t.Fatalf("could not locate OpenClaw identity-file module in %s", openclawDist)
	}

	script := `
import assert from 'node:assert/strict';
import {writeFileSync, mkdtempSync, rmSync} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {pathToFileURL} from 'node:url';

const mod = await import(pathToFileURL(process.argv[2]).href);
const loadFromWorkspace = mod.i;
const mergeContent = mod.o;
assert.equal(typeof loadFromWorkspace, 'function', 'loadAgentIdentityFromWorkspace export');
assert.equal(typeof mergeContent, 'function', 'mergeIdentityMarkdownContent export');

const dir = mkdtempSync(path.join(os.tmpdir(), 'oc-id-m0-'));
try {
  const parse = content => {
    const p = path.join(dir, 'IDENTITY.md');
    writeFileSync(p, content, 'utf8');
    return loadFromWorkspace(dir);
  };

  // 1. Two-line template placeholder -> null (uninitialized)
  const twoLineTemplate = "# IDENTITY.md - Who Am I?\n\n- **Name:**\n  _(pick something you like)_\n- **Vibe:** calm\n";
  assert.equal(parse(twoLineTemplate)?.name, undefined);

  // 2. Placeholder values
  assert.equal(parse("- Name: not set yet\n")?.name, undefined);
  assert.equal(parse("- **Name:** *(pick something you like)*\n")?.name, undefined);

  // 3. Standard bulleted formats
  assert.equal(parse("- Name: Alice\n")?.name, "Alice");
  assert.equal(parse("- **Name:** Bob\n")?.name, "Bob");
  assert.equal(parse("- **Name:** 英语老师\n")?.name, "英语老师");

  // 4. Bare Name line IS parsed by OpenClaw native parser!
  assert.equal(parse("Name: Charlie\n")?.name, "Charlie");

  // 5. Fenced code block Name IS parsed by OpenClaw native parser (proves why adapter marks unparseable)
  const codeBlock = "# IDENTITY.md\n- Name: HostName\n\n` + "```" + `markdown\nName: CodeBlockOverride\n` + "```" + `\n";
  assert.equal(parse(codeBlock)?.name, "CodeBlockOverride");

  // 6. Duplicate Name lines: last valid line wins in OpenClaw native parser
  const dup = "- Name: First\n- Name: Second\n";
  assert.equal(parse(dup)?.name, "Second");

  // 7. Leading/trailing emphasis is stripped by OpenClaw native parser
  assert.equal(parse("- Name: _Alice_\n")?.name, "Alice");
  assert.equal(parse("- Name: **Bob**\n")?.name, "Bob");

  // 8. Native mergeIdentityMarkdownContent writes "- Name: <value>" and round-trips
  const merged = mergeContent(twoLineTemplate, {name: "Math Mentor"});
  assert.ok(merged.includes("- Name: Math Mentor"), "merged format: " + merged);
  assert.equal(parse(merged)?.name, "Math Mentor");

  // 9. Merge does NOT strip a bare Name: line below -> proves why round-trip guard is essential
  const withBare = "- Name: Old\nName: BareShadow\n";
  const mergedBare = mergeContent(withBare, {name: "NewHost"});
  assert.equal(parse(mergedBare)?.name, "BareShadow");

  console.log(JSON.stringify({ok: true, mergedHasBulletName: merged.includes("- Name: Math Mentor")}));
} finally {
  rmSync(dir, {recursive: true, force: true});
}
`
	scriptPath := filepath.Join(t.TempDir(), "m0-identity.mjs")
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, scriptPath, identityMod)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("M0-7 identity compat failed: %v\n%s", err, out)
	}
	t.Logf("M0-7 identity compat verified: %s", strings.TrimSpace(string(out)))
}

// TestMultiRolePreflightM0_LegacyMainUpgrade verifies M0-2: an existing v1 main
// agent workspace/state upgraded offline to explicit agents.entries retains full
// history, message reads, and memory recall alongside a newly added role.
func TestMultiRolePreflightM0_LegacyMainUpgrade(t *testing.T) {
	node, entry := requireM0NativeRuntime(t)
	root := t.TempDir()

	var mu sync.Mutex
	var stepIdx int
	var steps []nativeToolStep
	var modelReqs []json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			http.Error(w, "bad", 400)
			return
		}
		mu.Lock()
		idx := stepIdx
		stepIdx++
		modelReqs = append(modelReqs, raw)
		var curStep *nativeToolStep
		if idx < len(steps) {
			s := steps[idx]
			curStep = &s
		}
		mu.Unlock()
		writeMockSSE(w, "chat", curStep, fmt.Sprintf("legacy-reply-%d", idx))
	}))
	defer server.Close()

	// Phase 1: Legacy v1 OpenClaw single-agent config (no agents.entries, no ownership)
	steps = []nativeToolStep{
		{"write_file", map[string]any{"path": "memory/legacy.md", "content": "# Legacy\nFavorite legacy constellation is Lyra.\n"}},
	}
	proc1, files1 := startNativeWorkspaceFixture(t, root, node, entry, server.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	binding := conversation.Binding{Runtime: "openclaw", Generation: strings.Repeat("b", 32), Key: model.ID()}
	if err := proc1.call(ctx, chatCommand{Action: "create", Binding: binding}, &binding); err != nil {
		t.Fatal(err)
	}
	run1 := model.ID()
	if err := files1.AcquireTurnScope(workspace.Scope{Turn: run1, Conversation: binding.Key, Policy: "fixture-policy"}); err != nil {
		t.Fatal(err)
	}
	started := time.Now().UnixMilli()
	if err := proc1.call(ctx, chatCommand{Action: "submit", Binding: binding, Run: run1, Text: "Remember Lyra"}, nil); err != nil {
		t.Fatal(err)
	}
	obs1 := waitNativeTurn(t, ctx, proc1, binding, run1, started)
	assertNativeMessage(t, ctx, proc1, binding, obs1.AssistantMessage, "legacy-reply-1")
	_ = files1.ReleaseTurn(run1, true)
	if err := proc1.close(); err != nil {
		t.Fatal(err)
	}
	_ = files1.RuntimeStopped()

	// Phase 2: Offline upgrade openclaw.json in-place to explicit multi-agent entries
	// while keeping the exact same root/state and root/workspace for `main`.
	roleAWs := filepath.Join(root, "roles", "r_0123456789abcdef", "workspace")
	if err := os.MkdirAll(roleAWs, 0700); err != nil {
		t.Fatal(err)
	}
	cfgRaw, err := os.ReadFile(filepath.Join(root, "openclaw.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatal(err)
	}
	agents := cfg["agents"].(map[string]any)
	defaults := agents["defaults"].(map[string]any)
	defaults["systemAgent"] = map[string]any{"agentId": m0AgentMain}
	agents["ownership"] = "explicit"
	agents["entries"] = map[string]any{
		m0AgentMain: map[string]any{
			"workspace": filepath.Join(root, "workspace"),
			"model":     "fixture/chat",
		},
		m0AgentRoleA: map[string]any{
			"workspace": roleAWs,
			"model":     "fixture/chat",
			"tools":     map[string]any{"deny": []string{"*"}},
		},
	}
	toolsCfg := cfg["tools"].(map[string]any)
	toolsCfg["agentToAgent"] = map[string]any{"enabled": false}
	toolsCfg["sessions"] = map[string]any{"visibility": "self"}
	upgradedBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	// Relaunch using the existing chatbridge + upgraded openclaw.json on same state dir!
	// Open a fresh workspace service on the same root/workspace so the bridge URL matches.
	files2, access2 := reopenFixtureWorkspace(t, root, node)
	// Update endpoint in workspace plugin config
	entries := cfg["plugins"].(map[string]any)["entries"].(map[string]any)
	entries[workspacePlugin].(map[string]any)["config"].(map[string]any)["endpoint"] = access2.URL
	upgradedBytes, _ = json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(filepath.Join(root, "openclaw.json"), upgradedBytes, 0600); err != nil {
		t.Fatal(err)
	}

	port := pickFreePort(t)
	cfg["gateway"].(map[string]any)["port"] = port
	upgradedBytes, _ = json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(filepath.Join(root, "openclaw.json"), upgradedBytes, 0600); err != nil {
		t.Fatal(err)
	}

	token := model.ID()
	cmd := exec.Command(node, filepath.Join(root, "bridge", "main.mjs"))
	cmd.Dir, cmd.Env = root, conversationEnvironment(root, node, "FIXTURE_KEY", "", token, access2.Token)
	logPath := filepath.Join(root, "gateway-upgraded.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logFile.Close() })
	cmd.Stderr = logFile
	proc2, err := launchChatProcess(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer proc2.close()
	if err := proc2.call(ctx, chatCommand{Action: "bootstrap", Entry: entry, Port: port, Token: token, StartupTimeoutMS: 140000}, nil); err != nil {
		t.Fatalf("upgraded gateway bootstrap failed: %v\nlog=%s", err, readFilePrefix(logPath, 4096))
	}

	// Verify old main message & history are intact!
	assertNativeMessage(t, ctx, proc2, binding, obs1.AssistantMessage, "legacy-reply-1")

	// Continue conversation on the SAME legacy main binding and recall memory/legacy.md
	mu.Lock()
	stepIdx = 0
	modelReqs = nil
	steps = []nativeToolStep{
		{"memory_search", map[string]any{"query": "Lyra"}},
	}
	mu.Unlock()
	run2 := model.ID()
	if err := files2.AcquireTurnScope(workspace.Scope{Turn: run2, Conversation: binding.Key, Policy: "fixture-policy"}); err != nil {
		t.Fatal(err)
	}
	started = time.Now().UnixMilli()
	if err := proc2.call(ctx, chatCommand{Action: "submit", Binding: binding, Run: run2, Text: "Recall Lyra"}, nil); err != nil {
		t.Fatal(err)
	}
	obs2 := waitNativeTurn(t, ctx, proc2, binding, run2, started)
	assertNativeMessage(t, ctx, proc2, binding, obs2.AssistantMessage, "legacy-reply-1")
	mu.Lock()
	lastReq := modelReqs[len(modelReqs)-1]
	mu.Unlock()
	if !strings.Contains(string(lastReq), "memory/legacy.md") || !strings.Contains(string(lastReq), "Lyra") {
		t.Fatalf("M0-2 legacy memory recall failed: %s", string(lastReq))
	}
	_ = files2.ReleaseTurn(run2, true)
	t.Logf("M0-2 passed: legacy main history, message read, continuation, and memory_search intact after explicit entries upgrade")
}

// TestMultiRolePreflightM0_MultiAgentGateway exercises M0-1, M0-3, M0-4, M0-5,
// M0-6, M0-7 (live prompt snapshot), and M0-8 against locked OpenClaw 2026.10.7.
func TestMultiRolePreflightM0_MultiAgentGateway(t *testing.T) {
	node, entry := requireM0NativeRuntime(t)
	root := t.TempDir()
	h := newM0Harness(t, root, node, entry)
	defer h.close()

	ctx, cancel := context.WithTimeout(context.Background(), 360*time.Second)
	defer cancel()

	// Seed per-role isolated files BEFORE booting Gateway
	h.writeWorkspaceFile(m0AgentMain, "SOUL.md", "# Soul\nMAIN_SOUL_SECRET_ALPHA\n")
	h.writeWorkspaceFile(m0AgentMain, "IDENTITY.md", "# Identity\n- Name: MainHelper\n")
	h.writeWorkspaceFile(m0AgentMain, "memory/facts.md", "# Main Memory\nMain favorite mineral is MAIN_AZURITE_91.\n")

	h.writeWorkspaceFile(m0AgentRoleA, "SOUL.md", "# Soul\nROLEA_SOUL_SECRET_BETA\n")
	h.writeWorkspaceFile(m0AgentRoleA, "IDENTITY.md", "# Identity\n- Name: EnglishCoach\n")
	h.writeWorkspaceFile(m0AgentRoleA, "memory/facts.md", "# RoleA Memory\nRoleA favorite mineral is ROLEA_BERYL_77.\n")

	h.writeWorkspaceFile(m0AgentRoleB, "SOUL.md", "# Soul\nROLEB_SOUL_SECRET_GAMMA\n")
	h.writeWorkspaceFile(m0AgentRoleB, "IDENTITY.md", "# Identity\n- Name: ChatOnlyRole\n")

	h.writeWorkspaceFile(m0AgentRoleC, "SOUL.md", "# Soul\nROLEC_SOUL_SECRET_DELTA\n")
	h.writeWorkspaceFile(m0AgentRoleC, "IDENTITY.md", "# Identity\n- Name: TempArchivable\n")
	h.writeWorkspaceFile(m0AgentRoleC, "memory/facts.md", "# RoleC Memory\nRoleC favorite mineral is ROLEC_QUARTZ_55.\n")

	h.writePersona(m0AgentMain, "PERSONA_MAIN_V1")
	h.writePersona(m0AgentRoleA, "PERSONA_ROLEA_V1")
	h.writePersona(m0AgentRoleB, "PERSONA_ROLEB_V1")
	h.writePersona(m0AgentRoleC, "PERSONA_ROLEC_V1")

	h.startGateway(ctx, m0GatewayOpts{includeRoleC: true, archiveRoleC: false})

	// -------------------------------------------------------------------------
	// M0-1: explicit ownership + systemAgent + multi-model routing + zero legacy warning
	// -------------------------------------------------------------------------
	t.Run("M0-1_ExplicitConfigAndMultiModel", func(t *testing.T) {
		gwLog := readFilePrefix(h.gatewayLogPath, 256*1024)
		for _, bad := range []string{"agents.list", "legacy default=true", "run openclaw doctor", "deprecated"} {
			if strings.Contains(strings.ToLower(gwLog), strings.ToLower(bad)) {
				t.Fatalf("unexpected legacy/deprecated warning %q in gateway log:\n%s", bad, gwLog)
			}
		}
		convMain := h.createSession(ctx, m0AgentMain)
		convA := h.createSession(ctx, m0AgentRoleA)

		h.setModelHandler(func(req m0ModelReq) m0ModelResp {
			return m0ModelResp{Text: "ok-model:" + req.Model}
		})
		resMain := h.runTurn(ctx, convMain, "ping-main-m01")
		resA := h.runTurn(ctx, convA, "ping-rolea-m01")
		if resMain.State == "error" || resA.State == "error" || resMain.Text == "" || resA.Text == "" {
			t.Fatalf("M0-1 turn failed: main=%+v roleA=%+v\ngatewayLog:\n%s", resMain, resA, readFilePrefix(h.gatewayLogPath, 16384))
		}

		reqMain, okMain := h.tryLastModelReqForPrompt("ping-main-m01")
		if !okMain {
			t.Fatalf("no model req for main (resMain=%+v, totalReqs=%d)\ngatewayLog:\n%s", resMain, h.modelReqCount(), readFilePrefix(h.gatewayLogPath, 16384))
		}
		reqA, okA := h.tryLastModelReqForPrompt("ping-rolea-m01")
		if !okA {
			t.Fatalf("no model req for roleA (resA=%+v, totalReqs=%d)", resA, h.modelReqCount())
		}
		if !strings.Contains(reqMain.Model, "default-model") {
			t.Fatalf("main routed to unexpected model %q (reply=%q)", reqMain.Model, resMain.Text)
		}
		if !strings.Contains(reqA.Model, "specialist-model") {
			t.Fatalf("roleA routed to unexpected model %q (reply=%q)", reqA.Model, resA.Text)
		}
		t.Logf("M0-1 passed: main->%s, roleA->%s, zero legacy warnings", reqMain.Model, reqA.Model)
	})

	// -------------------------------------------------------------------------
	// M0-3: Multi-agent sandbox & workspace routing + memory-core isolation
	// -------------------------------------------------------------------------
	t.Run("M0-3_WorkspaceAndMemoryIsolation", func(t *testing.T) {
		convMain := h.createSession(ctx, m0AgentMain)
		convA := h.createSession(ctx, m0AgentRoleA)

		// First turn: inspect bootstrap prompt isolation + invoke memory_search on each role
		var stepMu sync.Mutex
		called := map[string]bool{}
		h.setModelHandler(func(req m0ModelReq) m0ModelResp {
			stepMu.Lock()
			defer stepMu.Unlock()
			switch {
			case strings.Contains(req.Raw, "search-main-m03") && !called["main"]:
				called["main"] = true
				return m0ModelResp{ToolCall: &m0ToolCall{ID: "mem-main-1", Name: "preflight_memory_search", Args: map[string]any{"query": "AZURITE BERYL"}}}
			case strings.Contains(req.Raw, "search-rolea-m03") && !called["roleA"]:
				called["roleA"] = true
				return m0ModelResp{ToolCall: &m0ToolCall{ID: "mem-rolea-1", Name: "preflight_memory_search", Args: map[string]any{"query": "AZURITE BERYL"}}}
			default:
				return m0ModelResp{Text: "memory-done"}
			}
		})
		h.runTurn(ctx, convMain, "search-main-m03")
		h.runTurn(ctx, convA, "search-rolea-m03")

		mainReqs := h.modelReqsForPrompt("search-main-m03")
		roleAReqs := h.modelReqsForPrompt("search-rolea-m03")
		if len(mainReqs) < 2 || len(roleAReqs) < 2 {
			t.Fatalf("expected 2 model rounds per role, got main=%d roleA=%d", len(mainReqs), len(roleAReqs))
		}
		// Bootstrap SOUL isolation
		if !strings.Contains(mainReqs[0].System, "MAIN_SOUL_SECRET_ALPHA") || strings.Contains(mainReqs[0].System, "ROLEA_SOUL_SECRET_BETA") {
			t.Fatalf("main bootstrap prompt isolation violated:\n%s", mainReqs[0].System)
		}
		if !strings.Contains(roleAReqs[0].System, "ROLEA_SOUL_SECRET_BETA") || strings.Contains(roleAReqs[0].System, "MAIN_SOUL_SECRET_ALPHA") {
			t.Fatalf("roleA bootstrap prompt isolation violated:\n%s", roleAReqs[0].System)
		}
		// Memory search isolation
		mainFinal := mainReqs[len(mainReqs)-1].Raw
		roleAFinal := roleAReqs[len(roleAReqs)-1].Raw
		if !strings.Contains(mainFinal, "MAIN_AZURITE_91") || strings.Contains(mainFinal, "ROLEA_BERYL_77") {
			t.Fatalf("main memory_search leaked or missed: %s", mainFinal)
		}
		if !strings.Contains(roleAFinal, "ROLEA_BERYL_77") || strings.Contains(roleAFinal, "MAIN_AZURITE_91") {
			t.Fatalf("roleA memory_search leaked or missed: %s", roleAFinal)
		}

		// Inspect plugin telemetry for sandbox backend routing
		tel := h.telemetry(ctx)
		if len(tel.SandboxCalls) == 0 {
			t.Fatalf("expected registerSandboxBackend calls in telemetry, got none")
		}
		t.Logf("M0-3 passed: bootstrap SOUL isolated, memory-core isolated (sandboxEvents=%d, firstCtx=%s)", len(tel.SandboxCalls), tel.SandboxCalls[0])
	})

	// -------------------------------------------------------------------------
	// M0-4: Mixed enabled & disabled roles in the same Gateway
	// -------------------------------------------------------------------------
	t.Run("M0-4_MixedToolsEnabledAndDisabled", func(t *testing.T) {
		convMain := h.createSession(ctx, m0AgentMain)
		convB := h.createSession(ctx, m0AgentRoleB)

		h.setModelHandler(func(req m0ModelReq) m0ModelResp {
			return m0ModelResp{Text: "tools-checked"}
		})
		resMain := h.runTurn(ctx, convMain, "check-tools-main-m04")
		resB := h.runTurn(ctx, convB, "check-tools-roleb-m04")
		if resMain.State == "error" || resB.State == "error" {
			t.Fatalf("M0-4 turn error: main=%+v roleB=%+v", resMain, resB)
		}

		reqMain, okMain := h.tryLastModelReqForPrompt("check-tools-main-m04")
		if !okMain {
			t.Fatalf("no model req for main (res=%+v)", resMain)
		}
		reqB, okB := h.tryLastModelReqForPrompt("check-tools-roleb-m04")
		if !okB {
			t.Fatalf("no model req for roleB (res=%+v)", resB)
		}
		if len(reqB.Tools) != 0 {
			t.Fatalf("disabled roleB received non-empty tool list at provider: %v", reqB.Tools)
		}
		wantMainTools := []string{"preflight_echo", "preflight_memory_search"}
		gotMain := slices.Clone(reqMain.Tools)
		sort.Strings(gotMain)
		if !slices.Equal(gotMain, wantMainTools) {
			t.Fatalf("enabled main received unexpected provider tool list: got=%v want=%v", gotMain, wantMainTools)
		}
		// Verify disabled roleB STILL gets its own workspace bootstrap and stays isolated from main
		if !strings.Contains(reqB.System, "ROLEB_SOUL_SECRET_GAMMA") || strings.Contains(reqB.System, "MAIN_SOUL_SECRET_ALPHA") {
			t.Fatalf("roleB system prompt bootstrap check failed:\n%s", reqB.System)
		}
		t.Logf("M0-4 passed: roleB provider tools=%v (0 tools), main provider tools=%v", reqB.Tools, gotMain)
	})

	// -------------------------------------------------------------------------
	// M0-5: Tool execution identity via OpenClawPluginToolFactory (same tool name,
	// identical native tool_call_id, out-of-order completion, isolated cancellation)
	// -------------------------------------------------------------------------
	t.Run("M0-5_ConcurrentIdenticalToolCallIDAndCancel", func(t *testing.T) {
		convMain := h.createSession(ctx, m0AgentMain)
		convA := h.createSession(ctx, m0AgentRoleA)

		// Scenario 1: Identical tool_call_id "same-call-id-001" + out-of-order completion
		// main enters first and blocks until roleA enters AND completes!
		roleADone := make(chan struct{})
		mainEntered := make(chan struct{})
		var mainOnce, roleAOnce sync.Once
		h.setToolExecHandler(func(r m0ToolExecReq) (map[string]any, int) {
			if r.Tag == "ooo-main" {
				mainOnce.Do(func() { close(mainEntered) })
				select {
				case <-roleADone:
				case <-time.After(30 * time.Second):
					return map[string]any{"error": "timeout waiting for roleA"}, 500
				}
			}
			out := map[string]any{
				"agentId":      r.FactoryAgentID,
				"sessionKey":   r.FactorySessionKey,
				"workspaceDir": r.FactoryWorkspaceDir,
				"toolCallId":   r.ToolCallID,
				"tag":          r.Tag,
			}
			if r.Tag == "ooo-roleA" {
				defer roleAOnce.Do(func() { close(roleADone) })
			}
			return out, 200
		})

		var stepMu sync.Mutex
		dispatched := map[string]bool{}
		h.setModelHandler(func(req m0ModelReq) m0ModelResp {
			stepMu.Lock()
			defer stepMu.Unlock()
			switch {
			case strings.Contains(req.Raw, "m05-ooo-main") && !dispatched["main"]:
				dispatched["main"] = true
				return m0ModelResp{ToolCall: &m0ToolCall{ID: "same-call-id-001", Name: "preflight_echo", Args: map[string]any{"tag": "ooo-main"}}}
			case strings.Contains(req.Raw, "m05-ooo-roleA") && !dispatched["roleA"]:
				dispatched["roleA"] = true
				return m0ModelResp{ToolCall: &m0ToolCall{ID: "same-call-id-001", Name: "preflight_echo", Args: map[string]any{"tag": "ooo-roleA"}}}
			default:
				return m0ModelResp{Text: "ooo-complete"}
			}
		})

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			h.runTurn(ctx, convMain, "m05-ooo-main")
		}()
		// Ensure main enters tool execution first, then start roleA to guarantee overlap & out-of-order finish
		go func() {
			defer wg.Done()
			select {
			case <-mainEntered:
			case <-time.After(25 * time.Second):
			}
			h.runTurn(ctx, convA, "m05-ooo-roleA")
		}()
		wg.Wait()

		mainFinal := h.lastModelReqForPrompt("m05-ooo-main").Raw
		roleAFinal := h.lastModelReqForPrompt("m05-ooo-roleA").Raw
		mainToolPayload := extractM0ToolContent(t, mainFinal)
		roleAToolPayload := extractM0ToolContent(t, roleAFinal)
		if mainToolPayload["agentId"] != m0AgentMain || mainToolPayload["tag"] != "ooo-main" || mainToolPayload["toolCallId"] != "same-call-id-001" {
			t.Fatalf("main M0-5 tool identity mismatch: %+v", mainToolPayload)
		}
		if roleAToolPayload["agentId"] != m0AgentRoleA || roleAToolPayload["tag"] != "ooo-roleA" || roleAToolPayload["toolCallId"] != "same-call-id-001" {
			t.Fatalf("roleA M0-5 tool identity mismatch: %+v", roleAToolPayload)
		}

		// Scenario 2: Identical tool_call_id "same-cancel-99", abort roleA mid-tool while main succeeds!
		cancelRoleAEntered := make(chan struct{})
		cancelMainRelease := make(chan struct{})
		var cOnce sync.Once
		h.setToolExecHandler(func(r m0ToolExecReq) (map[string]any, int) {
			if r.Tag == "cancel-roleA" {
				cOnce.Do(func() { close(cancelRoleAEntered) })
				// Block until HTTP request context is aborted by OpenClaw tool abort signal
				<-r.ReqCtx.Done()
				return map[string]any{"aborted": true}, 499
			}
			<-cancelMainRelease
			return map[string]any{"agentId": r.FactoryAgentID, "tag": r.Tag, "ok": true}, 200
		})
		stepMu.Lock()
		dispatched = map[string]bool{}
		stepMu.Unlock()
		h.setModelHandler(func(req m0ModelReq) m0ModelResp {
			stepMu.Lock()
			defer stepMu.Unlock()
			switch {
			case strings.Contains(req.Raw, "m05-cancel-main") && !dispatched["cmain"]:
				dispatched["cmain"] = true
				return m0ModelResp{ToolCall: &m0ToolCall{ID: "same-cancel-99", Name: "preflight_echo", Args: map[string]any{"tag": "cancel-main"}}}
			case strings.Contains(req.Raw, "m05-cancel-roleA") && !dispatched["croleA"]:
				dispatched["croleA"] = true
				return m0ModelResp{ToolCall: &m0ToolCall{ID: "same-cancel-99", Name: "preflight_echo", Args: map[string]any{"tag": "cancel-roleA"}}}
			default:
				return m0ModelResp{Text: "cancel-main-finished"}
			}
		})

		runMainCancel := model.ID()
		runRoleACancel := model.ID()
		var wg2 sync.WaitGroup
		wg2.Add(2)
		var mainCancelRes m0TurnResult
		go func() {
			defer wg2.Done()
			mainCancelRes = h.runTurnWithRunID(ctx, convMain, runMainCancel, "m05-cancel-main")
		}()
		go func() {
			defer wg2.Done()
			_ = h.sendTurnAsync(ctx, convA, runRoleACancel, "m05-cancel-roleA")
		}()
		select {
		case <-cancelRoleAEntered:
		case <-time.After(25 * time.Second):
			t.Fatal("timed out waiting for roleA tool call to enter")
		}
		h.abortTurn(ctx, convA, runRoleACancel)
		close(cancelMainRelease)
		wg2.Wait()
		if !strings.Contains(mainCancelRes.Text, "cancel-main-finished") {
			t.Fatalf("main turn did not finish cleanly after sibling roleA cancel: %+v", mainCancelRes)
		}
		// Wait briefly for roleA abort to settle in history
		h.waitTurnSettled(ctx, convA, runRoleACancel)
		t.Logf("M0-5 passed: OpenClawPluginToolFactory binds per-role agentId/sessionKey/workspaceDir cleanly under identical tool_call_id, out-of-order completion, and sibling cancellation")
	})

	// -------------------------------------------------------------------------
	// M0-6: 4-role concurrency + 1 long turn vs 18 short turns + crash recovery
	// -------------------------------------------------------------------------
	var convCForM08 m0Session
	var msgCForM08 string
	t.Run("M0-6_ConcurrencyLongShortAndCrashRecovery", func(t *testing.T) {
		convMain := h.createSession(ctx, m0AgentMain)
		convA := h.createSession(ctx, m0AgentRoleA)
		convB := h.createSession(ctx, m0AgentRoleB)
		convC := h.createSession(ctx, m0AgentRoleC)
		convCForM08 = convC

		// Part A: 4 roles concurrently
		h.setModelHandler(func(req m0ModelReq) m0ModelResp {
			for _, tag := range []string{"conc-main", "conc-roleA", "conc-roleB", "conc-roleC"} {
				if strings.Contains(req.Raw, tag) {
					return m0ModelResp{Text: "reply:" + tag}
				}
			}
			return m0ModelResp{Text: "reply:other"}
		})
		type concJob struct {
			sess m0Session
			tag  string
			res  m0TurnResult
		}
		jobs := []*concJob{
			{sess: convMain, tag: "conc-main"},
			{sess: convA, tag: "conc-roleA"},
			{sess: convB, tag: "conc-roleB"},
			{sess: convC, tag: "conc-roleC"},
		}
		var wg sync.WaitGroup
		for _, j := range jobs {
			wg.Add(1)
			go func(job *concJob) {
				defer wg.Done()
				job.res = h.runTurn(ctx, job.sess, job.tag)
			}(j)
		}
		wg.Wait()
		for _, j := range jobs {
			if j.res.Text != "reply:"+j.tag {
				t.Fatalf("4-role concurrency mismatch for %s: got %q", j.tag, j.res.Text)
			}
		}
		msgCForM08 = jobs[3].res.MessageID

		// Part B: 1 long active turn on main + 18 short turns across roleA/roleC
		longEntered := make(chan struct{})
		longRelease := make(chan struct{})
		var lOnce sync.Once
		h.setModelHandler(func(req m0ModelReq) m0ModelResp {
			if strings.Contains(req.Raw, "long-turn-main") {
				lOnce.Do(func() { close(longEntered) })
				<-longRelease
				return m0ModelResp{Text: "long-turn-completed"}
			}
			return m0ModelResp{Text: "short-turn-ok"}
		})
		longRun := model.ID()
		var longRes m0TurnResult
		var longWg sync.WaitGroup
		longWg.Add(1)
		go func() {
			defer longWg.Done()
			longRes = h.runTurnWithRunID(ctx, convMain, longRun, "long-turn-main")
		}()
		select {
		case <-longEntered:
		case <-time.After(20 * time.Second):
			t.Fatal("long turn did not reach provider")
		}
		for i := 0; i < 18; i++ {
			target := convA
			if i%2 == 1 {
				target = convC
			}
			r := h.runTurn(ctx, target, fmt.Sprintf("short-%02d", i))
			if r.Text != "short-turn-ok" {
				t.Fatalf("short turn %d failed: %+v", i, r)
			}
		}
		// Check plugin active-observation map STILL retains longRun (not evicted by 18 short turns!)
		telBeforeRelease := h.telemetry(ctx)
		if !slices.Contains(telBeforeRelease.ActiveRuns, longRun) {
			t.Fatalf("active long turn %s was evicted after 18 short turns! activeRuns=%v", longRun, telBeforeRelease.ActiveRuns)
		}
		close(longRelease)
		longWg.Wait()
		if longRes.Text != "long-turn-completed" {
			t.Fatalf("long turn failed after 18 short turns: %+v", longRes)
		}

		// Part C: Abrupt Gateway crash & clean recovery on same state dir
		h.killGatewayAbruptly()
		h.startGateway(ctx, m0GatewayOpts{includeRoleC: true, archiveRoleC: false})
		gotMsg := h.readMessage(ctx, convMain, longRes.MessageID)
		if !strings.Contains(gotMsg, "long-turn-completed") {
			t.Fatalf("post-crash recovery lost main message: %q", gotMsg)
		}
		t.Logf("M0-6 passed: 4-role concurrency ok, long turn survived 18 short turns without eviction, crash recovery ok")
	})

	// -------------------------------------------------------------------------
	// M0-7 (Part 2): Per-turn fixed prompt snapshot & hot persona update
	// -------------------------------------------------------------------------
	t.Run("M0-7_LivePromptSnapshotAndHotPersona", func(t *testing.T) {
		convA := h.createSession(ctx, m0AgentRoleA)
		h.writePersona(m0AgentRoleA, "HOT_PERSONA_VERSION_ONE")

		h.setToolExecHandler(func(r m0ToolExecReq) (map[string]any, int) {
			// Mutate persona file on disk MID-TURN during tool execution!
			h.writePersona(m0AgentRoleA, "HOT_PERSONA_VERSION_TWO")
			return map[string]any{"mutated": true}, 200
		})
		var stepMu sync.Mutex
		didTool := false
		h.setModelHandler(func(req m0ModelReq) m0ModelResp {
			stepMu.Lock()
			defer stepMu.Unlock()
			if strings.Contains(req.Raw, "m07-turn-1") && !didTool {
				didTool = true
				return m0ModelResp{ToolCall: &m0ToolCall{ID: "m07-call-1", Name: "preflight_echo", Args: map[string]any{"tag": "m07-midturn"}}}
			}
			return m0ModelResp{Text: "m07-reply"}
		})

		h.runTurn(ctx, convA, "m07-turn-1")
		turn1Reqs := h.modelReqsForPrompt("m07-turn-1")
		if len(turn1Reqs) != 2 {
			t.Fatalf("expected 2 LLM requests in m07-turn-1, got %d", len(turn1Reqs))
		}
		for i, req := range turn1Reqs {
			if !strings.Contains(req.System, "HOT_PERSONA_VERSION_ONE") || strings.Contains(req.System, "HOT_PERSONA_VERSION_TWO") {
				t.Fatalf("turn 1 round %d prompt drifted mid-turn:\n%s", i, req.System)
			}
		}

		// Turn 2 WITHOUT restarting Gateway: must pick up HOT_PERSONA_VERSION_TWO!
		h.runTurn(ctx, convA, "m07-turn-2")
		turn2Req := h.lastModelReqForPrompt("m07-turn-2")
		if !strings.Contains(turn2Req.System, "HOT_PERSONA_VERSION_TWO") {
			t.Fatalf("turn 2 did not pick up hot persona update without Gateway restart:\n%s", turn2Req.System)
		}
		tel := h.telemetry(ctx)
		t.Logf("M0-7 live passed: turn 1 locked V1 across tool loop, turn 2 hot-loaded V2 without restart (before_prompt_build calls=%d)", tel.PromptBuildCount)
	})

	// -------------------------------------------------------------------------
	// M0-8: Archived read-only access + exact OPENCLAW_STATE_DIR inventory & clean delete
	// -------------------------------------------------------------------------
	t.Run("M0-8_ArchiveReadOnlyAndNativeDelete", func(t *testing.T) {
		// Ensure roleC also has a memory index populated on disk before inventory
		h.setModelHandler(func(req m0ModelReq) m0ModelResp {
			if strings.Contains(req.Raw, "m08-mem-rolec") && !strings.Contains(req.Raw, "ROLEC_QUARTZ_55") {
				return m0ModelResp{ToolCall: &m0ToolCall{ID: "m08-mem-c", Name: "preflight_memory_search", Args: map[string]any{"query": "QUARTZ"}}}
			}
			return m0ModelResp{Text: "rolec-memory-indexed"}
		})
		resC := h.runTurn(ctx, convCForM08, "m08-mem-rolec")
		if msgCForM08 == "" {
			msgCForM08 = resC.MessageID
		}

		// Step 1: Archive roleC (kept in agents.entries with tools.deny=["*"]) -> verify read-only history & full message!
		wantArchivedText := "reply:conc-roleC"
		if msgCForM08 == resC.MessageID {
			wantArchivedText = "rolec-memory-indexed"
		}
		h.stopGateway()
		h.startGateway(ctx, m0GatewayOpts{includeRoleC: true, archiveRoleC: true})
		gotArchived := h.readMessage(ctx, convCForM08, msgCForM08)
		if !strings.Contains(gotArchived, wantArchivedText) {
			t.Fatalf("archived roleC message unreadable: got=%q want=%q", gotArchived, wantArchivedText)
		}

		// Step 2: Discovery check — what happens if roleC is omitted from agents.entries while files remain?
		h.stopGateway()
		h.startGateway(ctx, m0GatewayOpts{includeRoleC: false, archiveRoleC: false})
		omittedReadable := h.tryReadMessage(ctx, convCForM08, msgCForM08)
		t.Logf("M0-8 discovery: reading roleC history when omitted from agents.entries -> readable=%v", omittedReadable)

		// Step 3: Full on-disk inventory of OPENCLAW_STATE_DIR before deleting roleC
		h.stopGateway()
		stateDir := filepath.Join(root, "state")
		beforeFiles := listRelTree(t, stateDir)
		var roleCPaths []string
		for _, p := range beforeFiles {
			if strings.Contains(strings.ToLower(p), strings.ToLower(m0AgentRoleC)) {
				roleCPaths = append(roleCPaths, p)
			}
		}
		t.Logf("M0-8 OPENCLAW_STATE_DIR total files=%d, roleC-matched paths (%d):\n%s", len(beforeFiles), len(roleCPaths), strings.Join(roleCPaths, "\n"))
		t.Logf("M0-8 OPENCLAW_STATE_DIR top-level & agent dirs:\n%s", strings.Join(summarizeStateTree(beforeFiles), "\n"))
		if len(roleCPaths) == 0 {
			t.Fatalf("expected roleC native files under OPENCLAW_STATE_DIR, found none")
		}

		// Step 4: Deterministic native deletion of roleC (agents/<agentId> + defensive memory/<agentId>.sqlite* + workspace)
		for _, candidate := range []string{
			filepath.Join(stateDir, "agents", m0AgentRoleC),
			filepath.Join(stateDir, "memory", m0AgentRoleC+".sqlite"),
			filepath.Join(stateDir, "memory", m0AgentRoleC+".sqlite-wal"),
			filepath.Join(stateDir, "memory", m0AgentRoleC+".sqlite-shm"),
			h.workspaceDir(m0AgentRoleC),
		} {
			if err := removeAllWithRetry(candidate, 5*time.Second); err != nil {
				t.Fatalf("remove %s: %v", candidate, err)
			}
		}
		afterFiles := listRelTree(t, stateDir)
		var residual []string
		for _, p := range afterFiles {
			if strings.Contains(strings.ToLower(p), strings.ToLower(m0AgentRoleC)) {
				residual = append(residual, p)
			}
		}
		if len(residual) != 0 {
			t.Fatalf("M0-8 residual roleC files left in OPENCLAW_STATE_DIR after cleanup: %v", residual)
		}

		// Step 5: Restart Gateway without roleC and confirm main & roleA are 100% healthy!
		h.startGateway(ctx, m0GatewayOpts{includeRoleC: false, archiveRoleC: false})
		convMain2 := h.createSession(ctx, m0AgentMain)
		convA2 := h.createSession(ctx, m0AgentRoleA)
		var onceM, onceA bool
		h.setModelHandler(func(req m0ModelReq) m0ModelResp {
			if strings.Contains(req.Raw, "post-delete-main") && !onceM {
				onceM = true
				return m0ModelResp{ToolCall: &m0ToolCall{ID: "pd-m", Name: "preflight_memory_search", Args: map[string]any{"query": "AZURITE"}}}
			}
			if strings.Contains(req.Raw, "post-delete-roleA") && !onceA {
				onceA = true
				return m0ModelResp{ToolCall: &m0ToolCall{ID: "pd-a", Name: "preflight_memory_search", Args: map[string]any{"query": "BERYL"}}}
			}
			return m0ModelResp{Text: "post-delete-ok"}
		})
		h.runTurn(ctx, convMain2, "post-delete-main")
		h.runTurn(ctx, convA2, "post-delete-roleA")
		if !strings.Contains(h.lastModelReqForPrompt("post-delete-main").Raw, "MAIN_AZURITE_91") {
			t.Fatalf("main memory broken after roleC deletion")
		}
		if !strings.Contains(h.lastModelReqForPrompt("post-delete-roleA").Raw, "ROLEA_BERYL_77") {
			t.Fatalf("roleA memory broken after roleC deletion")
		}
		t.Logf("M0-8 passed: archived read-only ok, exact native layout inventoried, zero residual files after delete, main & roleA healthy")
	})
}
