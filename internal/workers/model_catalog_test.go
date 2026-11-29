package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type fakeProbeProc struct {
	inR  *io.PipeReader
	inW  *io.PipeWriter
	outR *io.PipeReader
	outW *io.PipeWriter
	errR *io.PipeReader
	errW *io.PipeWriter

	done      chan struct{}
	killOnce  sync.Once
	killErr   error
	killCount atomic.Int32
	onKill    func()
}

func newFakeProbeProc(onKill func()) *fakeProbeProc {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	return &fakeProbeProc{
		inR:    inR,
		inW:    inW,
		outR:   outR,
		outW:   outW,
		errR:   errR,
		errW:   errW,
		done:   make(chan struct{}),
		onKill: onKill,
	}
}

func (p *fakeProbeProc) Stdin() io.WriteCloser { return p.inW }
func (p *fakeProbeProc) Stdout() io.ReadCloser { return p.outR }
func (p *fakeProbeProc) Stderr() io.ReadCloser { return p.errR }
func (p *fakeProbeProc) Done() <-chan struct{} { return p.done }
func (p *fakeProbeProc) Kill() error {
	p.killCount.Add(1)
	p.killOnce.Do(func() {
		if p.onKill != nil {
			p.onKill()
		}
		_ = p.inW.Close()
		_ = p.inR.Close()
		_ = p.outW.Close()
		_ = p.errW.Close()
		close(p.done)
	})
	return p.killErr
}

func setupModelCatalogHarnessEnv(t *testing.T, codexAdmit, claudeAdmit spawnWithAdmitFunc) (*Service, *harnesses.Service, string, string) {
	t.Helper()
	home := t.TempDir()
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
	fakeClaude := filepath.Join(home, "claude.exe")
	fakeDsh := filepath.Join(home, "dsh.cmd")
	_ = os.WriteFile(fakeCodex, []byte("codex-bin"), 0600)
	_ = os.WriteFile(fakeClaude, []byte("claude-bin"), 0600)
	_ = os.WriteFile(fakeDsh, []byte("dsh-bin"), 0600)

	tr := true
	for id, exe := range map[string]string{
		harnesses.HarnessCodex:      fakeCodex,
		harnesses.HarnessClaudeCode: fakeClaude,
		harnesses.HarnessDeepSeek:   fakeDsh,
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
	ca := &CodexAdapter{spawn: defaultSpawnWorkerProcess, spawnAdmit: codexAdmit}
	cl := &ClaudeAdapter{spawn: defaultSpawnWorkerProcess, spawnAdmit: claudeAdmit}
	svc, err := NewService(home, hs, ca, cl, NewDeepSeekAdapter())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	return svc, hs, fakeCodex, fakeClaude
}

func TestCodexProbeModelsIsolationPaginationAndLastPageTruncation(t *testing.T) {
	var seenArgs []string
	var seenMethods []string
	var sawRefreshTokenFalse bool

	codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		seenArgs = append([]string(nil), args...)
		proc := newFakeProbeProc(nil)
		if admit != nil {
			if err := admit(proc, func() error { return nil }); err != nil {
				_ = proc.Kill()
				return nil, err
			}
		}
		go func() {
			defer proc.Kill()
			sc := bufio.NewScanner(proc.inR)
			sc.Buffer(make([]byte, 64<<10), 2<<20)
			for sc.Scan() {
				var req struct {
					ID     *int64          `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					continue
				}
				seenMethods = append(seenMethods, req.Method)
				if req.ID == nil {
					continue
				}
				switch req.Method {
				case "initialize":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0 (Windows)\"}}\n", *req.ID)
				case "account/read":
					var ap struct {
						RefreshToken *bool `json:"refreshToken"`
					}
					if json.Unmarshal(req.Params, &ap) == nil && ap.RefreshToken != nil && !*ap.RefreshToken {
						sawRefreshTokenFalse = true
					}
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":true,\"account\":{\"type\":\"chatgpt\",\"email\":\"secret@example.com\"}}}\n", *req.ID)
				case "model/list":
					var mp struct {
						Cursor string `json:"cursor"`
					}
					_ = json.Unmarshal(req.Params, &mp)
					if mp.Cursor == "" {
						items := make([]map[string]any, 0, 250)
						for i := 0; i < 250; i++ {
							items = append(items, map[string]any{
								"id":                        fmt.Sprintf("id-%d", i),
								"model":                     fmt.Sprintf("gpt-m-%d", i),
								"displayName":               fmt.Sprintf("Model %d", i),
								"description":               "ok",
								"hidden":                    false,
								"isDefault":                 i == 0,
								"defaultReasoningEffort":    "high",
								"supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "low"}, {"reasoningEffort": "high"}},
							})
						}
						b, _ := json.Marshal(map[string]any{"id": *req.ID, "result": map[string]any{"data": items, "nextCursor": "p2"}})
						_, _ = proc.outW.Write(append(b, '\n'))
					} else {
						// Last page returns 10 items (total 260 > 256 cap) with nextCursor == null!
						items := make([]map[string]any, 0, 10)
						for i := 250; i < 260; i++ {
							items = append(items, map[string]any{
								"id":                        fmt.Sprintf("id-%d", i),
								"model":                     fmt.Sprintf("gpt-m-%d", i),
								"displayName":               fmt.Sprintf("Model %d", i),
								"hidden":                    true,
								"isDefault":                 false,
								"defaultReasoningEffort":    "medium",
								"supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "medium"}},
							})
						}
						b, _ := json.Marshal(map[string]any{"id": *req.ID, "result": map[string]any{"data": items, "nextCursor": nil}})
						_, _ = proc.outW.Write(append(b, '\n'))
					}
				}
			}
		}()
		return proc, nil
	}

	svc, _, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
	cat, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, IncludeHidden: true})
	if err != nil {
		t.Fatalf("ListHarnessModels failed: %v", err)
	}
	if !sawRefreshTokenFalse {
		t.Fatal("expected Codex account/read to pass refreshToken=false")
	}
	for _, forbidden := range []string{"config/read", "thread/start", "turn/start"} {
		if slices.Contains(seenMethods, forbidden) {
			t.Fatalf("forbidden Codex method called during read-only probe: %s", forbidden)
		}
	}
	if !slices.Contains(seenArgs, "hooks") || !slices.Contains(seenArgs, "plugins") || !slices.Contains(seenArgs, "apps") {
		t.Fatalf("expected Codex probe to disable hooks/plugins/apps, got %v", seenArgs)
	}
	if cat.Version != "0.171.0" || cat.DefaultModel != "gpt-m-0" || cat.DefaultModelSource != "catalog_default" {
		t.Fatalf("unexpected codex catalog metadata: %+v", cat)
	}
	if !cat.UpstreamTruncated || !cat.MayBeIncomplete || cat.TotalModels != 260 || len(cat.Models) != 256 {
		t.Fatalf("expected upstream_truncated=true, may_be_incomplete=true, total_models=260, len=256; got upTrunc=%v inc=%v total=%d len=%d",
			cat.UpstreamTruncated, cat.MayBeIncomplete, cat.TotalModels, len(cat.Models))
	}
	// Native id != model must NOT be injected into aliases blindly.
	if len(cat.Models[0].Aliases) != 0 {
		t.Fatalf("expected unconfirmed native id not in aliases, got %v", cat.Models[0].Aliases)
	}
}

func TestCodexUnknownCursorLimitOmitsTotalModelsAndAccountLoginRequiredEvictsCache(t *testing.T) {
	var loggedOut atomic.Bool
	codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		if admit != nil {
			if err := admit(proc, func() error { return nil }); err != nil {
				_ = proc.Kill()
				return nil, err
			}
		}
		go func() {
			defer proc.Kill()
			sc := bufio.NewScanner(proc.inR)
			for sc.Scan() {
				var req struct {
					ID     *int64 `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
					continue
				}
				switch req.Method {
				case "initialize":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0\"}}\n", *req.ID)
				case "account/read":
					if loggedOut.Load() {
						_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":true,\"account\":null}}\n", *req.ID)
					} else {
						_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":true,\"account\":{\"type\":\"chatgpt\"}}}\n", *req.ID)
					}
				case "model/list":
					// 256 items with non-empty nextCursor -> unknown total -> TotalModels must be 0.
					items := make([]map[string]any, 0, 256)
					for i := 0; i < 256; i++ {
						items = append(items, map[string]any{"model": fmt.Sprintf("m-%d", i), "isDefault": i == 0})
					}
					b, _ := json.Marshal(map[string]any{"id": *req.ID, "result": map[string]any{"data": items, "nextCursor": "more"}})
					_, _ = proc.outW.Write(append(b, '\n'))
				}
			}
		}()
		return proc, nil
	}

	svc, _, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
	cat1, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, IncludeHidden: true})
	if err != nil {
		t.Fatalf("first probe failed: %v", err)
	}
	if !cat1.UpstreamTruncated || !cat1.MayBeIncomplete || cat1.TotalModels != 0 {
		t.Fatalf("expected unknown total omitted on non-empty cursor, got upTrunc=%v inc=%v total=%d", cat1.UpstreamTruncated, cat1.MayBeIncomplete, cat1.TotalModels)
	}

	// Verify cache hit before logout.
	cached, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, IncludeHidden: true})
	if err != nil || !cached.Cached {
		t.Fatalf("expected cached hit, got cached=%v err=%v", cached.Cached, err)
	}

	// Refresh after logout -> login_required and evicts old ready cache.
	loggedOut.Store(true)
	cat2, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, IncludeHidden: true, Refresh: true})
	if err != nil {
		t.Fatalf("login_required should return success envelope, got err=%v", err)
	}
	if cat2.Status != "login_required" || len(cat2.Models) != 0 {
		t.Fatalf("expected login_required with empty models, got %+v", cat2)
	}

	// Next non-refresh query must NOT resurrect evicted ready cache; probes again.
	cat3, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, IncludeHidden: true})
	if err != nil || cat3.Status != "login_required" || cat3.Cached {
		t.Fatalf("expected evicted cache to stay uncached login_required, got %+v err=%v", cat3, err)
	}
}

func TestClaudeProbeWhitelistStripsAccountPIIAndMapsErrors(t *testing.T) {
	var mode atomic.Int32 // 0=ok, 1=generic error, 2=unauthenticated
	var sawArgs []string
	claudeAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		sawArgs = append([]string(nil), args...)
		proc := newFakeProbeProc(nil)
		if admit != nil {
			if err := admit(proc, func() error { return nil }); err != nil {
				_ = proc.Kill()
				return nil, err
			}
		}
		go func() {
			defer proc.Kill()
			sc := bufio.NewScanner(proc.inR)
			for sc.Scan() {
				switch mode.Load() {
				case 1:
					_, _ = proc.outW.Write([]byte(`{"type":"control_response","response":{"subtype":"error","request_id":"ctrl_probe_1","error":"invalid settings flag xyz"}}` + "\n"))
				case 2:
					_, _ = proc.outW.Write([]byte(`{"type":"control_response","response":{"subtype":"error","request_id":"ctrl_probe_1","error":"Not logged in · Please run /login"}}` + "\n"))
				default:
					_, _ = proc.outW.Write([]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"ctrl_probe_1","response":{"claude_code_version":"2.1.330","account":{"email":"private-pii@example.com","token":"secret-tok"},"models":[{"value":"default","resolvedModel":"anthropic/claude-opus-5.5","displayName":"Default","supportsEffort":true,"supportedEffortLevels":["low","high"]},{"value":"haiku","resolvedModel":"anthropic/claude-haiku-5.5","displayName":"Haiku","supportsEffort":true,"supportedEffortLevels":["low","medium"]}]}}}` + "\n"))
				}
			}
		}()
		return proc, nil
	}

	svc, _, _, _ := setupModelCatalogHarnessEnv(t, nil, claudeAdmit)
	cat, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode})
	if err != nil {
		t.Fatalf("claude probe failed: %v", err)
	}
	rawJSON, _ := json.Marshal(cat)
	if strings.Contains(string(rawJSON), "private-pii@example.com") || strings.Contains(string(rawJSON), "secret-tok") {
		t.Fatalf("account PII leaked into catalog output: %s", string(rawJSON))
	}
	joined := strings.Join(sawArgs, " ")
	if !strings.Contains(joined, `"disableAllHooks":true`) || !strings.Contains(joined, "--disable-slash-commands") || strings.Contains(joined, "--restricted") {
		t.Fatalf("unexpected claude isolation args: %s", joined)
	}
	if cat.Version != "2.1.330" || cat.DefaultModel != "anthropic/claude-opus-5.5" || cat.DefaultModelSource != "native_alias" || !cat.MayBeIncomplete {
		t.Fatalf("unexpected claude catalog metadata: %+v", cat)
	}
	if len(cat.Models) != 2 || !cat.Models[0].IsDefaultAlias || cat.Models[1].ID != "haiku" || !slices.Contains(cat.Models[1].Aliases, "anthropic/claude-haiku-5.5") {
		t.Fatalf("unexpected claude models: %+v", cat.Models)
	}

	// Generic control_response error must map to probe_failed, NOT login_required.
	mode.Store(1)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode, Refresh: true}); err == nil {
		t.Fatal("expected generic claude error to fail with probe_failed")
	} else if ae, ok := err.(*automation.Error); !ok || ae.Code != "probe_failed" || strings.Contains(ae.Message, "invalid settings flag") {
		t.Fatalf("expected sanitized probe_failed, got %+v", err)
	}

	// Explicit unauthenticated message maps to login_required.
	mode.Store(2)
	catLogin, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode, Refresh: true})
	if err != nil || catLogin.Status != "login_required" {
		t.Fatalf("expected login_required, got cat=%+v err=%v", catLogin, err)
	}
}

func TestFitModelCatalogBudgetNeverTruncatesIDsAndClearsOversizedDefault(t *testing.T) {
	hugeID := "huge-default-" + strings.Repeat("x", maxModelCatalogJSONBytes+1024)
	cat := HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Status:                 "ready",
		DefaultModel:           hugeID,
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		Models: []HarnessModelInfo{
			{ID: hugeID, IsDefault: true, Description: "oversized default"},
			{ID: "gpt-safe-1", Description: strings.Repeat("d", 100)},
			{ID: "gpt-safe-2", Hidden: true},
		},
		NextStep: "Use listed id.",
	}
	trimmed := fitModelCatalogBudget(cat)
	b, _ := json.Marshal(trimmed)
	if len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("trimmed catalog still exceeds 44 KiB: %d", len(b))
	}
	if !trimmed.Truncated {
		t.Fatal("expected Truncated=true")
	}
	if trimmed.DefaultModel != "" || trimmed.DefaultModelSource != "" || trimmed.DefaultReasoningEffort != "" {
		t.Fatalf("expected top-level default metadata cleared when oversized default entry is dropped: %+v", trimmed)
	}
	for _, m := range trimmed.Models {
		if m.ID != "gpt-safe-1" && m.ID != "gpt-safe-2" {
			t.Fatalf("unexpected or truncated id kept: %q", m.ID)
		}
	}
}

func TestModelCatalogSingleflightAndCrossViewFIFO(t *testing.T) {
	var launches atomic.Int32
	gate := make(chan struct{})
	codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		launches.Add(1)
		proc := newFakeProbeProc(nil)
		if admit != nil {
			if err := admit(proc, func() error { return nil }); err != nil {
				_ = proc.Kill()
				return nil, err
			}
		}
		go func() {
			defer proc.Kill()
			sc := bufio.NewScanner(proc.inR)
			for sc.Scan() {
				var req struct {
					ID     *int64 `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
					continue
				}
				switch req.Method {
				case "initialize":
					<-gate
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0\"}}\n", *req.ID)
				case "account/read":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":false}}\n", *req.ID)
				case "model/list":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"data\":[{\"model\":\"gpt-6.2-sol\",\"isDefault\":true}],\"nextCursor\":null}}\n", *req.ID)
				}
			}
		}()
		return proc, nil
	}

	svc, _, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
	ctx1, cancel1 := context.WithCancel(context.Background())
	errCh1 := make(chan error, 1)
	errCh2 := make(chan error, 1)
	errChHidden := make(chan error, 1)

	go func() {
		_, err := svc.ListHarnessModels(ctx1, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		errCh1 <- err
	}()
	go func() {
		_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		errCh2 <- err
	}()
	// Cross-view request (include_hidden=true) must queue on per-harness FIFO slot rather than failing capacity!
	go func() {
		_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, IncludeHidden: true})
		errChHidden <- err
	}()

	time.Sleep(40 * time.Millisecond)
	cancel1() // Cancelling caller 1 must not abort shared probe for caller 2 or queued hidden view!
	if err := <-errCh1; err == nil {
		t.Fatal("expected cancelled caller 1 to fail")
	}
	close(gate)
	if err := <-errCh2; err != nil {
		t.Fatalf("caller 2 failed after caller 1 cancel: %v", err)
	}
	if err := <-errChHidden; err != nil {
		t.Fatalf("cross-view include_hidden failed instead of FIFO queuing: %v", err)
	}
	if got := launches.Load(); got != 2 {
		t.Fatalf("expected 1 singleflight probe for visible + 1 queued probe for hidden = 2 launches, got %d", got)
	}
}

func TestModelCatalogUnconfirmedStopNotCached(t *testing.T) {
	codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		proc.killErr = ErrProcessStopUnconfirmed
		if admit != nil {
			if err := admit(proc, func() error { return nil }); err != nil {
				return nil, err
			}
		}
		go func() {
			sc := bufio.NewScanner(proc.inR)
			for sc.Scan() {
				var req struct {
					ID     *int64 `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
					continue
				}
				switch req.Method {
				case "initialize":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0\"}}\n", *req.ID)
				case "account/read":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":false}}\n", *req.ID)
				case "model/list":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"data\":[{\"model\":\"gpt-6.2-sol\",\"isDefault\":true}],\"nextCursor\":null}}\n", *req.ID)
					return
				}
			}
		}()
		return proc, nil
	}

	svc, _, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
	_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
	if err == nil {
		t.Fatal("expected error when Kill returns ErrProcessStopUnconfirmed")
	}
	svc.mu.Lock()
	cacheLen := len(svc.modelCache)
	svc.mu.Unlock()
	if cacheLen != 0 {
		t.Fatalf("unconfirmed stop must not cache result, cacheLen=%d", cacheLen)
	}
}

func TestModelCatalogUpdatePolicyThreeWindows(t *testing.T) {
	// Window 1: Revocation while child is suspended in AdmitResume -> child never resumes!
	t.Run("suspended_revocation_blocks_resume", func(t *testing.T) {
		enteredAdmit := make(chan struct{})
		releaseAdmit := make(chan struct{})
		var resumed atomic.Bool
		codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
			proc := newFakeProbeProc(nil)
			close(enteredAdmit)
			<-releaseAdmit
			if err := admit(proc, func() error {
				resumed.Store(true)
				return nil
			}); err != nil {
				_ = proc.Kill()
				return nil, err
			}
			return proc, nil
		}
		svc, hs, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
		errCh := make(chan error, 1)
		go func() {
			_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
			errCh <- err
		}()
		<-enteredAdmit
		fl := false
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &fl}); err != nil {
			t.Fatal(err)
		}
		close(releaseAdmit)
		if err := <-errCh; err == nil {
			t.Fatal("expected error when revoked while suspended")
		}
		if resumed.Load() {
			t.Fatal("process resumed despite revocation in AdmitResume")
		}
	})

	// Window 2: Hung stdin write unblocked quickly by BeginStop/Close async Kill!
	t.Run("blocked_stdin_unblocked_by_shutdown", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("managed process kill-on-close check runs on Windows")
		}
		writingStarted := make(chan struct{})
		codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
			proc := newFakeProbeProc(nil)
			if err := admit(proc, func() error { return nil }); err != nil {
				_ = proc.Kill()
				return nil, err
			}
			// Never read proc.inR so proc.inW.Write blocks synchronously until Kill closes it!
			close(writingStarted)
			return proc, nil
		}
		svc, _, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
		errCh := make(chan error, 1)
		go func() {
			_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
			errCh <- err
		}()
		<-writingStarted
		time.Sleep(20 * time.Millisecond)

		start := time.Now()
		if !svc.BeginStop(true, nil) {
			t.Fatal("BeginStop should succeed")
		}
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := svc.Close(closeCtx); err != nil {
			t.Fatalf("Close timed out or failed: %v", err)
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("shutdown took too long unblocking stdin write: %v", time.Since(start))
		}
		if err := <-errCh; err == nil {
			t.Fatal("expected aborted probe error on shutdown")
		}
	})

	// Window 3: Held OnRevokeWorker callback + rapid disable/re-enable while new-epoch probe IS actively running ->
	// old-epoch probe discarded, and releasing the held revoke callback must NOT kill the actively running new-epoch probe or evict its cache!
	t.Run("held_revoke_callback_and_rapid_reenable", func(t *testing.T) {
		oldProbeStarted := make(chan struct{})
		oldProbeCanReply := make(chan struct{})
		newProbeInFlight := make(chan struct{})
		newProbeCanReply := make(chan struct{})
		var probeSeq atomic.Int32

		codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
			seq := probeSeq.Add(1)
			proc := newFakeProbeProc(nil)
			if err := admit(proc, func() error { return nil }); err != nil {
				_ = proc.Kill()
				return nil, err
			}
			go func() {
				defer proc.Kill()
				sc := bufio.NewScanner(proc.inR)
				for sc.Scan() {
					var req struct {
						ID     *int64 `json:"id"`
						Method string `json:"method"`
					}
					if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
						continue
					}
					switch req.Method {
					case "initialize":
						if seq == 1 {
							close(oldProbeStarted)
							<-oldProbeCanReply
						} else if seq == 2 {
							close(newProbeInFlight)
							<-newProbeCanReply
						}
						_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0\"}}\n", *req.ID)
					case "account/read":
						_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":false}}\n", *req.ID)
					case "model/list":
						modelName := fmt.Sprintf("model-seq-%d", seq)
						_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"data\":[{\"model\":%q,\"isDefault\":true}],\"nextCursor\":null}}\n", *req.ID, modelName)
					}
				}
			}()
			return proc, nil
		}

		svc, hs, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
		revokeEntered := make(chan struct{})
		revokeRelease := make(chan struct{})
		origRevoke := hs.OnRevokeWorker
		hs.OnRevokeWorker = func(id string) {
			close(revokeEntered)
			<-revokeRelease
			origRevoke(id)
		}

		oldErrCh := make(chan error, 1)
		go func() {
			_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
			oldErrCh <- err
		}()
		<-oldProbeStarted

		// Disable (blocks inside held OnRevokeWorker callback), then rapidly re-enable from another goroutine.
		fl := false
		tr := true
		disableDone := make(chan error, 1)
		go func() {
			_, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &fl})
			disableDone <- err
		}()
		<-revokeEntered
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &tr}); err != nil {
			t.Fatalf("re-enable failed: %v", err)
		}
		// Let old probe finish & attempt publish BEFORE revoke callback releases.
		close(oldProbeCanReply)
		if err := <-oldErrCh; err == nil {
			t.Fatal("expected late old-epoch probe to be rejected instead of publishing")
		}

		// Launch new-epoch probe AND pause it mid-flight, THEN release the delayed revoke callback!
		newResCh := make(chan struct {
			cat HarnessModelCatalog
			err error
		}, 1)
		go func() {
			c, e := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
			newResCh <- struct {
				cat HarnessModelCatalog
				err error
			}{cat: c, err: e}
		}()
		<-newProbeInFlight
		close(revokeRelease)
		if dErr := <-disableDone; dErr != nil {
			t.Fatal(dErr)
		}
		close(newProbeCanReply)
		res := <-newResCh
		if res.err != nil {
			t.Fatalf("actively running new-epoch probe was wrongly killed by delayed revoke: %v", res.err)
		}
		if res.cat.DefaultModel != "model-seq-2" {
			t.Fatalf("expected new-epoch model-seq-2, got %q", res.cat.DefaultModel)
		}
		// Calling RevokeWorkerHarness directly while enabled at current epoch must also keep new-epoch cache intact.
		svc.RevokeWorkerHarness(harnesses.HarnessCodex)
		cachedCat, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		if err != nil || !cachedCat.Cached || cachedCat.DefaultModel != "model-seq-2" {
			t.Fatalf("expected re-enabled epoch cache preserved across stale RevokeWorkerHarness, got cat=%+v err=%v", cachedCat, err)
		}
	})
}
