package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (a *CodexAdapter) ProbeModels(ctx context.Context, spec ModelProbeSpec) (HarnessModelCatalog, error) {
	if strings.TrimSpace(spec.Executable) == "" {
		return HarnessModelCatalog{}, errors.New("codex executable not found")
	}
	tmpDir, err := createIsolatedProbeDir("asterhand-codex-probe-")
	if err != nil {
		return HarnessModelCatalog{}, fmt.Errorf("create codex probe dir: %w", err)
	}
	defer removeTempDirWithRetry(tmpDir)

	args := buildCodexModelProbeArgs()
	proc, err := a.spawnProbeProcess(spec, args, tmpDir)
	if err != nil {
		return HarnessModelCatalog{}, err
	}

	go func() {
		_, _ = io.Copy(io.Discard, proc.Stderr())
	}()

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = proc.Kill()
		case <-stopWatch:
		}
	}()

	rpc := newCodexProbeRPC(proc)
	go rpc.readLoop()

	cat, probeErr := runCodexModelProbeProtocol(ctx, rpc, spec.IncludeHidden)
	close(stopWatch)
	killErr := proc.Kill()
	if errors.Is(killErr, ErrProcessStopUnconfirmed) {
		return HarnessModelCatalog{}, fmt.Errorf("codex probe stop unconfirmed: %w", killErr)
	}
	if probeErr != nil {
		return HarnessModelCatalog{}, probeErr
	}
	return cat, nil
}

func (a *CodexAdapter) spawnProbeProcess(spec ModelProbeSpec, args []string, workdir string) (workerProcess, error) {
	env := sanitizedWorkerEnv()
	if a.spawnAdmit != nil {
		return a.spawnAdmit(spec.Executable, args, workdir, env, spec.AdmitResume)
	}
	if a.spawn != nil {
		mp, err := a.spawn(spec.Executable, args, workdir, env)
		if err != nil {
			return nil, err
		}
		if spec.AdmitResume != nil {
			if aErr := spec.AdmitResume(mp, func() error { return nil }); aErr != nil {
				_ = mp.Kill()
				return nil, aErr
			}
		}
		return mp, nil
	}
	return defaultSpawnWorkerProcessWithAdmit(spec.Executable, args, workdir, env, spec.AdmitResume)
}

func buildCodexModelProbeArgs() []string {
	return []string{
		"app-server",
		"--disable", "hooks",
		"--disable", "plugins",
		"--disable", "apps",
		"-c", `mcp_servers.asterhand={command='disabled',enabled=false}`,
		"-c", "features.memories=false",
	}
}

func runCodexModelProbeProtocol(ctx context.Context, rpc *codexProbeRPC, includeHidden bool) (HarnessModelCatalog, error) {
	initRaw, err := rpc.request(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "asterhand", "version": "1.0"},
		"capabilities": map[string]any{"experimentalApi": true},
	})
	if err != nil {
		return HarnessModelCatalog{}, fmt.Errorf("codex probe initialize failed: %w", err)
	}
	version, err := parseCodexInitializeResponse(initRaw)
	if err != nil {
		return HarnessModelCatalog{}, err
	}
	if err := rpc.notify("initialized", nil); err != nil {
		return HarnessModelCatalog{}, fmt.Errorf("codex probe initialized failed: %w", err)
	}

	acctRaw, err := rpc.request(ctx, "account/read", map[string]any{"refreshToken": false})
	if err != nil {
		return HarnessModelCatalog{}, fmt.Errorf("codex probe account/read failed: %w", err)
	}
	loggedIn, err := parseCodexAccountReadiness(acctRaw)
	if err != nil {
		return HarnessModelCatalog{}, err
	}
	if !loggedIn {
		return HarnessModelCatalog{
			HarnessID:       harnesses.HarnessCodex,
			Version:         version,
			Status:          "login_required",
			Message:         "Codex CLI is not signed in. Sign in to Codex natively on this machine, then retry.",
			MayBeIncomplete: true,
			Models:          []HarnessModelInfo{},
			NextStep:        "Ask the user to run `codex login` (or sign in inside Codex) on this machine, then call harnesses_models(harness_id=\"codex\", refresh=true).",
		}, nil
	}

	return collectCodexModels(ctx, rpc, version, includeHidden)
}

func collectCodexModels(ctx context.Context, rpc *codexProbeRPC, version string, includeHidden bool) (HarnessModelCatalog, error) {
	models := make([]HarnessModelInfo, 0, 16)
	var (
		cursor            string
		upstreamTruncated bool
		knownTotal        int
		haveExactTotal    bool
		defModel          string
		defEffort         string
	)
	for page := 0; page < maxModelProbePages; page++ {
		params := map[string]any{"includeHidden": includeHidden}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := rpc.request(ctx, "model/list", params)
		if err != nil {
			return HarnessModelCatalog{}, fmt.Errorf("codex probe model/list failed: %w", err)
		}
		parsed, err := parseCodexModelListPage(raw)
		if err != nil {
			return HarnessModelCatalog{}, err
		}
		for _, item := range parsed.Data {
			info, mErr := mapCodexModelInfo(item)
			if mErr != nil {
				return HarnessModelCatalog{}, mErr
			}
			if len(models) < maxModelProbeItems {
				models = append(models, info)
				if info.IsDefault && defModel == "" {
					defModel = info.ID
					defEffort = info.DefaultReasoningEffort
				}
			} else {
				upstreamTruncated = true
			}
			knownTotal++
		}
		if parsed.NextCursor == nil || strings.TrimSpace(*parsed.NextCursor) == "" {
			haveExactTotal = true
			cursor = ""
			break
		}
		cursor = strings.TrimSpace(*parsed.NextCursor)
		if page+1 == maxModelProbePages || len(models) >= maxModelProbeItems {
			upstreamTruncated = true
			break
		}
	}

	var warnings []string
	if upstreamTruncated {
		warnings = append(warnings, "Upstream Codex model list exceeded the 10-page / 256-model enumeration cap; some entries were omitted.")
	}
	mayBeIncomplete := !includeHidden || upstreamTruncated
	nextStep := "Pass any listed model id to workers_create(harness_id=\"codex\", model=...) or omit model to inherit Codex's native default."
	if !includeHidden {
		nextStep += " Pass include_hidden=true if you also need hidden models."
	}
	cat := HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Version:                version,
		Status:                 "ready",
		Source:                 "live_probe",
		DefaultModel:           defModel,
		DefaultReasoningEffort: defEffort,
		MayBeIncomplete:        mayBeIncomplete,
		UpstreamTruncated:      upstreamTruncated,
		Models:                 models,
		Warnings:               warnings,
		NextStep:               nextStep,
	}
	if defModel != "" {
		cat.DefaultModelSource = "catalog_default"
	}
	if haveExactTotal {
		cat.TotalModels = knownTotal
	}
	return cat, nil
}

type codexModelListPage struct {
	Data       []codexModelEntry `json:"data"`
	NextCursor *string           `json:"nextCursor"`
}

type codexModelEntry struct {
	ID                        string `json:"id"`
	Model                     string `json:"model"`
	DisplayName               string `json:"displayName"`
	Description               string `json:"description"`
	Hidden                    bool   `json:"hidden"`
	IsDefault                 bool   `json:"isDefault"`
	DefaultReasoningEffort    string `json:"defaultReasoningEffort"`
	SupportedReasoningEfforts []struct {
		ReasoningEffort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
}

func parseCodexModelListPage(raw json.RawMessage) (codexModelListPage, error) {
	var page codexModelListPage
	if err := json.Unmarshal(raw, &page); err != nil || page.Data == nil {
		return codexModelListPage{}, errors.New("invalid codex model/list response")
	}
	return page, nil
}

func mapCodexModelInfo(entry codexModelEntry) (HarnessModelInfo, error) {
	primary := strings.TrimSpace(entry.Model)
	if primary == "" {
		return HarnessModelInfo{}, errors.New("invalid codex model/list entry: missing model field")
	}
	var efforts []string
	for _, e := range entry.SupportedReasoningEfforts {
		if v := strings.ToLower(strings.TrimSpace(e.ReasoningEffort)); v != "" {
			efforts = append(efforts, v)
		}
	}
	return HarnessModelInfo{
		ID:                        primary,
		DisplayName:               strings.TrimSpace(entry.DisplayName),
		Description:               truncateModelCatalogText(entry.Description, maxModelDescBytes),
		IsDefault:                 entry.IsDefault,
		Hidden:                    entry.Hidden,
		ReasoningEffortsKnown:     true,
		DefaultReasoningEffort:    strings.ToLower(strings.TrimSpace(entry.DefaultReasoningEffort)),
		SupportedReasoningEfforts: efforts,
	}, nil
}

func parseCodexInitializeResponse(raw json.RawMessage) (string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return "", errors.New("invalid codex initialize response: expected object")
	}
	return parseCodexUserAgentVersion(raw), nil
}

func parseCodexUserAgentVersion(raw json.RawMessage) string {
	var res struct {
		UserAgent string `json:"userAgent"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return ""
	}
	fields := strings.Fields(res.UserAgent)
	if len(fields) == 0 {
		return ""
	}
	if slash := strings.IndexByte(fields[0], '/'); slash >= 0 && slash+1 < len(fields[0]) {
		return strings.TrimSpace(fields[0][slash+1:])
	}
	return ""
}

func parseCodexAccountReadiness(raw json.RawMessage) (bool, error) {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil || rawMap == nil {
		return false, errors.New("invalid codex account/read response")
	}
	reqRaw, ok := rawMap["requiresOpenaiAuth"]
	if !ok {
		return false, errors.New("invalid codex account/read response")
	}
	var requiresAuth *bool
	if err := json.Unmarshal(reqRaw, &requiresAuth); err != nil || requiresAuth == nil {
		return false, errors.New("invalid codex account/read response")
	}
	if !*requiresAuth {
		return true, nil
	}
	acctRaw, exists := rawMap["account"]
	if !exists {
		return false, errors.New("invalid codex account/read response: missing account field")
	}
	trimmed := strings.TrimSpace(string(acctRaw))
	if trimmed == "null" {
		return false, nil
	}
	var acctObj map[string]any
	if err := json.Unmarshal(acctRaw, &acctObj); err != nil || acctObj == nil {
		return false, errors.New("invalid codex account/read response: account must be object or null")
	}
	return true, nil
}

type codexProbeRPC struct {
	proc    workerProcess
	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan rpcReply
	closed  bool
}

func newCodexProbeRPC(proc workerProcess) *codexProbeRPC {
	return &codexProbeRPC{
		proc:    proc,
		pending: map[int64]chan rpcReply{},
	}
}

func (r *codexProbeRPC) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, errors.New("codex probe connection closed")
	}
	r.nextID++
	id := r.nextID
	ch := make(chan rpcReply, 1)
	r.pending[id] = ch
	r.mu.Unlock()

	payload, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		r.dropPending(id)
		return nil, err
	}
	if err := r.writeLine(ctx, payload); err != nil {
		r.dropPending(id)
		return nil, err
	}
	select {
	case <-ctx.Done():
		r.dropPending(id)
		return nil, ctx.Err()
	case rep := <-ch:
		return rep.result, rep.err
	}
}

func (r *codexProbeRPC) notify(method string, params any) error {
	obj := map[string]any{"method": method}
	if params != nil {
		obj["params"] = params
	}
	payload, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	return r.writeLine(context.Background(), payload)
}

func (r *codexProbeRPC) writeLine(ctx context.Context, payload []byte) error {
	line := append(append([]byte(nil), payload...), '\n')
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	_, err := r.proc.Stdin().Write(line)
	return err
}

func (r *codexProbeRPC) dropPending(id int64) {
	r.mu.Lock()
	delete(r.pending, id)
	r.mu.Unlock()
}

func (r *codexProbeRPC) readLoop() {
	scanner := bufio.NewScanner(r.proc.Stdout())
	scanner.Buffer(make([]byte, 64<<10), 8<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env codexRPCEnvelope
		if json.Unmarshal([]byte(line), &env) != nil {
			continue
		}
		if env.ID == nil || env.Method != "" {
			continue
		}
		var id int64
		if json.Unmarshal(*env.ID, &id) != nil {
			continue
		}
		r.mu.Lock()
		ch := r.pending[id]
		delete(r.pending, id)
		r.mu.Unlock()
		if ch != nil {
			if env.Error != nil {
				ch <- rpcReply{err: fmt.Errorf("codex rpc error %d", env.Error.Code)}
			} else {
				ch <- rpcReply{result: env.Result}
			}
		}
	}
	r.mu.Lock()
	r.closed = true
	for id, ch := range r.pending {
		ch <- rpcReply{err: errors.New("codex probe process exited")}
		delete(r.pending, id)
	}
	r.mu.Unlock()
	_ = time.Duration(0)
}
