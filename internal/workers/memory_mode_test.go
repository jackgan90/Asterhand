package workers

import (
	"bufio"
	"context"
	"encoding/json"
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

func assertEnvKeyValue(t *testing.T, env []string, key, want string) {
	t.Helper()
	prefix := strings.ToUpper(key) + "="
	matches := 0
	exact := false
	for _, kv := range env {
		if strings.HasPrefix(strings.ToUpper(kv), prefix) {
			matches++
			if kv == key+"="+want {
				exact = true
			}
		}
	}
	if matches == 0 {
		t.Fatalf("expected env key %s to be set", key)
	}
	if matches > 1 {
		t.Fatalf("expected single env entry for %s, found %d", key, matches)
	}
	if !exact {
		t.Fatalf("env key %s did not have expected value", key)
	}
}

func assertEnvKeyAbsentOrNot(t *testing.T, env []string, key, forbid string) {
	t.Helper()
	target := strings.ToUpper(key + "=" + forbid)
	for _, kv := range env {
		if strings.ToUpper(kv) == target {
			t.Fatalf("env key %s unexpectedly carried forbidden value", key)
		}
	}
}

func setupMultiHarnessMemoryService(t *testing.T, codexFA, dshFA *fakeAdapter) (*Service, *harnesses.Service, harnesses.DelegatedWorkspace) {
	t.Helper()
	home := t.TempDir()
	wsDir := t.TempDir()
	hs, err := harnesses.Open(home, `C:\Asterhand\asterhand.exe`)
	if err != nil {
		t.Fatal(err)
	}
	hs.AntigravityConfigPath = filepath.Join(home, "ag_mcp.json")
	hs.ClaudeConfigPath = filepath.Join(home, "claude.json")
	hs.DisableVersionProbe = true
	hs.CmdRunner = func(ctx context.Context, exe string, args ...string) (string, string, error) {
		return "", "not found", os.ErrNotExist
	}
	fakeCodex := filepath.Join(home, "codex.exe")
	fakeDsh := filepath.Join(home, "dsh.cmd")
	_ = os.WriteFile(fakeCodex, []byte("stub"), 0600)
	_ = os.WriteFile(fakeDsh, []byte("stub"), 0600)
	tr := true
	for id, exe := range map[string]string{
		harnesses.HarnessCodex:    fakeCodex,
		harnesses.HarnessDeepSeek: fakeDsh,
	} {
		p := exe
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
			HarnessID:           id,
			CollabWorkerEnabled: &tr,
			ManualPath:          &p,
		}); err != nil {
			t.Fatal(err)
		}
	}
	ws, _, err := hs.ResolveWorkspace(wsDir, harnesses.AccessReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(home, hs, codexFA, &fixedHarnessAdapter{fakeAdapter: dshFA, harnessID: harnesses.HarnessDeepSeek})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = svc.Close(ctx)
	})
	return svc, hs, ws
}

type fixedHarnessAdapter struct {
	*fakeAdapter
	harnessID string
}

func (f *fixedHarnessAdapter) HarnessID() string { return f.harnessID }

func TestNormalizeMemoryMode(t *testing.T) {
	cases := []struct {
		in       string
		explicit bool
		want     string
		wantErr  bool
	}{
		{"", false, MemoryModeDefault, false},
		{"", true, "", true},
		{"   ", true, "", true},
		{"   ", false, "", true},
		{"default", true, MemoryModeDefault, false},
		{" DEFAULT ", true, "", true},
		{"DEFAULT", true, "", true},
		{"disabled", true, MemoryModeDisabled, false},
		{" DiSaBlEd ", true, "", true},
		{"off", true, "", true},
		{"none", true, "", true},
		{"ephemeral", true, "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeMemoryMode(tc.in, tc.explicit)
		if tc.wantErr {
			if err == nil || !strings.Contains(err.Error(), "invalid_parameters") {
				t.Fatalf("NormalizeMemoryMode(%q, %v) = (%q, %v), want invalid_parameters", tc.in, tc.explicit, got, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeMemoryMode(%q, %v) = (%q, %v), want (%q, nil)", tc.in, tc.explicit, got, err, tc.want)
		}
	}
}

func sendWaitUntilTurnReleased(t *testing.T, svc *Service, wsID, workerID, opID, prompt string, entered <-chan struct{}, release func()) {
	t.Helper()
	turn, err := svc.Send(context.Background(), SendInput{OperationID: opID, WorkerID: workerID, Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	rt := svc.activeTurns[turn.ID]
	svc.mu.Unlock()
	if rt == nil {
		cur, getErr := svc.GetTurn(turn.ID, wsID)
		t.Fatalf("turn %s ended before StartTurn (state=%s code=%s err=%v)", turn.ID, cur.State, cur.ErrorCode, getErr)
	}
	turn1Done := rt.doneCh
	select {
	case <-entered:
	case <-turn1Done:
		cur, getErr := svc.GetTurn(turn.ID, wsID)
		t.Fatalf("turn %s finished before StartTurn (state=%s code=%s msg=%s err=%v)", turn.ID, cur.State, cur.ErrorCode, cur.ErrorMessage, getErr)
	case <-time.After(5 * time.Second):
		cur, getErr := svc.GetTurn(turn.ID, wsID)
		t.Fatalf("timed out waiting for %s StartTurn (state=%s code=%s msg=%s err=%v)", turn.ID, cur.State, cur.ErrorCode, cur.ErrorMessage, getErr)
	}
	release()
	if res, _, _, err := svc.Wait(context.Background(), turn.ID, wsID, 5*time.Second); err != nil || res.State != TurnCompleted {
		t.Fatalf("wait %s: state=%s err=%v", opID, res.State, err)
	}
	select {
	case <-turn1Done:
	case <-time.After(5 * time.Second):
		cur, getErr := svc.GetTurn(turn.ID, wsID)
		t.Fatalf("timed out waiting for %s doneCh close (state=%s code=%s err=%v)", turn.ID, cur.State, cur.ErrorCode, getErr)
	}
}

func reapIdleResidentAndAssertClosed(t *testing.T, svc *Service, workerID string, closedCh <-chan struct{}, closeCalls *atomic.Int32) {
	t.Helper()
	svc.mu.Lock()
	rp := svc.residents[workerID]
	if rp != nil {
		rp.lastUsedAt = time.Now().UTC().Add(-3 * time.Minute)
	}
	svc.mu.Unlock()
	if rp == nil {
		t.Fatalf("expected resident process for %s before idle reap", workerID)
	}
	svc.reapIdleResidents()
	select {
	case <-closedCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for idle CloseThread (closeCalls=%d)", closeCalls.Load())
	}
	if closeCalls.Load() != 1 {
		t.Fatalf("expected real idle reaper to close 1 resident, got %d", closeCalls.Load())
	}
	svc.mu.Lock()
	resCount := len(svc.residents)
	svc.mu.Unlock()
	if resCount != 0 {
		t.Fatalf("expected 0 residents after reapIdleResidents, got %d", resCount)
	}
}

func TestWorkerMemoryModePersistenceAndIdleReap(t *testing.T) {
	var mu sync.Mutex
	var openSpecs []ThreadOpenSpec
	var closeCalls atomic.Int32
	closedCh := make(chan struct{}, 2)
	turn1Entered, releaseTurn1 := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseTurn1) }) }
	defer release()
	var turnSeq atomic.Int32
	fa := &fakeAdapter{
		openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
			mu.Lock()
			openSpecs = append(openSpecs, spec)
			mu.Unlock()
			sid := spec.NativeSessionID
			if sid == "" {
				sid = "thr_" + spec.WorkerID
			}
			return ThreadHandle{Key: spec.WorkerID + ":" + sid, NativeSessionID: sid}, nil
		},
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			n := turnSeq.Add(1)
			nid := "nturn_1"
			if n == 1 {
				close(turn1Entered)
				<-releaseTurn1
			} else {
				nid = "nturn_2"
			}
			ch := make(chan TurnOutcome, 1)
			ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: nid}
			return nid, ch, nil
		},
		closeFn: func(handle ThreadHandle) error {
			closeCalls.Add(1)
			select {
			case closedCh <- struct{}{}:
			default:
			}
			return nil
		},
	}
	svc, _, ws := setupMultiHarnessMemoryService(t, fa, &fakeAdapter{})

	svc.SetBudgets(Budgets{IdleRecycleTimeout: 2 * time.Minute})

	wDis, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		Alias:         "mem-disabled",
		MemoryMode:    MemoryModeDisabled,
		MemoryModeSet: true,
	})
	if err != nil || wDis.MemoryMode != MemoryModeDisabled {
		t.Fatalf("Create disabled failed: w=%+v err=%v", wDis, err)
	}
	sendWaitUntilTurnReleased(t, svc, ws.ID, wDis.ID, "op_1", "p1", turn1Entered, release)
	reapIdleResidentAndAssertClosed(t, svc, wDis.ID, closedCh, &closeCalls)

	t2, err := svc.Send(context.Background(), SendInput{OperationID: "op_2", WorkerID: wDis.ID, Prompt: "p2"})
	if err != nil {
		t.Fatal(err)
	}
	if res, _, _, err := svc.Wait(context.Background(), t2.ID, ws.ID, 5*time.Second); err != nil || res.State != TurnCompleted {
		t.Fatalf("wait 2: state=%s err=%v", res.State, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(openSpecs) != 2 {
		t.Fatalf("expected 2 OpenThread calls across real reap/reopen, got %d", len(openSpecs))
	}
	if openSpecs[0].MemoryMode != MemoryModeDisabled || openSpecs[0].NativeSessionID != "" {
		t.Fatalf("unexpected initial OpenThread spec: %+v", openSpecs[0])
	}
	if openSpecs[1].MemoryMode != MemoryModeDisabled || openSpecs[1].NativeSessionID != "thr_"+wDis.ID {
		t.Fatalf("expected disabled MemoryMode and original NativeSessionID on reopen, got %+v", openSpecs[1])
	}
}

func TestWorkerMemoryModeDeepSeekAndLegacy(t *testing.T) {
	var mu sync.Mutex
	var codexSpecs, dshSpecs []ThreadOpenSpec
	codexFA := &fakeAdapter{
		openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
			mu.Lock()
			codexSpecs = append(codexSpecs, spec)
			mu.Unlock()
			return ThreadHandle{Key: spec.WorkerID + ":thr", NativeSessionID: "thr"}, nil
		},
	}
	dshFA := &fakeAdapter{
		openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
			mu.Lock()
			dshSpecs = append(dshSpecs, spec)
			mu.Unlock()
			return ThreadHandle{Key: spec.WorkerID + ":dsh", NativeSessionID: "dsh"}, nil
		},
	}
	svc, _, ws := setupMultiHarnessMemoryService(t, codexFA, dshFA)

	if _, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		Alias:         "explicit-empty",
		MemoryMode:    "",
		MemoryModeSet: true,
	}); err == nil || !strings.Contains(err.Error(), "invalid_parameters") {
		t.Fatalf("expected explicit empty MemoryMode rejected, got %v", err)
	}

	wDsh, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessDeepSeek,
		WorkspaceRoot: ws.RootPath,
		Alias:         "dsh-dis",
		MemoryMode:    MemoryModeDisabled,
		MemoryModeSet: true,
	})
	if err != nil || wDsh.MemoryMode != MemoryModeDisabled {
		t.Fatalf("expected deepseek disabled accepted, got w=%+v err=%v", wDsh, err)
	}

	wDef, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		Alias:         "codex-def",
	})
	if err != nil || wDef.MemoryMode != MemoryModeDefault {
		t.Fatalf("expected default memory_mode, got w=%+v err=%v", wDef, err)
	}
	legacyW := wDef
	legacyW.ID = "wkr_legacy_mem"
	legacyW.Alias = "legacy-mem"
	legacyW.MemoryMode = ""
	if err := svc.store.SaveWorker(legacyW); err != nil {
		t.Fatal(err)
	}

	for _, wid := range []string{wDsh.ID, legacyW.ID} {
		tr, err := svc.Send(context.Background(), SendInput{OperationID: "op_" + wid, WorkerID: wid, Prompt: "check"})
		if err != nil {
			t.Fatal(err)
		}
		if res, _, _, err := svc.Wait(context.Background(), tr.ID, ws.ID, 5*time.Second); err != nil || res.State != TurnCompleted {
			t.Fatalf("wait %s: state=%s err=%v", wid, res.State, err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(dshSpecs) != 1 || dshSpecs[0].MemoryMode != MemoryModeDisabled {
		t.Fatalf("expected dsh disabled pass-through, got %+v", dshSpecs)
	}
	if len(codexSpecs) != 1 || codexSpecs[0].MemoryMode != "" {
		t.Fatalf("expected legacy empty MemoryMode preserved, got %+v", codexSpecs)
	}
}

func spawnFakeCodexMemoryProc(t *testing.T, recordArgs *[][]string, startParams *[]map[string]any, mu *sync.Mutex) spawnProcessFunc {
	t.Helper()
	return func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
		mu.Lock()
		*recordArgs = append(*recordArgs, append([]string(nil), args...))
		mu.Unlock()
		p := newPipeFakeProc()
		go func() {
			defer p.finish()
			sc := bufio.NewScanner(p.inR)
			for sc.Scan() {
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params map[string]any  `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil || len(req.ID) == 0 {
					continue
				}
				switch req.Method {
				case "initialize":
					writeJSONLine(p.outW, map[string]any{"id": req.ID, "result": map[string]any{}})
				case "thread/start":
					mu.Lock()
					*startParams = append(*startParams, req.Params)
					mu.Unlock()
					writeJSONLine(p.outW, map[string]any{"id": req.ID, "result": map[string]any{"thread": map[string]any{"id": "thr_mem_1"}}})
				case "thread/resume":
					writeJSONLine(p.outW, map[string]any{"id": req.ID, "result": map[string]any{"thread": map[string]any{"id": "thr_mem_1"}}})
				}
			}
		}()
		return p, nil
	}
}

func TestCodexAdapterMemoryModeArgsAndThreadStart(t *testing.T) {
	defaultArgs := buildCodexAppServerArgs(ThreadOpenSpec{MemoryMode: MemoryModeDefault})
	if len(defaultArgs) != 3 || slices.Contains(defaultArgs, "features.memories=false") {
		t.Fatalf("unexpected default codex args: %v", defaultArgs)
	}
	disabledArgs := buildCodexAppServerArgs(ThreadOpenSpec{MemoryMode: MemoryModeDisabled})
	for _, want := range []string{"features.memories=false", "memories.use_memories=false", "memories.generate_memories=false"} {
		if !slices.Contains(disabledArgs, want) {
			t.Fatalf("expected %q in disabled codex args: %v", want, disabledArgs)
		}
	}

	var mu sync.Mutex
	var gotArgs [][]string
	var startParams []map[string]any
	adapter := &CodexAdapter{spawn: spawnFakeCodexMemoryProc(t, &gotArgs, &startParams, &mu)}

	h1, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "w_mem_1", Executable: "codex.exe", WorkspaceRoot: t.TempDir(),
		AccessMode: harnesses.AccessReadOnly, MemoryMode: MemoryModeDisabled,
	})
	if err != nil {
		t.Fatalf("OpenThread fresh disabled: %v", err)
	}
	_ = adapter.CloseThread(h1)

	h2, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "w_mem_1", Executable: "codex.exe", WorkspaceRoot: t.TempDir(),
		AccessMode: harnesses.AccessReadOnly, MemoryMode: MemoryModeDisabled, NativeSessionID: h1.NativeSessionID,
	})
	if err != nil {
		t.Fatalf("OpenThread resume disabled: %v", err)
	}
	_ = adapter.CloseThread(h2)

	h3, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "w_mem_2", Executable: "codex.exe", WorkspaceRoot: t.TempDir(),
		AccessMode: harnesses.AccessReadOnly, MemoryMode: MemoryModeDefault,
	})
	if err != nil {
		t.Fatalf("OpenThread fresh default: %v", err)
	}
	_ = adapter.CloseThread(h3)

	mu.Lock()
	defer mu.Unlock()
	if len(gotArgs) != 3 || !slices.Contains(gotArgs[0], "features.memories=false") || !slices.Contains(gotArgs[1], "features.memories=false") {
		t.Fatalf("expected disabled memory flags on fresh and resume spawns: %v", gotArgs)
	}
	if slices.Contains(gotArgs[2], "features.memories=false") {
		t.Fatalf("default spawn must not include disabled memory flags: %v", gotArgs[2])
	}
	if len(startParams) == 0 {
		t.Fatal("expected thread/start params recorded")
	}
	if _, hasEphemeral := startParams[0]["ephemeral"]; hasEphemeral {
		t.Fatalf("thread/start must not set ephemeral (breaks resume)")
	}
}

func TestClaudeAdapterMemoryModeArgs(t *testing.T) {
	defArgs := buildClaudeArgs(ThreadOpenSpec{AccessMode: harnesses.AccessReadOnly, MemoryMode: MemoryModeDefault}, "11111111-1111-4111-8111-111111111111", false, "", "")
	if slices.Contains(defArgs, "--settings") {
		t.Fatalf("default memory_mode must not pass --settings: %v", defArgs)
	}
	disArgs := buildClaudeArgs(ThreadOpenSpec{AccessMode: harnesses.AccessReadOnly, MemoryMode: MemoryModeDisabled}, "11111111-1111-4111-8111-111111111111", false, "", "")
	if !strings.Contains(strings.Join(disArgs, " "), `--settings {"autoMemoryEnabled":false}`) {
		t.Fatalf("disabled memory_mode missing --settings autoMemoryEnabled=false: %v", disArgs)
	}
	for _, forbid := range []string{"--bare", "--safe-mode", "--restricted", "--no-session-persistence"} {
		if slices.Contains(disArgs, forbid) {
			t.Fatalf("disabled memory_mode must not pass %s: %v", forbid, disArgs)
		}
	}
}

func spawnFakeClaudeMemoryProc(spawnArgs, spawnEnvs *[][]string, mu *sync.Mutex) spawnProcessFunc {
	return func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
		mu.Lock()
		*spawnArgs = append(*spawnArgs, append([]string(nil), args...))
		*spawnEnvs = append(*spawnEnvs, append([]string(nil), env...))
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
						"type":     "control_response",
						"response": map[string]any{"subtype": "success", "request_id": reqID, "response": map[string]any{}},
					})
				case "user":
					writeJSONLine(p.outW, map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "OK"})
				}
			}
		}()
		return p, nil
	}
}

func TestClaudeAdapterMemoryModeEnvAndRespawn(t *testing.T) {
	t.Setenv("CLAUDE_CODE_DISABLE_AUTO_MEMORY", "0")

	var mu sync.Mutex
	var spawnArgs, spawnEnvs [][]string
	adapter := &ClaudeAdapter{spawn: spawnFakeClaudeMemoryProc(&spawnArgs, &spawnEnvs, &mu)}

	hDis, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "w_cl_dis", Executable: "claude.exe", WorkspaceRoot: t.TempDir(),
		AccessMode: harnesses.AccessReadOnly, MemoryMode: MemoryModeDisabled, Model: "claude-sonnet",
	})
	if err != nil {
		t.Fatalf("OpenThread disabled: %v", err)
	}
	_, done1, err := adapter.StartTurn(context.Background(), hDis, TurnStartSpec{Prompt: "p1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-done1
	_, done2, err := adapter.StartTurn(context.Background(), hDis, TurnStartSpec{Prompt: "p2", Model: "claude-opus"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-done2
	_ = adapter.CloseThread(hDis)

	hDef, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "w_cl_def", Executable: "claude.exe", WorkspaceRoot: t.TempDir(),
		AccessMode: harnesses.AccessReadOnly, MemoryMode: MemoryModeDefault,
	})
	if err != nil {
		t.Fatalf("OpenThread default: %v", err)
	}
	_ = adapter.CloseThread(hDef)

	mu.Lock()
	defer mu.Unlock()
	if len(spawnArgs) != 3 {
		t.Fatalf("expected 3 spawns, got %d", len(spawnArgs))
	}
	for _, idx := range []int{0, 1} {
		if !strings.Contains(strings.Join(spawnArgs[idx], " "), `--settings {"autoMemoryEnabled":false}`) {
			t.Fatalf("disabled spawn %d missing --settings: %v", idx, spawnArgs[idx])
		}
		if runtime.GOOS == "windows" {
			assertEnvKeyValue(t, spawnEnvs[idx], "CLAUDE_CODE_DISABLE_AUTO_MEMORY", "1")
		}
	}
	if !slices.Contains(spawnArgs[1], "--resume") {
		t.Fatalf("expected --resume on model respawn: %v", spawnArgs[1])
	}
	if slices.Contains(spawnArgs[2], "--settings") {
		t.Fatalf("default spawn must not pass --settings: %v", spawnArgs[2])
	}
	if runtime.GOOS == "windows" {
		assertEnvKeyAbsentOrNot(t, spawnEnvs[2], "CLAUDE_CODE_DISABLE_AUTO_MEMORY", "1")
	}
}

func TestDeepSeekAdapterMemoryModeNoOp(t *testing.T) {
	var mu sync.Mutex
	var gotArgs, gotEnv []string
	var mcpEmpty bool
	adapter := &DeepSeekAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			mu.Lock()
			gotArgs = append([]string(nil), args...)
			gotEnv = append([]string(nil), env...)
			mu.Unlock()
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					var msg struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
						Params map[string]any  `json:"params"`
					}
					if json.Unmarshal(sc.Bytes(), &msg) != nil {
						continue
					}
					switch msg.Method {
					case "initialize":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
					case "session/new":
						if ms, ok := msg.Params["mcpServers"].([]any); ok && len(ms) == 0 {
							mu.Lock()
							mcpEmpty = true
							mu.Unlock()
						}
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": "dsh-noop-1"}})
					}
				}
			}()
			return p, nil
		},
	}

	h, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
		WorkerID: "w_dsh_noop", Executable: "dsh.cmd", WorkspaceRoot: t.TempDir(),
		AccessMode: harnesses.AccessReadOnly, MemoryMode: MemoryModeDisabled,
	})
	if err != nil {
		t.Fatalf("OpenThread deepseek disabled memory: %v", err)
	}
	_ = adapter.CloseThread(h)

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(gotArgs, []string{"--profile", "acp"}) {
		t.Fatalf("unexpected deepseek args: %v", gotArgs)
	}
	if !mcpEmpty {
		t.Fatal("expected mcpServers: []")
	}
	if runtime.GOOS == "windows" {
		assertEnvKeyValue(t, gotEnv, "DSH_PERMISSION_MODE", "read-only")
	}
}
