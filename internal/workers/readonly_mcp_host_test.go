package workers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type stubReadOnlyRunner struct {
	fn func(ctx context.Context, req ReadOnlyExecRequest) (ReadOnlyExecResult, error)
}

func (s stubReadOnlyRunner) RunReadOnlyCommand(ctx context.Context, req ReadOnlyExecRequest) (ReadOnlyExecResult, error) {
	return s.fn(ctx, req)
}

func postMCPJSON(t *testing.T, url, bearer string, payload any) (*http.Response, map[string]any) {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			resp.Body.Close()
			t.Fatal(err)
		}
	}
	resp.Body.Close()
	return resp, out
}

func TestReadOnlyMCPHostAuthToolsGuardsAndLifecycle(t *testing.T) {
	ws := t.TempDir()
	nodeHome := t.TempDir()

	var (
		mu         sync.Mutex
		lastReq    ReadOnlyExecRequest
		policyErr  error
		turnActive = true
		turnCtx    context.Context
		turnCancel context.CancelFunc
	)
	turnCtx, turnCancel = context.WithCancel(context.Background())
	defer turnCancel()

	host := newReadOnlyMCPHost(stubReadOnlyRunner{
		fn: func(ctx context.Context, req ReadOnlyExecRequest) (ReadOnlyExecResult, error) {
			mu.Lock()
			lastReq = req
			mu.Unlock()
			return ReadOnlyExecResult{Output: "commit-abc\n", ExitCode: 0}, nil
		},
	}, func(workerID string) (string, context.Context, bool) {
		mu.Lock()
		defer mu.Unlock()
		return "turn_1", turnCtx, turnActive
	})
	defer host.Close()

	ep, err := host.Bind(readOnlyMCPBindSpec{
		WorkerID:      "wkr_1",
		HarnessID:     "antigravity",
		WorkspaceRoot: ws,
		NodeHome:      nodeHome,
		CheckPolicy: func() error {
			mu.Lock()
			defer mu.Unlock()
			return policyErr
		},
	})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}

	// 1. Missing or wrong token returns 401; GET returns 405.
	resp, _ := postMCPJSON(t, ep.URL, "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer, got %d", resp.StatusCode)
	}
	resp, _ = postMCPJSON(t, ep.URL, "wrong-token", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong bearer, got %d", resp.StatusCode)
	}
	getReq, _ := http.NewRequest(http.MethodGet, ep.URL, nil)
	getReq.Header.Set("Authorization", "Bearer "+ep.BearerToken)
	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d", getResp.StatusCode)
	}

	// 2. initialize and tools/list expose strictly readonly_exec.
	resp, body := postMCPJSON(t, ep.URL, ep.BearerToken, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if resp.StatusCode != http.StatusOK || body["error"] != nil {
		t.Fatalf("initialize failed: status=%d body=%v", resp.StatusCode, body)
	}
	_, listBody := postMCPJSON(t, ep.URL, ep.BearerToken, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	tools := listBody["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != ReadOnlyMCPToolName {
		t.Fatalf("expected only %s tool, got %v", ReadOnlyMCPToolName, tools)
	}

	// 3. Normal tools/call forwards request and injects GIT_OPTIONAL_LOCKS=0.
	_, callBody := postMCPJSON(t, ep.URL, ep.BearerToken, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": ReadOnlyMCPToolName, "arguments": map[string]any{"command": "git log -1 --oneline"}},
	})
	resObj := callBody["result"].(map[string]any)
	if resObj["isError"] != false {
		t.Fatalf("expected success tool result, got %v", resObj)
	}
	mu.Lock()
	gotReq := lastReq
	mu.Unlock()
	if gotReq.Command != "git log -1 --oneline" || gotReq.ExtraEnv["GIT_OPTIONAL_LOCKS"] != "0" {
		t.Fatalf("unexpected forwarded request: %+v", gotReq)
	}

	// 4. Reject unknown tool, hard-redline path, revoked policy, and inactive turn.
	for _, tc := range []struct {
		name   string
		params map[string]any
		setup  func()
		reset  func()
	}{
		{
			name:   "unknown_tool",
			params: map[string]any{"name": "write_file", "arguments": map[string]any{"command": "echo hi"}},
		},
		{
			name:   "hard_redline_node_home",
			params: map[string]any{"name": ReadOnlyMCPToolName, "arguments": map[string]any{"command": "Get-Content " + filepath.Join(nodeHome, "node.json")}},
		},
		{
			name:   "revoked_policy",
			params: map[string]any{"name": ReadOnlyMCPToolName, "arguments": map[string]any{"command": "git status"}},
			setup:  func() { mu.Lock(); policyErr = errors.New("revoked"); mu.Unlock() },
			reset:  func() { mu.Lock(); policyErr = nil; mu.Unlock() },
		},
		{
			name:   "inactive_turn",
			params: map[string]any{"name": ReadOnlyMCPToolName, "arguments": map[string]any{"command": "git status"}},
			setup:  func() { mu.Lock(); turnActive = false; mu.Unlock() },
			reset:  func() { mu.Lock(); turnActive = true; mu.Unlock() },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setup != nil {
				tc.setup()
				defer tc.reset()
			}
			_, b := postMCPJSON(t, ep.URL, ep.BearerToken, map[string]any{"jsonrpc": "2.0", "id": 9, "method": "tools/call", "params": tc.params})
			r := b["result"].(map[string]any)
			if r["isError"] != true {
				t.Fatalf("expected isError=true for %s, got %v", tc.name, r)
			}
		})
	}

	// 5. Release revokes the bearer token immediately.
	ep.release()
	resp, _ = postMCPJSON(t, ep.URL, ep.BearerToken, map[string]any{"jsonrpc": "2.0", "id": 10, "method": "tools/list"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after Release, got %d", resp.StatusCode)
	}
}

func TestReadOnlyMCPHostTurnCancellationAbortsInFlightCommand(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})

	turnCtx, turnCancel := context.WithCancel(context.Background())
	defer turnCancel()

	host := newReadOnlyMCPHost(stubReadOnlyRunner{
		fn: func(ctx context.Context, req ReadOnlyExecRequest) (ReadOnlyExecResult, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return ReadOnlyExecResult{}, errors.New("sandbox: cancelled")
		},
	}, func(string) (string, context.Context, bool) {
		return "turn_cancel", turnCtx, true
	})
	defer host.Close()

	ep, err := host.Bind(readOnlyMCPBindSpec{
		WorkerID: "wkr_cancel", HarnessID: "claude-code", WorkspaceRoot: t.TempDir(), NodeHome: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ep.release()

	done := make(chan map[string]any, 1)
	go func() {
		_, body := postMCPJSON(t, ep.URL, ep.BearerToken, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": ReadOnlyMCPToolName, "arguments": map[string]any{"command": "git log"}},
		})
		done <- body
	}()

	<-started
	turnCancel()

	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight readonly_exec did not observe turn context cancellation")
	}
	select {
	case body := <-done:
		res := body["result"].(map[string]any)
		txt := res["content"].([]any)[0].(map[string]any)["text"].(string)
		if res["isError"] != true || !strings.Contains(strings.ToLower(txt), "cancel") {
			t.Fatalf("unexpected cancelled response: %v", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP tool call did not return after cancellation")
	}
}

func TestReadOnlyMCPHostRejectsCrossTurnDispatch(t *testing.T) {
	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()

	var mu sync.Mutex
	curID := "turn_A"
	curCtx := ctxA
	dispatched := false

	host := newReadOnlyMCPHost(stubReadOnlyRunner{
		fn: func(ctx context.Context, req ReadOnlyExecRequest) (ReadOnlyExecResult, error) {
			dispatched = true
			return ReadOnlyExecResult{Output: "should-not-run"}, nil
		},
	}, func(string) (string, context.Context, bool) {
		mu.Lock()
		defer mu.Unlock()
		return curID, curCtx, true
	})
	defer host.Close()

	ep, err := host.Bind(readOnlyMCPBindSpec{
		WorkerID:      "wkr_turn_swap",
		HarnessID:     harnesses.HarnessAntigravity,
		WorkspaceRoot: t.TempDir(),
		NodeHome:      t.TempDir(),
		CheckPolicy: func() error {
			// Simulate turn A finishing and turn B starting mid-request.
			cancelA()
			mu.Lock()
			curID = "turn_B"
			curCtx = ctxB
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ep.release()

	req := httptest.NewRequest(http.MethodPost, ep.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"readonly_exec","arguments":{"command":"git status"}}}`))
	req.Header.Set("Authorization", "Bearer "+ep.BearerToken)
	rec := httptest.NewRecorder()
	host.handleMCP(rec, req)

	if dispatched {
		t.Fatal("stale turn A request must never dispatch under turn B")
	}
	if !strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("expected isError=true response on cross-turn switch, got %s", rec.Body.String())
	}
}

type hookBodyReader struct {
	data   []byte
	offset int
	onRead func()
	once   sync.Once
}

func (r *hookBodyReader) Read(p []byte) (int, error) {
	r.once.Do(func() {
		if r.onRead != nil {
			r.onRead()
		}
	})
	if r.offset >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.offset:])
	r.offset += n
	return n, nil
}

func TestReadOnlyMCPHostRejectsCrossTurnSwitchDuringBodyRead(t *testing.T) {
	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()

	var mu sync.Mutex
	curID := "turn_A"
	curCtx := ctxA
	dispatched := false

	host := newReadOnlyMCPHost(stubReadOnlyRunner{
		fn: func(ctx context.Context, req ReadOnlyExecRequest) (ReadOnlyExecResult, error) {
			dispatched = true
			return ReadOnlyExecResult{Output: "should-not-run"}, nil
		},
	}, func(string) (string, context.Context, bool) {
		mu.Lock()
		defer mu.Unlock()
		return curID, curCtx, true
	})
	defer host.Close()

	ep, err := host.Bind(readOnlyMCPBindSpec{
		WorkerID:      "wkr_body_swap",
		HarnessID:     harnesses.HarnessAntigravity,
		WorkspaceRoot: t.TempDir(),
		NodeHome:      t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ep.release()

	body := &hookBodyReader{
		data: []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"readonly_exec","arguments":{"command":"git status"}}}`),
		onRead: func() {
			// Turn A ends and Turn B starts while the HTTP body is being read.
			cancelA()
			mu.Lock()
			curID = "turn_B"
			curCtx = ctxB
			mu.Unlock()
		},
	}
	req := httptest.NewRequest(http.MethodPost, ep.URL, body)
	req.Header.Set("Authorization", "Bearer "+ep.BearerToken)
	rec := httptest.NewRecorder()
	host.handleMCP(rec, req)

	if dispatched {
		t.Fatal("stale turn A request switched during body read must never dispatch under turn B")
	}
	if !strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("expected isError=true response on body-read turn switch, got %s", rec.Body.String())
	}
}

func TestReadOnlyWorkerProtectionLevelHonorsMissingRunnerAndRestore(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	hs, err := harnesses.Open(home, `C:\Asterhand\asterhand.exe`)
	if err != nil {
		t.Fatal(err)
	}
	hs.AntigravityConfigPath = filepath.Join(home, "ag_mcp.json")
	hs.ClaudeConfigPath = filepath.Join(home, "claude.json")
	hs.DisableVersionProbe = true
	hs.CmdRunner = func(ctx context.Context, exe string, args ...string) (string, string, error) {
		return "", "No MCP server named 'asterhand' found.", errors.New("exit 1")
	}
	enable := true
	for _, item := range []struct {
		hid  string
		file string
	}{
		{harnesses.HarnessAntigravity, "agy.exe"},
		{harnesses.HarnessClaudeCode, "claude.exe"},
	} {
		stubExe := filepath.Join(home, item.file)
		if err := os.WriteFile(stubExe, []byte("stub"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
			HarnessID:           item.hid,
			CollabWorkerEnabled: &enable,
			ManualPath:          &stubExe,
		}); err != nil {
			t.Fatal(err)
		}
	}

	wantWithRunner := harnesses.ProtectionHarnessRestrict
	if runtime.GOOS == "windows" {
		wantWithRunner = harnesses.ProtectionOSSandbox
	}
	stubHooks := ServiceHooks{
		ReadOnlyCommandRunner: stubReadOnlyRunner{fn: func(context.Context, ReadOnlyExecRequest) (ReadOnlyExecResult, error) {
			return ReadOnlyExecResult{}, nil
		}},
	}

	// 1. Start WITHOUT runner -> create worker (harness_tool_restricted).
	nodeHome := t.TempDir()
	svcNoRunner, err := NewService(nodeHome, hs, NewAntigravityAdapter(), NewClaudeAdapter())
	if err != nil {
		t.Fatal(err)
	}
	wCreatedNoRunner, err := svcNoRunner.Create(context.Background(), CreateInput{
		OperationID: "prot-no-runner", HarnessID: harnesses.HarnessClaudeCode,
		WorkspaceRoot: ws, Alias: "cl-upgrade", AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		_ = svcNoRunner.Close(context.Background())
		t.Fatal(err)
	}
	if wCreatedNoRunner.ProtectionLevel != harnesses.ProtectionHarnessRestrict {
		_ = svcNoRunner.Close(context.Background())
		t.Fatalf("without ReadOnlyCommandRunner, expected %s, got %s", harnesses.ProtectionHarnessRestrict, wCreatedNoRunner.ProtectionLevel)
	}
	_ = svcNoRunner.Close(context.Background())

	// 2. Restart same nodeHome WITH runner (upgrade path): restored Get/List must match fresh worker!
	svcWithRunner, err := NewServiceWithHooks(nodeHome, hs, stubHooks, NewAntigravityAdapter(), NewClaudeAdapter())
	if err != nil {
		t.Fatal(err)
	}
	restoredUp, err := svcWithRunner.GetWorker(wCreatedNoRunner.ID, wCreatedNoRunner.WorkspaceID)
	if err != nil {
		_ = svcWithRunner.Close(context.Background())
		t.Fatal(err)
	}
	if restoredUp.ProtectionLevel != wantWithRunner {
		_ = svcWithRunner.Close(context.Background())
		t.Fatalf("restored worker with runner expected %s, got %s", wantWithRunner, restoredUp.ProtectionLevel)
	}
	listUp, err := svcWithRunner.List("", wCreatedNoRunner.WorkspaceID, false, 10)
	if err != nil || len(listUp) != 1 || listUp[0].ProtectionLevel != wantWithRunner {
		_ = svcWithRunner.Close(context.Background())
		t.Fatalf("List with runner expected %s, got %+v err=%v", wantWithRunner, listUp, err)
	}
	wCreatedWithRunner, err := svcWithRunner.Create(context.Background(), CreateInput{
		OperationID: "prot-with-runner", HarnessID: harnesses.HarnessAntigravity,
		WorkspaceRoot: ws, Alias: "agy-fresh", AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		_ = svcWithRunner.Close(context.Background())
		t.Fatal(err)
	}
	if wCreatedWithRunner.ProtectionLevel != wantWithRunner {
		_ = svcWithRunner.Close(context.Background())
		t.Fatalf("fresh worker with runner expected %s, got %s", wantWithRunner, wCreatedWithRunner.ProtectionLevel)
	}
	_ = svcWithRunner.Close(context.Background())

	// 3. Restart same nodeHome WITHOUT runner (downgrade path): both restored workers must report harness_tool_restricted!
	svcReopenedNoRunner, err := NewService(nodeHome, hs, NewAntigravityAdapter(), NewClaudeAdapter())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svcReopenedNoRunner.Close(context.Background()) }()
	restoredDown, err := svcReopenedNoRunner.GetWorker(wCreatedWithRunner.ID, wCreatedWithRunner.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if restoredDown.ProtectionLevel != harnesses.ProtectionHarnessRestrict {
		t.Fatalf("restored worker without runner expected %s, got %s", harnesses.ProtectionHarnessRestrict, restoredDown.ProtectionLevel)
	}
	listDown, err := svcReopenedNoRunner.List("", wCreatedWithRunner.WorkspaceID, false, 10)
	if err != nil || len(listDown) != 2 {
		t.Fatalf("List without runner unexpected: %+v err=%v", listDown, err)
	}
	for _, w := range listDown {
		if w.ProtectionLevel != harnesses.ProtectionHarnessRestrict {
			t.Fatalf("List without runner worker %s expected %s, got %s", w.Alias, harnesses.ProtectionHarnessRestrict, w.ProtectionLevel)
		}
	}
}
