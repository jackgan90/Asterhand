package workers

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

const (
	readonlyMCPMaxBodyBytes          = 64 << 10
	readonlyMCPMaxConcurrentPerToken = 4
	readonlyMCPDefaultTimeout        = 60 * time.Second
	readonlyMCPMaxTimeout            = 180 * time.Second
	readonlyMCPDefaultOutputBytes    = 64 << 10
)

type readOnlyMCPBindSpec struct {
	WorkerID      string
	HarnessID     string
	WorkspaceRoot string
	NodeHome      string
	CheckPolicy   func() error
}

type readOnlyMCPBinding struct {
	token         string
	workerID      string
	harnessID     string
	workspaceRoot string
	nodeHome      string
	checkPolicy   func() error
	ctx           context.Context
	cancel        context.CancelFunc
	sem           chan struct{}
}

// readonlyMCPHost serves a single read-only command tool over loopback HTTP
// with ephemeral per-session Bearer tokens, completely isolated from the
// general/collab Asterhand MCP surface.
type readonlyMCPHost struct {
	runner        ReadOnlyCommandRunner
	activeTurnCtx func(workerID string) (string, context.Context, bool)

	mu       sync.Mutex
	closed   bool
	listener net.Listener
	server   *http.Server
	url      string
	bindings map[string]*readOnlyMCPBinding
	inflight sync.WaitGroup
}

func newReadOnlyMCPHost(runner ReadOnlyCommandRunner, activeTurnCtx func(workerID string) (string, context.Context, bool)) *readonlyMCPHost {
	return &readonlyMCPHost{
		runner:        runner,
		activeTurnCtx: activeTurnCtx,
		bindings:      map[string]*readOnlyMCPBinding{},
	}
}

func (h *readonlyMCPHost) Bind(spec readOnlyMCPBindSpec) (*ReadOnlyMCPEndpoint, error) {
	if h == nil || h.runner == nil {
		return nil, errors.New("read-only command runner is unavailable")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(raw[:])

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, errors.New("read-only MCP host closed")
	}
	if err := h.ensureStartedLocked(); err != nil {
		h.mu.Unlock()
		return nil, err
	}
	sctx, scancel := context.WithCancel(context.Background())
	binding := &readOnlyMCPBinding{
		token:         token,
		workerID:      spec.WorkerID,
		harnessID:     spec.HarnessID,
		workspaceRoot: spec.WorkspaceRoot,
		nodeHome:      spec.NodeHome,
		checkPolicy:   spec.CheckPolicy,
		ctx:           sctx,
		cancel:        scancel,
		sem:           make(chan struct{}, readonlyMCPMaxConcurrentPerToken),
	}
	h.bindings[token] = binding
	url := h.url
	h.mu.Unlock()

	var once sync.Once
	return &ReadOnlyMCPEndpoint{
		URL:         url,
		BearerToken: token,
		ServerName:  ReadOnlyMCPServerName,
		ToolName:    ReadOnlyMCPToolName,
		Release: func() {
			once.Do(func() { h.revoke(token) })
		},
	}, nil
}

func (h *readonlyMCPHost) ensureStartedLocked() error {
	if h.server != nil && h.listener != nil {
		return nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", h.handleMCP)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	h.listener = ln
	h.server = srv
	h.url = "http://" + ln.Addr().String() + "/mcp"
	go func() { _ = srv.Serve(ln) }()
	return nil
}

func (h *readonlyMCPHost) revoke(token string) {
	if h == nil || token == "" {
		return
	}
	h.mu.Lock()
	b, ok := h.bindings[token]
	if ok {
		delete(h.bindings, token)
	}
	h.mu.Unlock()
	if ok && b.cancel != nil {
		b.cancel()
	}
}

func (h *readonlyMCPHost) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	cancels := make([]context.CancelFunc, 0, len(h.bindings))
	for k, b := range h.bindings {
		cancels = append(cancels, b.cancel)
		delete(h.bindings, k)
	}
	srv := h.server
	h.server = nil
	h.listener = nil
	h.mu.Unlock()

	for _, cancel := range cancels {
		if cancel != nil {
			cancel()
		}
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	h.inflight.Wait()
}

func (h *readonlyMCPHost) authenticate(r *http.Request) (*readOnlyMCPBinding, bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		return nil, false
	}
	presented := []byte(strings.TrimSpace(strings.TrimPrefix(auth, prefix)))
	if len(presented) == 0 {
		return nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, false
	}
	var matched *readOnlyMCPBinding
	for tok, b := range h.bindings {
		if subtle.ConstantTimeCompare([]byte(tok), presented) == 1 {
			matched = b
		}
	}
	return matched, matched != nil
}

type capturedReadOnlyTurn struct {
	id     string
	ctx    context.Context
	active bool
}

func (h *readonlyMCPHost) handleMCP(w http.ResponseWriter, r *http.Request) {
	binding, ok := h.authenticate(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var entryTurn capturedReadOnlyTurn
	if h.activeTurnCtx != nil && binding.workerID != "" {
		entryTurn.id, entryTurn.ctx, entryTurn.active = h.activeTurnCtx(binding.workerID)
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, readonlyMCPMaxBodyBytes+1))
	if err != nil || len(body) > readonlyMCPMaxBodyBytes {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &req); err != nil || strings.TrimSpace(req.Method) == "" {
		http.Error(w, "invalid json-rpc request", http.StatusBadRequest)
		return
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		writeMCPJSON(w, req.ID, map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": ReadOnlyMCPServerName, "version": "1.0.0"},
		}, nil)
	case "tools/list":
		writeMCPJSON(w, req.ID, map[string]any{"tools": []any{readOnlyExecToolSchema()}}, nil)
	case "tools/call":
		h.handleToolCall(w, r, binding, entryTurn, req.ID, req.Params)
	default:
		writeMCPJSON(w, req.ID, nil, map[string]any{"code": -32601, "message": "unsupported method"})
	}
}

func readOnlyExecToolSchema() map[string]any {
	return map[string]any{
		"name":        ReadOnlyMCPToolName,
		"description": "Execute a read-only PowerShell command (such as git log/diff/status/show, git -C, rg, pipes, or cross-repo queries) inside an OS write-restricted sandbox. Standard-ACL project and global directories are write-protected (explicit Everyone/logon-writable directories are outside the token boundary).",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "Read-only command line to execute.",
				},
				"workdir": map[string]any{
					"type":        "string",
					"description": "Optional working directory (relative to workspace root or an absolute non-sensitive path).",
				},
				"timeout_seconds": map[string]any{
					"type":        "integer",
					"description": "Optional timeout in seconds (1..180, default 60).",
				},
			},
			"required": []string{"command"},
		},
	}
}

func (h *readonlyMCPHost) handleToolCall(w http.ResponseWriter, r *http.Request, b *readOnlyMCPBinding, entryTurn capturedReadOnlyTurn, id, rawParams json.RawMessage) {
	var params struct {
		Name      string `json:"name"`
		Arguments struct {
			Command        string `json:"command"`
			Workdir        string `json:"workdir"`
			TimeoutSeconds int    `json:"timeout_seconds"`
		} `json:"arguments"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil {
		writeMCPJSON(w, id, nil, map[string]any{"code": -32602, "message": "invalid tool arguments"})
		return
	}
	if params.Name != ReadOnlyMCPToolName {
		writeMCPToolError(w, id, i18n.Err("err.worker.readonly_tool").Error())
		return
	}

	var (
		boundTurnID string
		turnCtx     context.Context
	)
	if h.activeTurnCtx != nil && b.workerID != "" {
		if !entryTurn.active || entryTurn.id == "" || entryTurn.ctx == nil {
			writeMCPToolError(w, id, "No active turn is running for this read-only worker.")
			return
		}
		boundTurnID = entryTurn.id
		turnCtx = entryTurn.ctx
	}

	if b.checkPolicy != nil {
		if err := b.checkPolicy(); err != nil {
			writeMCPToolError(w, id, "Read-only worker authorization is no longer active.")
			return
		}
	}

	cmd := strings.TrimSpace(params.Arguments.Command)
	workdir := strings.TrimSpace(params.Arguments.Workdir)
	if cmd == "" {
		writeMCPToolError(w, id, i18n.Err("err.worker.readonly_tool").Error())
		return
	}
	if workdir != "" && pathsTouchHardRedlineInDir([]string{workdir}, b.workspaceRoot, "", b.nodeHome) {
		writeMCPToolError(w, id, i18n.Err("err.worker.readonly_path").Error())
		return
	}
	if commandTouchesHardRedlineInDir(cmd, b.workspaceRoot, workdir, b.nodeHome) {
		writeMCPToolError(w, id, i18n.Err("err.worker.readonly_path").Error())
		return
	}

	select {
	case b.sem <- struct{}{}:
		defer func() { <-b.sem }()
	default:
		writeMCPToolError(w, id, "Too many concurrent read-only commands; wait for in-flight commands to finish.")
		return
	}

	if h.activeTurnCtx != nil && b.workerID != "" {
		curTurnID, curCtx, active := h.activeTurnCtx(b.workerID)
		if !active || curTurnID != boundTurnID || curCtx == nil || turnCtx.Err() != nil || curCtx.Err() != nil {
			writeMCPToolError(w, id, "The active turn ended before this read-only command could start.")
			return
		}
		turnCtx = curCtx
	}

	h.inflight.Add(1)
	defer h.inflight.Done()

	cmdCtx, cancel := mergeReadOnlyContexts(r.Context(), b.ctx, turnCtx)
	defer cancel()

	timeout := readonlyMCPDefaultTimeout
	if params.Arguments.TimeoutSeconds > 0 {
		timeout = time.Duration(params.Arguments.TimeoutSeconds) * time.Second
		if timeout > readonlyMCPMaxTimeout {
			timeout = readonlyMCPMaxTimeout
		}
	}
	res, err := h.runner.RunReadOnlyCommand(cmdCtx, ReadOnlyExecRequest{
		Command:        cmd,
		WorkspaceRoot:  b.workspaceRoot,
		Workdir:        workdir,
		NodeHome:       b.nodeHome,
		ExtraEnv:       readOnlyGitExtraEnv(b.workspaceRoot, b.nodeHome),
		Timeout:        timeout,
		MaxOutputBytes: readonlyMCPDefaultOutputBytes,
	})
	if err != nil {
		writeMCPToolError(w, id, formatReadOnlyRunnerError(err))
		return
	}
	writeMCPJSON(w, id, formatReadOnlyToolResult(res), nil)
}

func mergeReadOnlyContexts(reqCtx, sessionCtx, turnCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(reqCtx)
	go func() {
		var turnDone <-chan struct{}
		if turnCtx != nil {
			turnDone = turnCtx.Done()
		}
		select {
		case <-ctx.Done():
		case <-sessionCtx.Done():
			cancel()
		case <-turnDone:
			cancel()
		}
	}()
	return ctx, cancel
}

func formatReadOnlyRunnerError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "sensitive_path_denied"):
		return i18n.Err("err.worker.readonly_path").Error()
	case strings.Contains(msg, "elevation_verb_denied"):
		return i18n.Err("err.worker.readonly_tool").Error()
	case strings.Contains(msg, "readonly_acl_unsafe"):
		return "Read-only sandbox refused to run because the target directory grants write permission to a restricted identity."
	case strings.Contains(msg, "invalid_workdir"):
		return "Invalid or inaccessible working directory."
	case strings.Contains(msg, "cancelled"):
		return "Read-only command cancelled."
	default:
		return "Read-only command failed to start: " + msg
	}
}

func formatReadOnlyToolResult(res ReadOnlyExecResult) map[string]any {
	var b strings.Builder
	if res.Output != "" {
		b.WriteString(res.Output)
		if !strings.HasSuffix(res.Output, "\n") {
			b.WriteByte('\n')
		}
	}
	if res.TimedOut {
		b.WriteString("[command timed out]\n")
	}
	if res.Truncated {
		b.WriteString("[output truncated]\n")
	}
	if res.ExitCode != 0 {
		fmt.Fprintf(&b, "[exit_code: %d]\n", res.ExitCode)
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		text = "(no output)"
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": res.TimedOut || res.ExitCode != 0,
	}
}

func writeMCPToolError(w http.ResponseWriter, id json.RawMessage, text string) {
	writeMCPJSON(w, id, map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": true,
	}, nil)
}

func writeMCPJSON(w http.ResponseWriter, id json.RawMessage, result, rpcErr any) {
	resp := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		resp["error"] = rpcErr
	} else {
		resp["result"] = result
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
