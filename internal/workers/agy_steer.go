package workers

import (
	"context"
	"errors"
	"strings"
	"time"
)

type steerCallerCheckKey struct{}

func withSteerCallerCheck(ctx context.Context, fn func() error) context.Context {
	if fn == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, steerCallerCheckKey{}, fn)
}

func steerCallerCheck(ctx context.Context) func() error {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(steerCallerCheckKey{}).(func() error)
	return fn
}

func (s *acpSession) steerBeforeWriteGuard(active *acpActiveTurn, checkCaller func() error) error {
	s.mu.Lock()
	turnCtx := active.turnCtx
	beforeWrite := active.beforeWriteFrame
	checkPolicy := s.openSpec.CheckPolicy
	s.mu.Unlock()
	if turnCtx != nil && turnCtx.Err() != nil {
		return errors.New("antigravity turn is cancelled or no longer active")
	}
	if checkCaller != nil {
		if err := checkCaller(); err != nil {
			return err
		}
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			return err
		}
	}
	if checkPolicy != nil {
		if err := checkPolicy(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.proc == nil || s.active != active || active.interrupted || active.cancelSent || active.blockedCode != "" {
		return errors.New("antigravity turn is cancelled or no longer active")
	}
	if active.currentPromptID != 0 {
		if s.transport == nil || !s.transport.hasPending(active.currentPromptID) {
			return errors.New("antigravity turn ended before steering was written")
		}
	}
	return nil
}

// waitAgyPromptWithSteer owns the single reader loop over prompt replies for
// Antigravity turns, coordinating concurrent session/prompt steering handoffs.
func (s *acpSession) waitAgyPromptWithSteer(curID int64, replies <-chan rpcReply, active *acpActiveTurn) rpcReply {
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

// SteerTurn sends a concurrent ACP session/prompt on the active Antigravity turn.
// agy acp natively steers the running turn and hands completion ownership from the
// prior prompt RPC to the new one.
func (a *AntigravityAdapter) SteerTurn(ctx context.Context, handle ThreadHandle, nativeTurnID, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("steer text is required")
	}
	sess, ok := handle.ProcessRef.(*acpSession)
	if !ok || sess == nil {
		return errors.New("antigravity session is not active")
	}
	checkCaller := steerCallerCheck(ctx)
	sess.mu.Lock()
	active := sess.active
	sid := sess.sessionID
	checkPolicy := sess.openSpec.CheckPolicy
	var beforeWrite func() error
	if active != nil {
		beforeWrite = active.beforeWriteFrame
	}
	running := sess.proc != nil && !sess.closed && active != nil && !active.interrupted && !active.cancelSent &&
		(nativeTurnID == "" || active.turnID == nativeTurnID)
	sess.mu.Unlock()
	if !running {
		return errors.New("antigravity turn is no longer running")
	}
	if checkCaller != nil {
		if err := checkCaller(); err != nil {
			return err
		}
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			return err
		}
	}
	if checkPolicy != nil {
		if err := checkPolicy(); err != nil {
			return err
		}
	}

	if ctx == nil {
		ctx = context.Background()
	}
	steerCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	handoff := acpSteerHandoff{
		ctx:         steerCtx,
		sid:         sid,
		text:        text,
		checkCaller: checkCaller,
		res:         make(chan error, 1),
	}
	select {
	case active.steerReq <- handoff:
	case <-active.steerClosed:
		return errors.New("antigravity turn ended before steering was accepted")
	case <-steerCtx.Done():
		return steerCtx.Err()
	}
	select {
	case err := <-handoff.res:
		return err
	case <-active.steerClosed:
		select {
		case err := <-handoff.res:
			return err
		default:
			return errors.New("antigravity turn ended before steering was accepted")
		}
	case <-steerCtx.Done():
		select {
		case err := <-handoff.res:
			return err
		default:
			return steerCtx.Err()
		}
	}
}
