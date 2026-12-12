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
	steerReq           chan agySteerHandoff
	steerClosed        chan struct{}
	done               chan TurnOutcome
	doneOnce           sync.Once
	interrupted        bool
	cancelSent         bool
	blockedCode        string
	blockedMsg         string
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
	sess.mu.Lock()
	if sess.active != nil {
		sess.mu.Unlock()
		return "", nil, fmt.Errorf("%w: ACP session already has an active turn", ErrPreStartFailed)
	}
	oldProc := sess.proc
	needRespawn := sess.closed || oldProc == nil
	sess.mu.Unlock()
	if needRespawn {
		if oldProc != nil {
			if err := oldProc.Kill(); err != nil {
				return "", nil, fmt.Errorf("%w: process_stop_unconfirmed: %v", ErrPreStartFailed, err)
			}
		}
		if err := sess.spawnAndInit(ctx); err != nil {
			return "", nil, fmt.Errorf("%w: %w", ErrPreStartFailed, err)
		}
	}
	if err := sess.configureTurn(ctx, spec); err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrPreStartFailed, err)
	}

	turnID := strings.TrimSpace(spec.ClientCorrelationID)
	if turnID == "" {
		turnID = a.localTurnID()
	}
	turnCtx, turnCancel := context.WithCancel(context.Background())
	active := &acpActiveTurn{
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
		steerReq:         make(chan agySteerHandoff),
		steerClosed:      make(chan struct{}),
		done:             make(chan TurnOutcome, 1),
	}
	sess.mu.Lock()
	if sess.closed || sess.proc == nil {
		sess.mu.Unlock()
		turnCancel()
		return "", nil, fmt.Errorf("%w: ACP session closed", ErrPreStartFailed)
	}
	active.sessionID = sess.sessionID
	sess.active = active
	rolePrefix := acpRolePrefix(a.HarnessID(), sess.roleHint, !sess.roleInjected)
	promptText := rolePrefix + spec.Prompt
	sid := sess.sessionID
	emitApproval := ""
	if sess.adapter != nil && sess.adapter.agy != nil && sess.agyEffectiveApproval != "" && !sess.agyApprovalEmitted {
		emitApproval = sess.agyEffectiveApproval
		sess.agyApprovalEmitted = true
	}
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

// A single reader handles prompt replies. Only Antigravity can hand off a steer request.
func (s *acpSession) waitPromptWithSteer(curID int64, replies <-chan rpcReply, active *acpActiveTurn) rpcReply {
	if active.steerClosed != nil {
		defer close(active.steerClosed)
	}
	var (
		pendingID      int64
		pendingRes     chan error
		pendingCtx     context.Context
		pendingCtxDone <-chan struct{}
	)
	replyPending := func(err error) {
		if pendingRes != nil {
			pendingRes <- err
			pendingRes = nil
		}
		pendingCtx = nil
		pendingCtxDone = nil
	}
	defer func() {
		replyPending(errors.New("antigravity turn ended before steering was accepted"))
	}()
	for {
		select {
		case rep := <-replies:
			if pendingID != 0 && rep.id == pendingID {
				pendingID = 0
				if rep.err != nil {
					replyPending(rep.err)
					continue
				}
				replyPending(nil)
				return rep
			}
			if curID != 0 && rep.id != 0 && rep.id != curID {
				continue
			}
			if pendingID == 0 {
				return rep
			}
			if rep.err != nil {
				replyPending(rep.err)
				return rep
			}
			// agy acp resolved the superseded prompt RPC first in wire order to
			// hand turn completion ownership over to the concurrent steer prompt.
			replyPending(nil)
			s.mu.Lock()
			active.currentPromptID = pendingID
			s.mu.Unlock()
			curID = pendingID
			pendingID = 0
		case <-pendingCtxDone:
			// Caller wait deadline expired, but the steer prompt is already on the wire:
			// return timeout to caller while continuing to track pendingID until settled.
			replyPending(pendingCtx.Err())
		case h := <-active.steerReq:
			if pendingID != 0 {
				h.res <- errors.New("antigravity previous steer is still settling")
				continue
			}
			select {
			case rep := <-replies:
				if curID == 0 || rep.id == 0 || rep.id == curID {
					h.res <- errors.New("antigravity turn ended before steering was accepted")
					return rep
				}
			default:
			}
			steerID, _, err := s.dispatchPromptWithGuard(h.ctx, h.sid, h.text, 0, active.promptReplies, func() error {
				return s.steerBeforeWriteGuard(active, h.checkCaller)
			})
			if err != nil {
				h.res <- err
				continue
			}
			pendingID = steerID
			pendingRes = h.res
			pendingCtx = h.ctx
			if h.ctx != nil {
				pendingCtxDone = h.ctx.Done()
			}
		}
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
	b, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/cancel",
		"params":  map[string]any{"sessionId": sid},
	})
	if err != nil {
		return err
	}
	b = append(b, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	if s.closed || s.proc == nil || (proc != nil && s.proc != proc) || s.active != active || active.cancelSent {
		s.mu.Unlock()
		return nil
	}
	active.cancelSent = true
	curProc := s.proc
	s.mu.Unlock()
	_, err = curProc.Stdin().Write(b)
	return err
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
