package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/model"
)

// Both native harnesses speak ACP v1. Their launch, configuration, steering and
// permission policies differ, while the JSON-RPC transport and lifecycle are shared.
type acpWorkerAdapter struct {
	spawn spawnProcessFunc
	agy   *AntigravityAdapter
}

func (a *acpWorkerAdapter) HarnessID() string {
	if a != nil && a.agy != nil {
		return harnesses.HarnessAntigravity
	}
	return harnesses.HarnessDeepSeek
}

func (a *acpWorkerAdapter) localTurnID() string {
	prefix := "dshturn_"
	if a.agy != nil {
		prefix = "agyturn_"
	}
	return prefix + model.ID()[:12]
}

func (a *acpWorkerAdapter) SupportsTurnHistoryInspect() bool { return false }

func (s *acpSession) acpErrorPrefix() string {
	if s.adapter != nil && s.adapter.agy != nil {
		return "antigravity"
	}
	return "deepseek"
}

// The session survives a process restart. Each new process gets its own pending map.
type acpSession struct {
	adapter  *acpWorkerAdapter
	openSpec ThreadOpenSpec

	writeMu sync.Mutex
	startMu sync.Mutex
	nextID  int64

	mu                    sync.Mutex
	proc                  workerProcess
	stderr                *tailBuffer
	sessionID             string
	modelOptions          map[string]string // normalized key -> exact ACP option value
	effortOptions         map[string]string // normalized key -> exact ACP option value
	nativeCaptured        bool              // true once initial ACP defaults were captured (or seeded)
	nativeModel           string            // ACP session initial default model
	nativeEffort          string            // ACP session initial default reasoning_effort
	currentModel          string            // ACP session current active model
	currentEffort         string            // ACP session current active reasoning_effort
	roleHint              string
	roleInjected          bool
	agyModels             map[string]string // legacy variant IDs advertised by the current session
	agyModes              map[string]bool   // available ACP mode IDs advertised by the current session
	agyModelDefaultEffort map[string]string // first-observed default thought_level per base model
	agySystemPromptAppend bool
	agyEffectiveApproval  string
	agyApprovalEmitted    bool
	pending               map[int64]chan rpcReply
	active                *acpActiveTurn
	closed                bool
	closeErr              error
}

func (a *acpWorkerAdapter) OpenThread(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
	if strings.TrimSpace(spec.Executable) == "" {
		return ThreadHandle{}, fmt.Errorf("%s executable not found", a.HarnessID())
	}
	seededDefaults := spec.NativeDefaultsCaptured || strings.TrimSpace(spec.NativeDefaultModel) != "" || strings.TrimSpace(spec.NativeDefaultReasoningEffort) != ""
	sess := &acpSession{
		adapter:        a,
		openSpec:       spec,
		sessionID:      strings.TrimSpace(spec.NativeSessionID),
		modelOptions:   map[string]string{},
		effortOptions:  map[string]string{},
		nativeCaptured: seededDefaults,
		nativeModel:    strings.TrimSpace(spec.NativeDefaultModel),
		nativeEffort:   strings.TrimSpace(spec.NativeDefaultReasoningEffort),
		roleHint:       strings.TrimSpace(spec.RoleHint),
		roleInjected:   strings.TrimSpace(spec.NativeSessionID) != "",
		pending:        map[int64]chan rpcReply{},
	}
	if err := sess.spawnAndInit(ctx); err != nil {
		return ThreadHandle{}, err
	}
	sess.mu.Lock()
	nativeCaptured := sess.nativeCaptured
	nativeModel := sess.nativeModel
	nativeEffort := sess.nativeEffort
	sess.mu.Unlock()
	return ThreadHandle{
		Key:                          spec.WorkerID + ":" + sess.sessionID,
		NativeSessionID:              sess.sessionID,
		NativeDefaultsCaptured:       nativeCaptured,
		NativeDefaultModel:           nativeModel,
		NativeDefaultReasoningEffort: nativeEffort,
		ProcessRef:                   sess,
	}, nil
}

func (s *acpSession) spawnAndInit(ctx context.Context) error {
	spawnFn := s.adapter.spawn
	if spawnFn == nil {
		spawnFn = defaultSpawnWorkerProcess
	}
	proc, err := s.launchACP(ctx, spawnFn)
	if err != nil {
		return err
	}
	stderrBuf := newTailBuffer(4096)
	s.mu.Lock()
	s.proc = proc
	s.stderr = stderrBuf
	s.pending = map[int64]chan rpcReply{}
	s.closed = false
	s.closeErr = nil
	s.mu.Unlock()

	s.startACPReaders(proc, stderrBuf)

	timeout := 25 * time.Second
	if s.adapter.agy != nil {
		timeout = 90 * time.Second // includes per-session worker and MCP startup
	}
	initCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	initResult, err := s.request(initCtx, "initialize", s.acpInitParams())
	if err == nil && s.adapter.agy != nil {
		err = s.verifyAgyInit(initResult)
	}
	if err != nil {
		_ = proc.Kill()
		return fmt.Errorf("%s acp initialize failed: %w", s.adapter.HarnessID(), err)
	}

	var rawSession json.RawMessage
	freshSession := s.sessionID == ""
	sessionParams := s.acpSessionParams(!freshSession)
	if !freshSession {
		rawSession, err = s.request(initCtx, "session/resume", sessionParams)
		if err != nil {
			_ = proc.Kill()
			if errors.Is(err, errAgyLoginRequired) {
				return fmt.Errorf("%s acp session/resume failed: %w", s.adapter.HarnessID(), err)
			}
			return fmt.Errorf("native_session_unrecoverable: %w", err)
		}
	} else {
		rawSession, err = s.request(initCtx, "session/new", sessionParams)
		if err != nil {
			_ = proc.Kill()
			return fmt.Errorf("%s acp session/new failed: %w", s.adapter.HarnessID(), err)
		}
	}
	var sessResp struct {
		SessionID     string            `json:"sessionId"`
		ConfigOptions []acpConfigOption `json:"configOptions"`
	}
	if err := json.Unmarshal(rawSession, &sessResp); err != nil {
		_ = proc.Kill()
		return fmt.Errorf("invalid ACP session response: %w", err)
	}
	if freshSession {
		if strings.TrimSpace(sessResp.SessionID) == "" {
			_ = proc.Kill()
			return errors.New("ACP session/new returned empty sessionId")
		}
		s.sessionID = strings.TrimSpace(sessResp.SessionID)
	}
	s.indexConfigOptions(sessResp.ConfigOptions, freshSession)
	if s.adapter.agy != nil {
		err = s.configureAgySession(initCtx, rawSession)
	} else {
		err = s.applyDeepSeekOverrides(initCtx, "", "")
	}
	if err != nil {
		_ = proc.Kill()
		return err
	}
	return nil
}

func (s *acpSession) launchACP(ctx context.Context, spawn spawnProcessFunc) (workerProcess, error) {
	if s.adapter != nil && s.adapter.agy != nil {
		return s.adapter.agy.launch(ctx, spawn, s)
	}
	return launchDeepSeek(spawn, s.openSpec)
}

func (s *acpSession) acpInitParams() map[string]any {
	clientCaps := map[string]any{
		"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
		"terminal": false,
	}
	if s.adapter != nil && s.adapter.agy != nil {
		clientCaps["elicitation"] = map[string]any{"form": map[string]any{}}
	}
	return map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": clientCaps,
		"clientInfo":         map[string]any{"name": "asterhand", "version": "1.0"},
	}
}

func (s *acpSession) acpSessionParams(resume bool) map[string]any {
	params := map[string]any{
		"cwd":        s.openSpec.WorkspaceRoot,
		"mcpServers": []any{},
	}
	if resume {
		params["sessionId"] = s.sessionID
	}
	if meta := s.agySessionMeta(); meta != nil {
		params["_meta"] = meta
	}
	return params
}

func (a *acpWorkerAdapter) ForceKill(handle ThreadHandle) error {
	sess, ok := handle.ProcessRef.(*acpSession)
	if !ok || sess == nil {
		return nil
	}
	sess.mu.Lock()
	proc := sess.proc
	sess.closed = true
	sess.mu.Unlock()
	if proc != nil {
		return proc.Kill()
	}
	return nil
}

func (a *acpWorkerAdapter) InspectThreadTurns(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
	// ACP v1 does not provide a turn-history inspection RPC.
	return nil, nil
}

func (a *acpWorkerAdapter) CloseThread(handle ThreadHandle) error {
	sess, ok := handle.ProcessRef.(*acpSession)
	if !ok || sess == nil {
		return nil
	}
	sess.mu.Lock()
	proc := sess.proc
	sid := sess.sessionID
	closed := sess.closed
	sess.mu.Unlock()
	if proc == nil {
		return nil
	}
	if !closed && sid != "" {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = sess.request(closeCtx, "session/close", map[string]any{"sessionId": sid})
		cancel()
	}
	sess.mu.Lock()
	sess.closed = true
	sess.mu.Unlock()
	_ = proc.Stdin().Close()
	select {
	case <-proc.Done():
	case <-time.After(1500 * time.Millisecond):
	}
	return proc.Kill()
}
