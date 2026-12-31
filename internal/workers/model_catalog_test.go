package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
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
						// Keep the page-count boundary independent of the response byte limit.
						items[0]["serviceTiers"] = []map[string]any{{"id": "priority", "name": "Fast"}}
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
	if got := cat.Models[0].SupportedServiceTiers; len(got) != 2 || got[0] != "standard" || got[1] != "fast" {
		t.Fatalf("unexpected speed options: %v", got)
	}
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
	} else if ae, ok := err.(*core.Error); !ok || ae.Code != "probe_failed" || strings.Contains(ae.Message, "invalid settings flag") {
		t.Fatalf("expected sanitized probe_failed, got %+v", err)
	}

	// Explicit unauthenticated message maps to login_required.
	mode.Store(2)
	catLogin, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode, Refresh: true})
	if err != nil || catLogin.Status != "login_required" {
		t.Fatalf("expected login_required, got cat=%+v err=%v", catLogin, err)
	}
}

func TestCodexAndClaudeStrictSchemaAndStderrOrdering(t *testing.T) {
	var acctPayload atomic.Value
	acctPayload.Store(`{"requiresOpenaiAuth":false}`)
	var initPayload atomic.Value
	initPayload.Store(`{"userAgent":"probe/0.171.0"}`)
	var listPayload atomic.Value
	listPayload.Store(`{"data":[{"model":"gpt-6.2-sol","isDefault":true}],"nextCursor":null}`)

	codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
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
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":%s}\n", *req.ID, initPayload.Load().(string))
				case "account/read":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":%s}\n", *req.ID, acctPayload.Load().(string))
				case "model/list":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":%s}\n", *req.ID, listPayload.Load().(string))
				}
			}
		}()
		return proc, nil
	}

	var claudeMode atomic.Value
	claudeMode.Store("missing_req_id")
	claudeAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		if err := admit(proc, func() error { return nil }); err != nil {
			_ = proc.Kill()
			return nil, err
		}
		go func() {
			sc := bufio.NewScanner(proc.inR)
			if sc.Scan() {
				switch claudeMode.Load().(string) {
				case "missing_req_id":
					_, _ = io.WriteString(proc.outW, `{"type":"control_response","response":{"subtype":"success","response":{"models":[{"value":"sonnet"}]}}}`+"\n")
					_ = proc.outW.Close()
				case "unknown_subtype":
					_, _ = io.WriteString(proc.outW, `{"type":"control_response","response":{"subtype":"weird","request_id":"ctrl_probe_1","response":{"models":[{"value":"sonnet"}]}}}`+"\n")
					_ = proc.outW.Close()
				case "missing_models":
					_, _ = io.WriteString(proc.outW, `{"type":"control_response","response":{"subtype":"success","request_id":"ctrl_probe_1","response":{"claude_code_version":"2.1.330"}}}`+"\n")
					_ = proc.outW.Close()
				case "delayed_stderr_login":
					_ = proc.outW.Close()
					time.Sleep(40 * time.Millisecond)
					_, _ = io.WriteString(proc.errW, "Please run /login\n")
					_ = proc.errW.Close()
				}
			}
			_ = proc.Kill()
		}()
		return proc, nil
	}

	svc, _, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, claudeAdmit)

	// Populate valid Codex cache first.
	cat, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
	if err != nil || cat.DefaultModel != "gpt-6.2-sol" {
		t.Fatalf("seed codex cache failed: %v", err)
	}
	// Missing account key in refresh -> must fail with probe_failed AND preserve existing cache!
	acctPayload.Store(`{"requiresOpenaiAuth":true}`)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true}); !isAutomationCode(err, "probe_failed") {
		t.Fatalf("expected probe_failed for missing account field, got %v", err)
	}
	cached, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
	if err != nil || !cached.Cached || cached.DefaultModel != "gpt-6.2-sol" {
		t.Fatalf("missing account parse error wrongly evicted valid cache: cat=%+v err=%v", cached, err)
	}
	// account:false -> probe_failed
	acctPayload.Store(`{"requiresOpenaiAuth":true,"account":false}`)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true}); !isAutomationCode(err, "probe_failed") {
		t.Fatalf("expected probe_failed for non-object account, got %v", err)
	}
	// Legacy id-only without confirmed dispatchable model field -> probe_failed.
	acctPayload.Store(`{"requiresOpenaiAuth":false}`)
	listPayload.Store(`{"data":[{"id":"native-only"}],"nextCursor":null}`)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true}); !isAutomationCode(err, "probe_failed") {
		t.Fatalf("expected probe_failed when only id is present without model, got %v", err)
	}
	// Empty model ID -> probe_failed
	listPayload.Store(`{"data":[{}],"nextCursor":null}`)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true}); !isAutomationCode(err, "probe_failed") {
		t.Fatalf("expected probe_failed for empty model ID, got %v", err)
	}
	// Null initialize result -> probe_failed
	initPayload.Store(`null`)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true}); !isAutomationCode(err, "probe_failed") {
		t.Fatalf("expected probe_failed for null initialize result, got %v", err)
	}

	// Claude checks
	for _, badMode := range []string{"missing_req_id", "unknown_subtype", "missing_models"} {
		claudeMode.Store(badMode)
		if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode, Refresh: true}); !isAutomationCode(err, "probe_failed") {
			t.Fatalf("claude mode %s expected probe_failed, got %v", badMode, err)
		}
	}
	claudeMode.Store("delayed_stderr_login")
	claudeLogin, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode, Refresh: true})
	if err != nil || claudeLogin.Status != "login_required" {
		t.Fatalf("expected login_required even when stderr flushes after stdout EOF, got cat=%+v err=%v", claudeLogin, err)
	}

	// Early stdin close before Write completes after stderr /login -> login_required.
	claudePreWriteAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		if err := admit(proc, func() error { return nil }); err != nil {
			_ = proc.Kill()
			return nil, err
		}
		go func() {
			_, _ = io.WriteString(proc.errW, "Please run /login\n")
			_ = proc.errW.Close()
			_ = proc.inR.Close()
			_ = proc.outW.Close()
		}()
		return proc, nil
	}
	svcPreWrite, _, _, _ := setupModelCatalogHarnessEnv(t, nil, claudePreWriteAdmit)
	preWriteCat, err := svcPreWrite.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode})
	if err != nil || preWriteCat.Status != "login_required" {
		t.Fatalf("expected login_required on early stdin close with stderr auth marker, got cat=%+v err=%v", preWriteCat, err)
	}
}

func isAutomationCode(err error, code string) bool {
	var ae *core.Error
	return errors.As(err, &ae) && ae.Code == code
}
