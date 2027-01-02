package workers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/model"
)

type ClaudeAdapter struct {
	spawn      spawnProcessFunc
	spawnAdmit spawnWithAdmitFunc
}

func NewClaudeAdapter() *ClaudeAdapter {
	return &ClaudeAdapter{
		spawn:      defaultSpawnWorkerProcess,
		spawnAdmit: defaultSpawnWorkerProcessWithAdmit,
	}
}

func (a *ClaudeAdapter) HarnessID() string             { return harnesses.HarnessClaudeCode }
func (a *ClaudeAdapter) Descriptor() AdapterDescriptor { return claudeAdapterDescriptor() }

type claudeSession struct {
	adapter       *ClaudeAdapter
	openSpec      ThreadOpenSpec
	sessionID     string
	currentModel  string
	currentEffort string
	hasSentTurn   bool

	mu           sync.Mutex
	nextReq      int64
	proc         workerProcess
	transport    *ndjsonRPCTransport
	roleHintFile string
	pending      map[string]chan claudeControlReply
	active       *claudeActiveTurn
	closed       bool
	closeErr     error
}

type claudeActiveTurn struct {
	turnID              string
	attemptTurnID       string
	sessionID           string
	acceptedSent        bool
	items               []NativeItem
	trailingTextIndices []int
	streamMsgID         string
	streamFallbackSeq   int
	streamBlockItemID   map[int]string
	streamTextOrd       map[string]int
	assistantTextOrd    map[string]int
	toolKinds           map[string]string
	toolSummaries       map[string]string
	steerInFlight       int
	steered             bool
	onEvent             func(AdapterEvent)
	onInteraction       InteractionHandler
	turnCtx             context.Context
	turnCancel          context.CancelFunc
	done                chan TurnOutcome
	doneOnce            sync.Once
	interrupted         bool
	blockedCode         string
	blockedMsg          string
}

func (t *claudeActiveTurn) finish(out TurnOutcome) {
	t.doneOnce.Do(func() {
		if t.turnCancel != nil {
			t.turnCancel()
		}
		t.done <- out
		close(t.done)
	})
}

func (a *ClaudeAdapter) OpenThread(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
	if strings.TrimSpace(spec.Executable) == "" {
		return ThreadHandle{}, errors.New("claude executable not found")
	}
	resume := strings.TrimSpace(spec.NativeSessionID) != ""
	sid := strings.TrimSpace(spec.NativeSessionID)
	if sid == "" {
		sid = newUUIDv4()
	}
	sess := &claudeSession{
		adapter:       a,
		openSpec:      spec,
		sessionID:     sid,
		currentModel:  strings.TrimSpace(spec.Model),
		currentEffort: strings.TrimSpace(spec.ReasoningEffort),
		hasSentTurn:   resume,
		pending:       map[string]chan claudeControlReply{},
	}
	if err := sess.spawnAndInit(ctx, resume, sess.currentModel, sess.currentEffort); err != nil {
		return ThreadHandle{}, err
	}
	return ThreadHandle{
		Key:             spec.WorkerID + ":" + sid,
		NativeSessionID: sid,
		ProcessRef:      sess,
	}, nil
}

func writeClaudeRoleHintFile(roleHint string) (string, error) {
	f, err := os.CreateTemp("", "asterhand-claude-role-*.txt")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.WriteString(roleHint); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func (s *claudeSession) cleanupRoleHintFile() {
	s.mu.Lock()
	path := s.roleHintFile
	s.roleHintFile = ""
	s.mu.Unlock()
	if path != "" {
		_ = os.Remove(path)
	}
}

func (s *claudeSession) spawnAndInit(ctx context.Context, resume bool, modelName, effort string) error {
	spawnFn := s.adapter.spawn
	if spawnFn == nil {
		spawnFn = defaultSpawnWorkerProcess
	}
	hintFile := ""
	if trimmed := effectiveClaudeRoleHint(s.openSpec); len(trimmed) > claudeInlineRoleHintThresholdBytes {
		path, err := writeClaudeRoleHintFile(trimmed)
		if err != nil {
			return fmt.Errorf("prepare claude role_hint file: %w", err)
		}
		hintFile = path
	}
	args := buildClaudeArgsWithPromptFile(s.openSpec, s.sessionID, resume, modelName, effort, hintFile)
	proc, err := spawnFn(s.openSpec.Executable, args, s.openSpec.WorkspaceRoot, buildClaudeWorkerEnv(s.openSpec))
	if err != nil {
		if hintFile != "" {
			_ = os.Remove(hintFile)
		}
		return err
	}
	tr := newNDJSONRPCTransport(proc, ndjsonTransportConfig{StderrTailBytes: 4096})
	s.mu.Lock()
	oldHintFile := s.roleHintFile
	s.roleHintFile = hintFile
	s.proc = proc
	s.transport = tr
	s.pending = map[string]chan claudeControlReply{}
	s.closed = false
	s.closeErr = nil
	s.currentModel = strings.TrimSpace(modelName)
	s.currentEffort = strings.TrimSpace(effort)
	s.mu.Unlock()
	if oldHintFile != "" && oldHintFile != hintFile {
		_ = os.Remove(oldHintFile)
	}

	tr.startReading(
		func(line string) { s.handleLine(proc, line) },
		func(err error) { s.onProcessExit(proc, err) },
	)

	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := s.sendControl(initCtx, map[string]any{"subtype": "initialize"}); err != nil {
		_ = proc.Kill()
		s.cleanupRoleHintFile()
		stderrText := tr.stderrString()
		if hintFile != "" && strings.Contains(strings.ToLower(stderrText), "append-system-prompt-file") {
			return fmt.Errorf("installed Claude CLI does not support --append-system-prompt-file required for long role_hint (%d bytes): %s", len(strings.TrimSpace(s.openSpec.RoleHint)), stderrText)
		}
		if isClaudeSessionMissing(err.Error(), stderrText) {
			return fmt.Errorf("native_session_unrecoverable: %w", err)
		}
		return fmt.Errorf("claude initialize failed: %w", err)
	}
	return nil
}

func (s *claudeSession) ensureReady(ctx context.Context, wantModel, wantEffort string) error {
	wantModel = firstNonEmpty(wantModel, s.openSpec.Model)
	wantEffort = firstNonEmpty(wantEffort, s.openSpec.ReasoningEffort)

	s.mu.Lock()
	needRespawn := s.closed || s.proc == nil || wantModel != s.currentModel || wantEffort != s.currentEffort
	oldProc := s.proc
	resume := s.hasSentTurn || strings.TrimSpace(s.openSpec.NativeSessionID) != ""
	s.mu.Unlock()

	if !needRespawn {
		return nil
	}
	if oldProc != nil {
		_ = oldProc.Stdin().Close()
		select {
		case <-oldProc.Done():
		case <-time.After(1500 * time.Millisecond):
		}
		_ = oldProc.Kill()
	}
	return s.spawnAndInit(ctx, resume, wantModel, wantEffort)
}

func (a *ClaudeAdapter) StartTurn(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
	}
	sess, ok := handle.ProcessRef.(*claudeSession)
	if !ok || sess == nil {
		return "", nil, fmt.Errorf("%w: invalid claude handle", ErrPreStartFailed)
	}
	if err := sess.ensureReady(ctx, spec.Model, spec.ReasoningEffort); err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
	}

	turnID := strings.TrimSpace(spec.ClientCorrelationID)
	if turnID == "" {
		turnID = "clturn_" + model.ID()[:12]
	}
	turnCtx, turnCancel := context.WithCancel(context.Background())
	active := &claudeActiveTurn{
		turnID:        turnID,
		attemptTurnID: firstNonEmpty(spec.AttemptTurnID, turnID),
		sessionID:     sess.sessionID,
		onEvent:       onEvent,
		onInteraction: spec.OnInteraction,
		turnCtx:       turnCtx,
		turnCancel:    turnCancel,
		done:          make(chan TurnOutcome, 1),
	}
	sess.mu.Lock()
	if sess.closed || sess.proc == nil {
		sess.mu.Unlock()
		turnCancel()
		return "", nil, fmt.Errorf("%w: claude session closed", ErrPreStartFailed)
	}
	sess.active = active
	sess.mu.Unlock()

	payload := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": spec.Prompt,
		},
	}
	if err := sess.writeJSONCtxWithGuard(ctx, payload, spec.MaxWireFrameBytes, spec.BeforeWriteFrame); err != nil {
		sess.mu.Lock()
		if sess.active == active {
			sess.active = nil
		}
		sess.mu.Unlock()
		turnCancel()
		return "", nil, fmt.Errorf("claude send turn failed: %w", err)
	}
	sess.mu.Lock()
	sess.hasSentTurn = true
	sess.mu.Unlock()
	return turnID, active.done, nil
}

func (a *ClaudeAdapter) InterruptTurn(ctx context.Context, handle ThreadHandle, nativeTurnID string) error {
	sess, ok := handle.ProcessRef.(*claudeSession)
	if !ok || sess == nil {
		return nil
	}
	sess.mu.Lock()
	if sess.active != nil {
		sess.active.interrupted = true
	}
	sess.mu.Unlock()
	intCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return sess.sendControl(intCtx, map[string]any{"subtype": "interrupt"})
}

func (a *ClaudeAdapter) SteerTurn(ctx context.Context, handle ThreadHandle, nativeTurnID, text string) error {
	sess, ok := handle.ProcessRef.(*claudeSession)
	if !ok || sess == nil {
		return errors.New("claude session is not active")
	}
	sess.mu.Lock()
	running := !sess.closed && sess.proc != nil && sess.active != nil &&
		(nativeTurnID == "" || sess.active.turnID == nativeTurnID)
	sess.mu.Unlock()
	if !running {
		return errors.New("claude turn is no longer running")
	}
	payload := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": text,
		},
	}
	var target *claudeActiveTurn
	err := sess.writeJSONCtxWithTransportGuard(ctx, payload, 0, func(tr *ndjsonRPCTransport) error {
		if checkCaller := steerCallerCheck(ctx); checkCaller != nil {
			if err := checkCaller(); err != nil {
				return err
			}
		}
		sess.mu.Lock()
		defer sess.mu.Unlock()
		if sess.closed || sess.proc == nil || sess.transport != tr || sess.active == nil ||
			(nativeTurnID != "" && sess.active.turnID != nativeTurnID) {
			return errors.New("claude turn is no longer running")
		}
		target = sess.active
		target.steerInFlight++
		return nil
	})
	if target != nil {
		sess.mu.Lock()
		target.steerInFlight--
		if err == nil {
			target.steered = true
		}
		sess.mu.Unlock()
	}
	return err
}

func (a *ClaudeAdapter) ForceKill(handle ThreadHandle) error {
	sess, ok := handle.ProcessRef.(*claudeSession)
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
		tr.markClosed(errors.New("claude process closed"))
	}
	defer sess.cleanupRoleHintFile()
	if proc != nil {
		return proc.Kill()
	}
	return nil
}

func (a *ClaudeAdapter) InspectThreadTurns(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
	// Claude Code stream-json does not expose a native turn-history RPC.
	return nil, nil
}

func (a *ClaudeAdapter) CloseThread(handle ThreadHandle) error {
	sess, ok := handle.ProcessRef.(*claudeSession)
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
		tr.markClosed(errors.New("claude process closed"))
	}
	defer sess.cleanupRoleHintFile()
	if proc == nil {
		return nil
	}
	_ = proc.Stdin().Close()
	select {
	case <-proc.Done():
	case <-time.After(1500 * time.Millisecond):
	}
	return proc.Kill()
}

func (s *claudeSession) onProcessExit(proc workerProcess, readErr error) {
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.closeErr = readErr
	tr := s.transport
	stderrText := ""
	if tr != nil {
		tr.markClosed(readErr)
		stderrText = tr.stderrString()
	}
	for id, ch := range s.pending {
		ch <- claudeControlReply{err: fmt.Errorf("claude exited: %v (%s)", readErr, stderrText)}
		delete(s.pending, id)
	}
	active := s.active
	s.active = nil
	s.mu.Unlock()

	if active != nil {
		state := TurnFailed
		code := "claude_process_exited"
		msg := firstNonEmpty(stderrText, readErr.Error())
		if active.blockedCode != "" {
			state, code, msg = active.blockedCode, active.blockedCode, active.blockedMsg
		} else if active.interrupted {
			state, code, msg = TurnInterrupted, "cancelled", "Interrupted"
		} else if isClaudeSessionMissing(msg, stderrText) {
			code = "native_session_unrecoverable"
		}
		active.finish(TurnOutcome{
			State:        state,
			NativeTurnID: active.turnID,
			Items:        active.items,
			ErrorCode:    code,
			ErrorMessage: msg,
			LocalClose:   true,
		})
	}
}
