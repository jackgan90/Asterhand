package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type acpActiveTurn struct {
	turnID             string
	attemptTurnID      string
	sessionID          string
	acceptedSent       bool
	dispatched         atomic.Bool
	answerBuf          strings.Builder
	commentaryItems    []NativeItem
	commentarySeq      int
	needParagraphBreak bool
	toolTitles         map[string]string
	toolKinds          map[string]string
	toolRawInputs      map[string]json.RawMessage
	onEvent            func(AdapterEvent)
	onInteraction      InteractionHandler
	beforeWriteFrame   func() error
	currentPromptID    int64
	promptReplies      chan rpcReply
	turnCtx            context.Context
	turnCancel         context.CancelFunc
	steerReq           chan acpSteerHandoff
	steerClosed        chan struct{}
	done               chan TurnOutcome
	doneOnce           sync.Once
	interrupted        bool
	cancelSent         bool
	blockedCode        string
	blockedMsg         string
	permissionDenial   string
}

func (t *acpActiveTurn) finish(out TurnOutcome) {
	t.doneOnce.Do(func() {
		if t.turnCancel != nil {
			t.turnCancel()
		}
		t.done <- out
		close(t.done)
	})
}

func (a *acpWorkerAdapter) StartTurn(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
	}
	sess, ok := handle.ProcessRef.(*acpSession)
	if !ok || sess == nil {
		return "", nil, fmt.Errorf("%w: invalid ACP handle", ErrPreStartFailed)
	}
	sess.startMu.Lock()
	defer sess.startMu.Unlock()
	if err := sess.prepareActiveProcess(ctx); err != nil {
		return "", nil, err
	}
	if err := sess.configureTurn(ctx, spec); err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrPreStartFailed, err)
	}

	turnID := strings.TrimSpace(spec.ClientCorrelationID)
	if turnID == "" {
		turnID = a.localTurnID()
	}
	turnCtx, turnCancel := context.WithCancel(context.Background())
	active := newACPActiveTurn(turnID, spec, turnCtx, turnCancel, onEvent)
	d := a.effectiveDialect()

	sess.mu.Lock()
	if sess.closed || sess.proc == nil {
		sess.mu.Unlock()
		turnCancel()
		return "", nil, fmt.Errorf("%w: ACP session closed", ErrPreStartFailed)
	}
	active.sessionID = sess.sessionID
	sess.active = active
	rolePrefix := d.promptRolePrefix(sess.roleHint, !sess.roleInjected)
	promptText := rolePrefix + spec.Prompt
	sid := sess.sessionID
	emitApproval := d.consumeInitialApprovalEventLocked(sess)
	sess.mu.Unlock()

	if emitApproval != "" && onEvent != nil {
		onEvent(AdapterEvent{Kind: "approval_mode", Summary: emitApproval})
	}

	promptID, replyCh, err := sess.dispatchPromptWithGuard(ctx, sid, promptText, spec.MaxWireFrameBytes, active.promptReplies, spec.BeforeWriteFrame)
	if err != nil {
		sess.mu.Lock()
		if sess.active == active {
			sess.active = nil
		}
		sess.mu.Unlock()
		turnCancel()
		return "", nil, err
	}
	sess.mu.Lock()
	active.currentPromptID = promptID
	if rolePrefix != "" {
		sess.roleInjected = true
	}
	sess.mu.Unlock()

	go sess.awaitPromptResponse(replyCh, active)
	return turnID, active.done, nil
}

func (s *acpSession) prepareActiveProcess(ctx context.Context) error {
	s.mu.Lock()
	if s.active != nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: ACP session already has an active turn", ErrPreStartFailed)
	}
	oldProc := s.proc
	needRespawn := s.closed || oldProc == nil
	s.mu.Unlock()
	if !needRespawn {
		return nil
	}
	if oldProc != nil {
		if err := oldProc.Kill(); err != nil {
			return fmt.Errorf("%w: process_stop_unconfirmed: %v", ErrPreStartFailed, err)
		}
	}
	if err := s.spawnAndInit(ctx); err != nil {
		return fmt.Errorf("%w: %w", ErrPreStartFailed, err)
	}
	return nil
}

func newACPActiveTurn(turnID string, spec TurnStartSpec, turnCtx context.Context, turnCancel context.CancelFunc, onEvent func(AdapterEvent)) *acpActiveTurn {
	return &acpActiveTurn{
		turnID:           turnID,
		attemptTurnID:    firstNonEmpty(spec.AttemptTurnID, turnID),
		toolTitles:       map[string]string{},
		toolKinds:        map[string]string{},
		toolRawInputs:    map[string]json.RawMessage{},
		onEvent:          onEvent,
		onInteraction:    spec.OnInteraction,
		beforeWriteFrame: spec.BeforeWriteFrame,
		promptReplies:    make(chan rpcReply, 8),
		turnCtx:          turnCtx,
		turnCancel:       turnCancel,
		steerReq:         make(chan acpSteerHandoff),
		steerClosed:      make(chan struct{}),
		done:             make(chan TurnOutcome, 1),
	}
}

func (a *acpWorkerAdapter) InterruptTurn(ctx context.Context, handle ThreadHandle, nativeTurnID string) error {
	sess, ok := handle.ProcessRef.(*acpSession)
	if !ok || sess == nil {
		return nil
	}
	sess.mu.Lock()
	active := sess.active
	if active == nil || (nativeTurnID != "" && active.turnID != nativeTurnID) {
		sess.mu.Unlock()
		return nil
	}
	active.interrupted = true
	if active.turnCancel != nil {
		active.turnCancel()
	}
	proc := sess.proc
	sid := sess.sessionID
	sess.mu.Unlock()
	return sess.interruptTurnBounded(ctx, proc, active, sid)
}

func (s *acpSession) sendTurnCancelOnce(proc workerProcess, active *acpActiveTurn, sid string) error {
	if sid == "" || active == nil {
		return nil
	}
	frame, err := encodeNDJSONFrame(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/cancel",
		"params":  map[string]any{"sessionId": sid},
	}, 0)
	if err != nil {
		return err
	}
	s.mu.Lock()
	tr := s.ensureTransportLocked()
	s.mu.Unlock()
	if tr == nil {
		return nil
	}
	return tr.writeRawIf(frame, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.proc == nil || (proc != nil && s.proc != proc) || s.active != active || active.cancelSent {
			return false
		}
		active.cancelSent = true
		return true
	})
}

func (s *acpSession) interruptTurnBounded(ctx context.Context, proc workerProcess, active *acpActiveTurn, sid string) error {
	if sid == "" || active == nil {
		return nil
	}
	done := make(chan error, 1)
	go func() {
		done <- s.sendTurnCancelOnce(proc, active, sid)
	}()
	timer := time.NewTimer(1 * time.Second)
	defer timer.Stop()
	var ctxDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return errors.New("session/cancel write timed out")
	case <-ctxDone:
		return ctx.Err()
	}
}
