package workers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type CodexAdapter struct {
	spawn      spawnProcessFunc
	spawnAdmit spawnWithAdmitFunc
}

func NewCodexAdapter() *CodexAdapter {
	return &CodexAdapter{
		spawnAdmit: defaultSpawnWorkerProcessWithAdmit,
	}
}

func (a *CodexAdapter) HarnessID() string             { return harnesses.HarnessCodex }
func (a *CodexAdapter) Descriptor() AdapterDescriptor { return codexAdapterDescriptor() }

func (a *CodexAdapter) OpenThread(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
	if strings.TrimSpace(spec.Executable) == "" {
		return ThreadHandle{}, errors.New("codex executable not found")
	}
	args := buildCodexAppServerArgs(spec)
	spawnFn := a.spawn
	if spawnFn == nil {
		spawnFn = defaultSpawnWorkerProcess
		args = append(args, codexWindowsSandboxArgsForMode(spec.AccessMode, spec.Executable)...)
	}
	env := applyReadOnlyGitEnv(spec.AccessMode, spec.WorkspaceRoot, spec.NodeHome, sanitizedWorkerEnv())
	mp, err := spawnFn(spec.Executable, args, spec.WorkspaceRoot, env)
	if err != nil {
		return ThreadHandle{}, err
	}
	sess := newCodexSession(mp, spec)
	sess.startIO()

	opened, freshThread, err := sess.handshake(ctx, spec)
	if err != nil {
		_ = mp.Stdin().Close()
		_ = mp.Kill()
		return ThreadHandle{}, err
	}
	nativeCaptured, nativeModel, nativeEffort := sess.applyOpenedMetadata(spec, opened, freshThread)
	return ThreadHandle{
		Key:                          spec.WorkerID + ":" + opened.threadID,
		NativeSessionID:              opened.threadID,
		NativeDefaultsCaptured:       nativeCaptured,
		NativeDefaultModel:           nativeModel,
		NativeDefaultReasoningEffort: nativeEffort,
		ProcessRef:                   sess,
	}, nil
}

func (a *CodexAdapter) StartTurn(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
	}
	sess, ok := handle.ProcessRef.(*codexSession)
	if !ok || sess == nil {
		return "", nil, fmt.Errorf("%w: invalid codex handle", ErrPreStartFailed)
	}
	turnCtx, turnCancel := context.WithCancel(context.Background())
	at := &codexActiveTurn{
		deltas:        map[string]*strings.Builder{},
		onEvent:       onEvent,
		onInteraction: spec.OnInteraction,
		turnCtx:       turnCtx,
		turnCancel:    turnCancel,
		done:          make(chan TurnOutcome, 1),
	}
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		turnCancel()
		return "", nil, fmt.Errorf("%w: codex session closed", ErrPreStartFailed)
	}
	sess.active = at
	plan := sess.planTurnConfigLocked(spec)
	sess.mu.Unlock()

	params := buildCodexTurnStartParams(handle.NativeSessionID, spec, plan)
	raw, err := sess.requestWithGuard(ctx, "turn/start", params, spec.MaxWireFrameBytes, spec.BeforeWriteFrame, true)
	if err != nil {
		sess.clearActive(at)
		return "", nil, err
	}
	turnID, err := parseCodexTurnStartResponse(raw)
	if err != nil {
		sess.clearActive(at)
		return "", nil, err
	}
	sess.recordStartedTurn(at, turnID, plan)
	return turnID, at.done, nil
}

func (a *CodexAdapter) InterruptTurn(ctx context.Context, handle ThreadHandle, nativeTurnID string) error {
	sess, ok := handle.ProcessRef.(*codexSession)
	if !ok || sess == nil || nativeTurnID == "" {
		return nil
	}
	iCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := sess.request(iCtx, "turn/interrupt", map[string]any{
		"threadId": handle.NativeSessionID,
		"turnId":   nativeTurnID,
	})
	return err
}

func (a *CodexAdapter) SteerTurn(ctx context.Context, handle ThreadHandle, nativeTurnID, text string) error {
	sess, ok := handle.ProcessRef.(*codexSession)
	if !ok || sess == nil || handle.NativeSessionID == "" || nativeTurnID == "" {
		return errors.New("codex turn is not active")
	}
	_, err := sess.request(ctx, "turn/steer", map[string]any{
		"threadId":       handle.NativeSessionID,
		"expectedTurnId": nativeTurnID,
		"input": []map[string]any{
			{"type": "text", "text": text},
		},
	})
	return err
}

func (a *CodexAdapter) ForceKill(handle ThreadHandle) error {
	sess, ok := handle.ProcessRef.(*codexSession)
	if !ok || sess == nil {
		return nil
	}
	return sess.close()
}

func (a *CodexAdapter) CloseThread(handle ThreadHandle) error {
	return a.ForceKill(handle)
}

func (a *CodexAdapter) InspectThreadTurns(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error) {
	sess, ok := handle.ProcessRef.(*codexSession)
	if !ok || sess == nil {
		return nil, errors.New("invalid codex handle")
	}
	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := sess.request(qCtx, "thread/turns/list", map[string]any{
		"threadId":  handle.NativeSessionID,
		"itemsView": "full",
		"limit":     20,
	})
	if err != nil {
		return nil, err
	}
	return parseCodexInspectTurnsResponse(raw)
}
