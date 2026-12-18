package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// ============================================================================
// M0 Preflight Harness (self-contained, zero production code changes)
// ============================================================================

type m0ToolCall struct {
	ID   string
	Name string
	Args map[string]any
}

type m0ModelReq struct {
	Model  string
	Tools  []string
	System string
	Raw    string
}

type m0ModelResp struct {
	Text     string
	ToolCall *m0ToolCall
}

type m0ToolExecReq struct {
	FactoryAgentID      string `json:"factoryAgentId"`
	FactorySessionKey   string `json:"factorySessionKey"`
	FactoryWorkspaceDir string `json:"factoryWorkspaceDir"`
	ToolCallID          string `json:"toolCallId"`
	Tag                 string `json:"tag"`
	ReqCtx              context.Context
}

type m0Session struct {
	AgentID   string
	Key       string
	SessionID string
	Lifecycle string
}

type m0TurnResult struct {
	RunID     string
	MessageID string
	Text      string
	State     string
	Error     string
}

type m0Telemetry struct {
	SandboxCalls     []string `json:"sandboxCalls"`
	ActiveRuns       []string `json:"activeRuns"`
	PromptBuildCount int      `json:"promptBuildCount"`
}

type m0GatewayOpts struct {
	includeRoleC bool
	archiveRoleC bool
}

type m0Harness struct {
	t              *testing.T
	root           string
	node           string
	entry          string
	gatewayLogPath string
	server         *httptest.Server
	proc           *chatProcess

	mu           sync.Mutex
	modelHandler func(m0ModelReq) m0ModelResp
	toolHandler  func(m0ToolExecReq) (map[string]any, int)
	modelReqs    []m0ModelReq
}

func requireM0NativeRuntime(t *testing.T) (string, string) {
	t.Helper()
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("requires explicit ASTERHAND_CHAT_RUNTIME=1 with pinned OpenClaw runtime")
	}
	return resolvePinnedRuntimeForPreflight(t)
}

func newM0Harness(t *testing.T, root, node, entry string) *m0Harness {
	t.Helper()
	h := &m0Harness{t: t, root: root, node: node, entry: entry}
	for _, sub := range []string{"state", "bridge", "plugin", "personas", "userprofile", "appdata", "localappdata", "temp", "sandboxes"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, aid := range []string{m0AgentMain, m0AgentRoleA, m0AgentRoleB, m0AgentRoleC} {
		if err := os.MkdirAll(filepath.Join(h.workspaceDir(aid), "memory"), 0700); err != nil {
			t.Fatal(err)
		}
	}

	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tool-exec" {
			var req m0ToolExecReq
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad tool req", 400)
				return
			}
			req.ReqCtx = r.Context()
			h.mu.Lock()
			fn := h.toolHandler
			h.mu.Unlock()
			resp := map[string]any{"ok": true, "agentId": req.FactoryAgentID, "tag": req.Tag}
			code := 200
			if fn != nil {
				resp, code = fn(req)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		rawBytes, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read err", 400)
			return
		}
		var parsed struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.Unmarshal(rawBytes, &parsed)
		var sysParts []string
		for _, m := range parsed.Messages {
			if m.Role == "system" || m.Role == "developer" {
				if s, ok := m.Content.(string); ok {
					sysParts = append(sysParts, s)
				} else {
					b, _ := json.Marshal(m.Content)
					sysParts = append(sysParts, string(b))
				}
			}
		}
		var toolNames []string
		for _, tool := range parsed.Tools {
			toolNames = append(toolNames, tool.Function.Name)
		}
		mreq := m0ModelReq{
			Model:  parsed.Model,
			Tools:  toolNames,
			System: strings.Join(sysParts, "\n"),
			Raw:    string(rawBytes),
		}
		h.mu.Lock()
		h.modelReqs = append(h.modelReqs, mreq)
		fn := h.modelHandler
		h.mu.Unlock()
		resp := m0ModelResp{Text: "default-ok"}
		if fn != nil {
			resp = fn(mreq)
		}
		var step *nativeToolStep
		if resp.ToolCall != nil {
			step = &nativeToolStep{Name: resp.ToolCall.Name, Params: resp.ToolCall.Args}
			writeMockSSEWithID(w, parsed.Model, step, resp.ToolCall.ID, resp.Text)
			return
		}
		writeMockSSE(w, parsed.Model, nil, resp.Text)
	}))

	// Install gateway.mjs from chatbridge + preflight driver & preflight plugin
	gwData, err := chatBridgeFiles.ReadFile("chatbridge/gateway.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bridge", "gateway.mjs"), gwData, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bridge", "driver.mjs"), []byte(m0BridgeDriverJS), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "plugin", "openclaw.plugin.json"), []byte(m0PluginManifestJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "plugin", "package.json"), []byte(m0PluginPackageJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "plugin", "index.mjs"), []byte(m0PluginIndexJS), 0600); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *m0Harness) workspaceDir(agentID string) string {
	return filepath.Join(h.root, "ws-"+agentID)
}

func (h *m0Harness) writeWorkspaceFile(agentID, rel, content string) {
	h.t.Helper()
	full := filepath.Join(h.workspaceDir(agentID), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *m0Harness) writePersona(agentID, text string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.root, "personas", agentID+".txt"), []byte(text), 0600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *m0Harness) setModelHandler(fn func(m0ModelReq) m0ModelResp) {
	h.mu.Lock()
	h.modelHandler = fn
	h.mu.Unlock()
}

func (h *m0Harness) setToolExecHandler(fn func(m0ToolExecReq) (map[string]any, int)) {
	h.mu.Lock()
	h.toolHandler = fn
	h.mu.Unlock()
}

func (h *m0Harness) modelReqsForPrompt(needle string) []m0ModelReq {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []m0ModelReq
	for _, r := range h.modelReqs {
		if strings.Contains(r.Raw, needle) {
			out = append(out, r)
		}
	}
	return out
}

func (h *m0Harness) tryLastModelReqForPrompt(needle string) (m0ModelReq, bool) {
	list := h.modelReqsForPrompt(needle)
	if len(list) == 0 {
		return m0ModelReq{}, false
	}
	return list[len(list)-1], true
}

func (h *m0Harness) modelReqCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.modelReqs)
}

func (h *m0Harness) lastModelReqForPrompt(needle string) m0ModelReq {
	h.t.Helper()
	list := h.modelReqsForPrompt(needle)
	if len(list) == 0 {
		h.t.Fatalf("no model request recorded containing %q (totalReqs=%d)", needle, h.modelReqCount())
	}
	return list[len(list)-1]
}

func (h *m0Harness) startGateway(ctx context.Context, opts m0GatewayOpts) {
	h.t.Helper()
	port := pickFreePort(h.t)
	token := model.ID()

	pluginTools := []string{"preflight_echo", "preflight_memory_search"}
	enabledToolsCfg := map[string]any{
		"allow":   pluginTools,
		"sandbox": map[string]any{"tools": map[string]any{"allow": pluginTools}},
	}
	disabledToolsCfg := map[string]any{
		"deny": []string{"*"},
	}
	_ = disabledToolsCfg

	entries := map[string]any{
		m0AgentMain: map[string]any{
			"workspace": h.workspaceDir(m0AgentMain),
			"model":     "fixture/default-model",
			"sandbox": map[string]any{
				"mode": "all", "backend": "asterhand-files", "scope": "agent", "workspaceAccess": "rw",
				"docker": map[string]any{"workdir": h.workspaceDir(m0AgentMain)},
			},
			"tools": enabledToolsCfg,
		},
		m0AgentRoleA: map[string]any{
			"workspace": h.workspaceDir(m0AgentRoleA),
			"model":     "fixture/specialist-model",
			"sandbox": map[string]any{
				"mode": "all", "backend": "asterhand-files", "scope": "agent", "workspaceAccess": "rw",
				"docker": map[string]any{"workdir": h.workspaceDir(m0AgentRoleA)},
			},
			"tools": enabledToolsCfg,
		},
		m0AgentRoleB: map[string]any{
			"workspace": h.workspaceDir(m0AgentRoleB),
			"model":     "fixture/default-model",
			"sandbox":   map[string]any{"mode": "off"},
			"tools":     map[string]any{"deny": []string{"*"}},
		},
	}
	pluginRoles := map[string]any{
		m0AgentMain:  map[string]any{"workspace": h.workspaceDir(m0AgentMain), "toolsEnabled": true, "personaPath": filepath.Join(h.root, "personas", m0AgentMain+".txt")},
		m0AgentRoleA: map[string]any{"workspace": h.workspaceDir(m0AgentRoleA), "toolsEnabled": true, "personaPath": filepath.Join(h.root, "personas", m0AgentRoleA+".txt")},
		m0AgentRoleB: map[string]any{"workspace": h.workspaceDir(m0AgentRoleB), "toolsEnabled": false, "personaPath": filepath.Join(h.root, "personas", m0AgentRoleB+".txt")},
	}
	if opts.includeRoleC {
		entryC := map[string]any{
			"workspace": h.workspaceDir(m0AgentRoleC),
			"model":     "fixture/default-model",
		}
		if opts.archiveRoleC {
			entryC["sandbox"] = map[string]any{"mode": "off"}
			entryC["tools"] = map[string]any{"deny": []string{"*"}}
		} else {
			entryC["sandbox"] = map[string]any{
				"mode": "all", "backend": "asterhand-files", "scope": "agent", "workspaceAccess": "rw",
				"docker": map[string]any{"workdir": h.workspaceDir(m0AgentRoleC)},
			}
			entryC["tools"] = enabledToolsCfg
		}
		entries[m0AgentRoleC] = entryC
		pluginRoles[m0AgentRoleC] = map[string]any{
			"workspace":    h.workspaceDir(m0AgentRoleC),
			"toolsEnabled": !opts.archiveRoleC,
			"archived":     opts.archiveRoleC,
			"personaPath":  filepath.Join(h.root, "personas", m0AgentRoleC+".txt"),
		}
	}

	cfg := map[string]any{
		"gateway": map[string]any{
			"mode": "local", "bind": "loopback", "port": port,
			"auth":      map[string]any{"mode": "token", "token": "${OPENCLAW_GATEWAY_TOKEN}"},
			"controlUi": map[string]any{"enabled": false},
		},
		"agents": map[string]any{
			"ownership": "explicit",
			"defaults": map[string]any{
				"model":         "fixture/default-model",
				"systemAgent":   map[string]any{"agentId": m0AgentMain},
				"workspace":     h.workspaceDir(m0AgentMain),
				"skipBootstrap": true,
				"heartbeat":     map[string]any{"every": "0m"},
				"compaction":    map[string]any{"memoryFlush": map[string]any{"enabled": false}},
				"sandbox": map[string]any{
					"mode": "all", "backend": "asterhand-files", "scope": "agent", "workspaceAccess": "rw",
					"workspaceRoot": filepath.Join(h.root, "sandboxes"),
					"browser":       map[string]any{"enabled": false},
					"prune":         map[string]any{"idleHours": 0, "maxAgeDays": 0},
				},
				"models": map[string]any{
					"fixture/default-model":    map[string]any{"agentRuntime": map[string]any{"id": "openclaw"}},
					"fixture/specialist-model": map[string]any{"agentRuntime": map[string]any{"id": "openclaw"}},
				},
			},
			"entries": entries,
		},
		"tools": map[string]any{
			"web":          map[string]any{"search": map[string]any{"enabled": false}, "fetch": map[string]any{"enabled": false}},
			"deny":         []string{"exec", "process", "code_execution", "skills_read", "memory-core", "pdf", "view_image"},
			"agentToAgent": map[string]any{"enabled": false},
			"sessions":     map[string]any{"visibility": "self"},
			"updatePlan":   false,
			"codeMode":     map[string]any{"enabled": false},
			"toolSearch":   false,
		},
		"plugins": map[string]any{
			"slots": map[string]any{"memory": "memory-core"},
			"allow": []string{"preflight-multi-role", "memory-core"},
			"load":  map[string]any{"paths": []string{filepath.Join(h.root, "plugin")}},
			"entries": map[string]any{
				"preflight-multi-role": map[string]any{
					"enabled": true,
					"hooks":   map[string]any{"allowConversationAccess": true, "allowPromptInjection": true},
					"config": map[string]any{
						"callbackUrl": h.server.URL + "/tool-exec",
						"roles":       pluginRoles,
					},
				},
				"memory-core": map[string]any{"enabled": true, "config": map[string]any{"dreaming": map[string]any{"enabled": false}}},
			},
		},
		"memory": map[string]any{
			"search": map[string]any{
				"provider": "none", "sources": []string{"memory"},
				"rememberAcrossConversations": false, "extraPaths": []string{},
				"experimental": map[string]any{"sessionMemory": false},
				"multimodal":   map[string]any{"enabled": false},
				"store":        map[string]any{"vector": map[string]any{"enabled": false}},
			},
		},
		"models": map[string]any{
			"providers": map[string]any{
				"fixture": map[string]any{
					"baseUrl": h.server.URL + "/v1",
					"api":     "openai-completions",
					"apiKey":  "fixture",
					"models": []any{
						map[string]any{"id": "default-model", "name": "Default", "contextWindow": 128000, "maxTokens": 8000, "input": []string{"text"}},
						map[string]any{"id": "specialist-model", "name": "Specialist", "contextWindow": 128000, "maxTokens": 8000, "input": []string{"text", "image"}},
					},
				},
			},
		},
		"commands":  map[string]any{"native": false, "nativeSkills": false, "text": false, "bash": false, "config": false, "debug": false, "restart": false, "allowFrom": map[string]any{"*": []string{}}},
		"session":   map[string]any{"maintenance": map[string]any{"mode": "warn"}, "reset": map[string]any{"mode": "none"}},
		"cron":      map[string]any{"enabled": false},
		"browser":   map[string]any{"enabled": false},
		"discovery": map[string]any{"mdns": map[string]any{"mode": "off"}},
		"update":    map[string]any{"checkOnStart": false},
	}

	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.root, "openclaw.json"), raw, 0600); err != nil {
		h.t.Fatal(err)
	}
	h.gatewayLogPath = filepath.Join(h.root, fmt.Sprintf("gateway-%d.log", port))
	logFile, err := os.Create(h.gatewayLogPath)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { logFile.Close() })

	cmd := exec.Command(h.node, filepath.Join(h.root, "bridge", "driver.mjs"))
	cmd.Dir = h.root
	cmd.Env = conversationEnvironment(h.root, h.node, "FIXTURE_KEY", "", token)
	cmd.Stderr = logFile
	proc, err := launchChatProcess(cmd)
	if err != nil {
		h.t.Fatal(err)
	}
	h.proc = proc
	if err := proc.call(ctx, chatCommand{
		Action: "bootstrap", Entry: h.entry, Port: port, Token: token, StartupTimeoutMS: 140000,
	}, nil); err != nil {
		_ = proc.close()
		h.t.Fatalf("M0 gateway bootstrap failed: %v\nlog:\n%s", err, readFilePrefix(h.gatewayLogPath, 8192))
	}
}

func (h *m0Harness) stopGateway() {
	if h.proc != nil {
		_ = h.proc.close()
		h.proc = nil
	}
}

func (h *m0Harness) killGatewayAbruptly() {
	if h.proc != nil {
		h.proc.stop()
		<-h.proc.exited
		h.proc = nil
	}
}

func (h *m0Harness) close() {
	h.stopGateway()
	if h.server != nil {
		h.server.Close()
	}
}

func (h *m0Harness) createSession(ctx context.Context, agentID string) m0Session {
	h.t.Helper()
	key := fmt.Sprintf("agent:%s:asterhand:%s", agentID, model.ID())
	var out struct {
		SessionID string `json:"sessionId"`
		Lifecycle string `json:"lifecycle"`
	}
	if err := h.proc.call(ctx, chatCommand{Action: "create", Binding: conversation.Binding{Key: key}}, &out); err != nil {
		h.t.Fatalf("create session %s failed: %v", key, err)
	}
	return m0Session{AgentID: agentID, Key: key, SessionID: out.SessionID, Lifecycle: out.Lifecycle}
}

func (h *m0Harness) sendTurnAsync(ctx context.Context, sess m0Session, runID, text string) error {
	return h.proc.call(ctx, chatCommand{
		Action: "send", Binding: conversation.Binding{Key: sess.Key, Session: sess.SessionID}, Run: runID, Text: text,
	}, nil)
}

func (h *m0Harness) runTurn(ctx context.Context, sess m0Session, text string) m0TurnResult {
	return h.runTurnWithRunID(ctx, sess, model.ID(), text)
}

func (h *m0Harness) runTurnWithRunID(ctx context.Context, sess m0Session, runID, text string) m0TurnResult {
	h.t.Helper()
	if err := h.sendTurnAsync(ctx, sess, runID, text); err != nil {
		h.t.Fatalf("send %s (%s) failed: %v", sess.AgentID, runID, err)
	}
	return h.waitTurnSettled(ctx, sess, runID)
}

func (h *m0Harness) waitTurnSettled(ctx context.Context, sess m0Session, runID string) m0TurnResult {
	h.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		var out struct {
			Done      bool   `json:"done"`
			MessageID string `json:"messageId"`
			Text      string `json:"text"`
			State     string `json:"state"`
			Error     string `json:"error"`
		}
		if err := h.proc.call(ctx, chatCommand{Action: "poll", Binding: conversation.Binding{Key: sess.Key}, Run: runID}, &out); err != nil {
			h.t.Fatalf("poll %s (%s) failed: %v", sess.AgentID, runID, err)
		}
		if out.Done {
			return m0TurnResult{RunID: runID, MessageID: out.MessageID, Text: out.Text, State: out.State, Error: out.Error}
		}
		time.Sleep(150 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for turn %s on %s", runID, sess.AgentID)
	return m0TurnResult{}
}

func (h *m0Harness) abortTurn(ctx context.Context, sess m0Session, runID string) {
	h.t.Helper()
	if err := h.proc.call(ctx, chatCommand{Action: "abort", Binding: conversation.Binding{Key: sess.Key}, Run: runID}, nil); err != nil {
		h.t.Fatalf("abort %s (%s) failed: %v", sess.AgentID, runID, err)
	}
}

func (h *m0Harness) readMessage(ctx context.Context, sess m0Session, msgID string) string {
	h.t.Helper()
	var out struct {
		Text string `json:"text"`
	}
	if err := h.proc.call(ctx, chatCommand{Action: "message", Binding: conversation.Binding{Key: sess.Key, Session: sess.SessionID}, Message: msgID}, &out); err != nil {
		h.t.Fatalf("readMessage %s (%s) failed: %v", sess.AgentID, msgID, err)
	}
	return out.Text
}

func (h *m0Harness) tryReadMessage(ctx context.Context, sess m0Session, msgID string) bool {
	var out struct {
		Text string `json:"text"`
	}
	err := h.proc.call(ctx, chatCommand{Action: "message_fast", Binding: conversation.Binding{Key: sess.Key, Session: sess.SessionID}, Message: msgID}, &out)
	return err == nil && out.Text != ""
}

func (h *m0Harness) telemetry(ctx context.Context) m0Telemetry {
	h.t.Helper()
	var out m0Telemetry
	if err := h.proc.call(ctx, chatCommand{Action: "telemetry"}, &out); err != nil {
		h.t.Fatalf("telemetry failed: %v", err)
	}
	return out
}

func writeMockSSE(w http.ResponseWriter, modelName string, step *nativeToolStep, text string) {
	writeMockSSEWithID(w, modelName, step, "mock-call-0", text)
}

func writeMockSSEWithID(w http.ResponseWriter, modelName string, step *nativeToolStep, callID, text string) {
	delta := map[string]any{"role": "assistant", "content": text}
	finish := "stop"
	if step != nil {
		args, _ := json.Marshal(step.Params)
		delta = map[string]any{
			"role": "assistant",
			"tool_calls": []any{map[string]any{
				"index": 0, "id": callID, "type": "function",
				"function": map[string]any{"name": step.Name, "arguments": string(args)},
			}},
		}
		finish = "tool_calls"
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, choice := range []any{
		map[string]any{"index": 0, "delta": delta, "finish_reason": nil},
		map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish},
	} {
		data, _ := json.Marshal(map[string]any{"id": "m0", "object": "chat.completion.chunk", "model": modelName, "choices": []any{choice}})
		fmt.Fprintf(w, "data: %s\n\n", data)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func reopenFixtureWorkspace(t *testing.T, root, node string) (*workspace.Service, *workspace.Transport) {
	t.Helper()
	files, err := workspace.Open(filepath.Join(root, "workspace"), filepath.Join(root, "versions"), "fixture-workspace")
	if err != nil {
		t.Fatal(err)
	}
	if err := files.Configure(true, "fixture-policy"); err != nil {
		t.Fatal(err)
	}
	files.SetHomeRoot(filepath.Join(root, "state"))
	files.SetBundledNodeDir(filepath.Dir(node))
	access, err := workspace.Serve(files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { access.Close(); files.RuntimeStopped() })
	return files, access
}

func pickFreePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

func readFilePrefix(path string, maxBytes int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "(unreadable: " + err.Error() + ")"
	}
	if len(b) > maxBytes {
		return string(b[:maxBytes])
	}
	return string(b)
}

func listRelTree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			rel += "/"
		}
		out = append(out, rel)
		return nil
	})
	sort.Strings(out)
	return out
}

func extractM0ToolContent(t *testing.T, raw string) map[string]any {
	t.Helper()
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("unmarshal model req: %v", err)
	}
	for _, m := range req.Messages {
		if m.Role == "tool" {
			var parsed map[string]any
			if err := json.Unmarshal([]byte(m.Content), &parsed); err == nil {
				return parsed
			}
		}
	}
	t.Fatalf("no JSON tool message found in request: %s", raw)
	return nil
}

func removeAllWithRetry(target string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		lastErr = os.RemoveAll(target)
		if lastErr == nil || os.IsNotExist(lastErr) {
			return nil
		}
		if time.Now().After(deadline) {
			return lastErr
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func summarizeStateTree(files []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		parts := strings.Split(strings.TrimSuffix(f, "/"), "/")
		if len(parts) > 2 {
			parts = parts[:2]
		}
		key := strings.Join(parts, "/")
		if !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}
