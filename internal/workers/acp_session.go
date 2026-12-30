package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
)

// acpWorkerAdapter runs any ACP v1 harness, delegating dialect-specific launch,
// configuration, steering, and permission rules to dialect.
type acpWorkerAdapter struct {
	spawn   spawnProcessFunc
	dialect acpDialect
}

func (a *acpWorkerAdapter) effectiveDialect() acpDialect {
	if a != nil && a.dialect != nil {
		return a.dialect
	}
	return deepseekACPDialect{}
}

func (a *acpWorkerAdapter) HarnessID() string {
	return a.effectiveDialect().harnessID()
}

func (a *acpWorkerAdapter) Descriptor() AdapterDescriptor {
	return a.effectiveDialect().descriptor()
}

func (a *acpWorkerAdapter) localTurnID() string {
	return a.effectiveDialect().turnIDPrefix() + model.ID()[:12]
}

func (a *acpWorkerAdapter) SupportsTurnHistoryInspect() bool { return false }

func (s *acpSession) dialect() acpDialect {
	if s == nil {
		return deepseekACPDialect{}
	}
	return s.adapter.effectiveDialect()
}

func (s *acpSession) acpErrorPrefix() string {
	return s.dialect().errorPrefix()
}

// The session survives a process restart. Each spawned process gets its own transport.
type acpSession struct {
	adapter  *acpWorkerAdapter
	openSpec ThreadOpenSpec

	startMu sync.Mutex

	mu             sync.Mutex
	proc           workerProcess
	transport      *ndjsonRPCTransport
	sessionID      string
	modelOptions   map[string]string // normalized key -> exact ACP option value
	effortOptions  map[string]string // normalized key -> exact ACP option value
	nativeCaptured bool              // true once initial ACP defaults were captured (or seeded)
	nativeModel    string            // ACP session initial default model
	nativeEffort   string            // ACP session initial default reasoning_effort
	currentModel   string            // ACP session current active model
	currentEffort  string            // ACP session current active reasoning_effort
	roleHint       string
	roleInjected   bool
	dialectState   any // dialect-owned per-session state, guarded by s.mu
	active         *acpActiveTurn
	closed         bool
	closeErr       error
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
	d := s.dialect()
	spawnFn := s.adapter.spawn
	if spawnFn == nil {
		spawnFn = defaultSpawnWorkerProcess
	}
	proc, err := d.launch(ctx, spawnFn, s)
	if err != nil {
		return err
	}
	tr := newNDJSONRPCTransport(proc, ndjsonTransportConfig{StderrTailBytes: 4096})
	s.mu.Lock()
	s.proc = proc
	s.transport = tr
	s.closed = false
	s.closeErr = nil
	s.mu.Unlock()

	s.startACPReaders(proc, tr)

	initCtx, cancel := context.WithTimeout(ctx, d.initTimeout())
	defer cancel()
	initResult, err := s.request(initCtx, "initialize", s.acpInitParams())
	if err == nil {
		err = d.verifyInit(s, initResult)
	}
	if err != nil {
		_ = proc.Kill()
		return fmt.Errorf("%s acp initialize failed: %w", d.harnessID(), err)
	}

	rawSession, freshSession, err := s.openACPSession(initCtx, d)
	if err != nil {
		_ = proc.Kill()
		return err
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
	if err := d.configureSession(initCtx, s, rawSession); err != nil {
		_ = proc.Kill()
		return err
	}
	return nil
}

func (s *acpSession) openACPSession(initCtx context.Context, d acpDialect) (json.RawMessage, bool, error) {
	freshSession := s.sessionID == ""
	sessionParams := s.acpSessionParams(!freshSession)
	if !freshSession {
		raw, err := s.request(initCtx, "session/resume", sessionParams)
		if err != nil {
			if d.isFatalResumeError(err) {
				return nil, false, fmt.Errorf("%s acp session/resume failed: %w", d.harnessID(), err)
			}
			return nil, false, fmt.Errorf("native_session_unrecoverable: %w", err)
		}
		return raw, false, nil
	}
	raw, err := s.request(initCtx, "session/new", sessionParams)
	if err != nil {
		return nil, true, fmt.Errorf("%s acp session/new failed: %w", d.harnessID(), err)
	}
	return raw, true, nil
}

func (s *acpSession) acpInitParams() map[string]any {
	return map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": s.dialect().clientCapabilities(),
		"clientInfo":         map[string]any{"name": "asterhand", "version": "1.0"},
	}
}

func (s *acpSession) acpSessionParams(resume bool) map[string]any {
	mcpServers := s.dialect().sessionMCPServers(s)
	if mcpServers == nil {
		mcpServers = []any{}
	}
	params := map[string]any{
		"cwd":        s.openSpec.WorkspaceRoot,
		"mcpServers": mcpServers,
	}
	if resume {
		params["sessionId"] = s.sessionID
	}
	if meta := s.dialect().sessionMeta(s); meta != nil {
		params["_meta"] = meta
	}
	return params
}

func (a *acpWorkerAdapter) ForceKill(handle ThreadHandle) error {
	sess, ok := handle.ProcessRef.(*acpSession)
	if !ok || sess == nil {
		return nil
	}
	sess.openSpec.ReadOnlyMCP.release()
	sess.mu.Lock()
	proc := sess.proc
	tr := sess.transport
	sess.closed = true
	sess.mu.Unlock()
	if tr != nil {
		tr.markClosed(errors.New(a.effectiveDialect().errorPrefix() + " session closed"))
	}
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
	sess.openSpec.ReadOnlyMCP.release()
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
	tr := sess.transport
	sess.closed = true
	sess.mu.Unlock()
	if tr != nil {
		tr.markClosed(errors.New(a.effectiveDialect().errorPrefix() + " session closed"))
	}
	_ = proc.Stdin().Close()
	select {
	case <-proc.Done():
	case <-time.After(1500 * time.Millisecond):
	}
	return proc.Kill()
}
