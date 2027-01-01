package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

type codexSession struct {
	proc      workerProcess
	transport *ndjsonRPCTransport
	openSpec  ThreadOpenSpec
	threadID  string

	mu                    sync.Mutex
	nativeCaptured        bool
	nativeModel           string
	nativeEffort          string
	currentModel          string
	currentEffort         string
	collabMode            string
	collabDevInstructions *string
	active                *codexActiveTurn
	closed                bool
	closeErr              error
}

type codexActiveTurn struct {
	turnID             string
	items              []NativeItem
	deltas             map[string]*strings.Builder
	itemPaths          map[string][]string
	handledQuestions   map[string]bool
	activeReviews      map[string]struct{}
	guardianEchoBudget int
	onEvent            func(AdapterEvent)
	onInteraction      InteractionHandler
	turnCtx            context.Context
	turnCancel         context.CancelFunc
	done               chan TurnOutcome
	doneOnce           sync.Once
	blockedCode        string
	blockedMsg         string
}

func newCodexSession(proc workerProcess, spec ThreadOpenSpec) *codexSession {
	return &codexSession{
		proc:      proc,
		transport: newNDJSONRPCTransport(proc, ndjsonTransportConfig{}),
		openSpec:  spec,
	}
}

func (s *codexSession) ensureTransportLocked() *ndjsonRPCTransport {
	if s.transport == nil && s.proc != nil {
		s.transport = newNDJSONRPCTransport(s.proc, ndjsonTransportConfig{})
	}
	if s.transport != nil && s.closed {
		s.transport.markClosed(s.closeErr)
	}
	return s.transport
}

func (s *codexSession) startIO() {
	s.mu.Lock()
	tr := s.ensureTransportLocked()
	s.mu.Unlock()
	if tr == nil {
		return
	}
	tr.startReading(
		func(line string) { s.handleMessage([]byte(line)) },
		func(_ error) { _ = s.close() },
	)
}

func (s *codexSession) readLoop() {
	s.mu.Lock()
	tr := s.ensureTransportLocked()
	s.mu.Unlock()
	if tr == nil {
		_ = s.close()
		return
	}
	tr.readStdout(
		func(line string) { s.handleMessage([]byte(line)) },
		func(_ error) { _ = s.close() },
	)
}

func (s *codexSession) handshake(ctx context.Context, spec ThreadOpenSpec) (codexThreadOpenResult, bool, error) {
	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	stopKill := context.AfterFunc(initCtx, func() {
		_ = s.proc.Stdin().Close()
		_ = s.proc.Kill()
	})
	if _, err := s.request(initCtx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "asterhand", "version": "1.0"},
		"capabilities": map[string]any{"experimentalApi": true},
	}); err != nil {
		stopKill()
		return codexThreadOpenResult{}, false, fmt.Errorf("codex initialize failed: %w", err)
	}
	if err := s.notify("initialized", nil); err != nil {
		stopKill()
		return codexThreadOpenResult{}, false, fmt.Errorf("codex initialized notify failed: %w", err)
	}
	sandbox, _, approvalPolicy, reviewer := codexTurnPolicies(spec.AccessMode, spec.ApprovalMode, spec.SessionAutoApprove, spec.WorkspaceRoot)
	method, params, freshThread := buildCodexThreadOpenRequest(spec, sandbox, approvalPolicy, reviewer)
	raw, err := s.request(initCtx, method, params)
	if err != nil {
		stopKill()
		if !freshThread {
			return codexThreadOpenResult{}, false, fmt.Errorf("native_session_unrecoverable: %w", err)
		}
		return codexThreadOpenResult{}, false, fmt.Errorf("codex thread/start failed: %w", err)
	}
	opened, err := parseCodexThreadOpenResponse(raw, freshThread)
	if err != nil {
		stopKill()
		return codexThreadOpenResult{}, false, err
	}
	if !stopKill() || initCtx.Err() != nil {
		return codexThreadOpenResult{}, false, initCtx.Err()
	}
	return opened, freshThread, nil
}

func (s *codexSession) applyOpenedMetadata(spec ThreadOpenSpec, opened codexThreadOpenResult, freshThread bool) (bool, string, string) {
	seededDefaults := spec.NativeDefaultsCaptured || strings.TrimSpace(spec.NativeDefaultModel) != "" || strings.TrimSpace(spec.NativeDefaultReasoningEffort) != ""
	s.mu.Lock()
	defer s.mu.Unlock()
	s.threadID = opened.threadID
	s.currentModel = opened.model
	s.currentEffort = opened.effort
	s.collabMode = opened.collabMode
	s.collabDevInstructions = opened.collabDevInstr
	if seededDefaults {
		s.nativeCaptured = true
		s.nativeModel = strings.TrimSpace(spec.NativeDefaultModel)
		s.nativeEffort = strings.ToLower(strings.TrimSpace(spec.NativeDefaultReasoningEffort))
	} else if freshThread {
		s.nativeCaptured = true
		s.nativeModel = opened.model
		s.nativeEffort = opened.effort
	}
	return s.nativeCaptured, s.nativeModel, s.nativeEffort
}

func (s *codexSession) recordStartedTurn(at *codexActiveTurn, turnID string, plan codexTurnConfigPlan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at.turnID = turnID
	if plan.useCollabReset {
		s.currentModel = plan.resetModel
		s.currentEffort = ""
		return
	}
	if plan.sendModel {
		s.currentModel = plan.wantModel
	}
	if plan.sendEffort {
		s.currentEffort = plan.wantEffort
	}
}

func (s *codexSession) planTurnConfigLocked(spec TurnStartSpec) codexTurnConfigPlan {
	wantModel := firstNonEmpty(spec.Model, s.openSpec.Model, s.nativeModel)
	wantEffort := strings.ToLower(firstNonEmpty(spec.ReasoningEffort, s.openSpec.ReasoningEffort, s.nativeEffort))
	resetEffortToAuto := s.nativeCaptured && wantEffort == "" && s.currentEffort != ""
	resetModel := firstNonEmpty(wantModel, s.currentModel)
	useCollabReset := resetEffortToAuto && resetModel != ""
	var collabDevInstr any
	if s.collabDevInstructions != nil {
		collabDevInstr = *s.collabDevInstructions
	}
	return codexTurnConfigPlan{
		wantModel:      wantModel,
		wantEffort:     wantEffort,
		resetModel:     resetModel,
		collabMode:     firstNonEmpty(s.collabMode, "default"),
		collabDevInstr: collabDevInstr,
		useCollabReset: useCollabReset,
		sendModel:      !useCollabReset && wantModel != "" && wantModel != s.currentModel,
		sendEffort:     !useCollabReset && wantEffort != "" && wantEffort != s.currentEffort,
	}
}

func (s *codexSession) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return s.requestWithGuard(ctx, method, params, 0, nil, false)
}

func (s *codexSession) requestWithGuard(ctx context.Context, method string, params any, maxWireBytes int, beforeWrite func() error, postWriteAckWait bool) (json.RawMessage, error) {
	s.mu.Lock()
	closed := s.closed
	closeErr := s.closeErr
	tr := s.ensureTransportLocked()
	s.mu.Unlock()
	if closed || tr == nil {
		if ctx != nil {
			if cErr := ctx.Err(); cErr != nil {
				return nil, fmt.Errorf("%w: %v", ErrPreStartFailed, cErr)
			}
		}
		if closeErr == nil {
			closeErr = errors.New("codex session closed")
		}
		return nil, fmt.Errorf("%w: %v", ErrPreStartFailed, closeErr)
	}

	id, ch, err := tr.sendRequestFrame(ctx, func(id int64) any {
		return map[string]any{"id": id, "method": method, "params": params}
	}, maxWireBytes, nil, "codex session closed", true, beforeWrite, nil)
	if err != nil {
		return nil, err
	}
	if postWriteAckWait {
		return s.awaitPostWriteAck(ctx, tr, id, ch)
	}
	select {
	case <-ctx.Done():
		tr.deletePending(id)
		return nil, ctx.Err()
	case rep := <-ch:
		return rep.result, rep.err
	}
}

// Once the turn/start frame has been written to stdin, decouple ACK reception
// from pre-write context cancellation so late ACKs arriving during the interrupt
// grace window or just before ForceKill still reach startCh / watchLateStartResult.
func (s *codexSession) awaitPostWriteAck(ctx context.Context, tr *ndjsonRPCTransport, id int64, ch <-chan rpcReply) (json.RawMessage, error) {
	waitDur := 30 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		rem := time.Until(dl)
		if rem <= 0 {
			select {
			case rep := <-ch:
				return rep.result, rep.err
			default:
				tr.deletePending(id)
				return nil, context.DeadlineExceeded
			}
		}
		if rem < waitDur {
			waitDur = rem
		}
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	select {
	case rep := <-ch:
		return rep.result, rep.err
	case <-timer.C:
		tr.deletePending(id)
		return nil, context.DeadlineExceeded
	}
}

func (s *codexSession) notify(method string, params any) error {
	obj := map[string]any{"method": method}
	if params != nil {
		obj["params"] = params
	}
	s.mu.Lock()
	tr := s.ensureTransportLocked()
	s.mu.Unlock()
	if tr == nil {
		return errors.New("codex session closed")
	}
	return tr.writeJSON(obj)
}

func (s *codexSession) writeJSON(v any) error {
	s.mu.Lock()
	tr := s.ensureTransportLocked()
	s.mu.Unlock()
	if tr == nil {
		return errors.New("codex session closed")
	}
	return tr.writeJSON(v)
}

func (s *codexSession) clearActive(at *codexActiveTurn) {
	s.mu.Lock()
	if s.active == at {
		s.active = nil
	}
	s.mu.Unlock()
}

func (s *codexSession) close() error {
	s.mu.Lock()
	s.closed = true
	if s.closeErr == nil {
		s.closeErr = errors.New("codex process closed")
	}
	closeErr := s.closeErr
	tr := s.transport
	active := s.active
	s.active = nil
	var activeTurnID string
	var activeItems []NativeItem
	if active != nil {
		activeTurnID = active.turnID
		activeItems = append([]NativeItem(nil), active.items...)
	}
	proc := s.proc
	s.mu.Unlock()

	if tr != nil {
		tr.closeAndDrain(closeErr, func(id int64, err error) rpcReply {
			return rpcReply{id: id, err: err, localClose: true}
		})
	}
	var killErr error
	if proc != nil {
		_ = proc.Stdin().Close()
		killErr = proc.Kill()
	}
	if active != nil {
		out := TurnOutcome{
			State:        TurnInterrupted,
			NativeTurnID: activeTurnID,
			Items:        activeItems,
			ErrorCode:    "interrupted",
			ErrorMessage: "Codex process terminated before turn completion",
			LocalClose:   true,
			StopErr:      killErr,
		}
		if killErr != nil {
			out.ErrorCode = "process_stop_unconfirmed"
			out.ErrorMessage = fmt.Sprintf("Codex process termination could not be confirmed: %v", killErr)
		}
		active.doneOnce.Do(func() {
			if active.turnCancel != nil {
				active.turnCancel()
			}
			active.done <- out
			close(active.done)
		})
	}
	return killErr
}

func (s *codexSession) handleMessage(raw []byte) {
	var env codexRPCEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}
	if env.ID != nil && env.Method == "" {
		var id int64
		if err := json.Unmarshal(*env.ID, &id); err != nil {
			return
		}
		s.mu.Lock()
		tr := s.transport
		s.mu.Unlock()
		if tr == nil {
			return
		}
		rep := rpcReply{id: id, result: env.Result}
		if env.Error != nil {
			rep = rpcReply{id: id, err: fmt.Errorf("codex rpc error %d: %s", env.Error.Code, env.Error.Message)}
		}
		tr.resolvePending(id, rep)
		return
	}
	if env.ID != nil && env.Method != "" {
		s.handleServerRequest(*env.ID, env.Method, env.Params)
		return
	}
	if env.Method != "" {
		s.handleNotification(env.Method, env.Params)
	}
}

func (s *codexSession) handleServerRequest(rawID json.RawMessage, method string, params json.RawMessage) {
	s.mu.Lock()
	active := s.active
	var handler InteractionHandler
	var turnCtx context.Context
	var itemPaths map[string][]string
	if active != nil {
		handler = active.onInteraction
		turnCtx = active.turnCtx
		if len(active.itemPaths) > 0 {
			itemPaths = make(map[string][]string, len(active.itemPaths))
			for k, v := range active.itemPaths {
				itemPaths[k] = append([]string(nil), v...)
			}
		}
	}
	s.mu.Unlock()

	if handler != nil && active != nil {
		req := parseCodexInteractionRequestWithItems(method, params, itemPaths)
		if turnCtx == nil {
			turnCtx = context.Background()
		}
		go s.resolveServerInteraction(rawID, method, params, req, active, handler, turnCtx)
		return
	}
	s.rejectUnhandledServerRequest(rawID, method)
}

func (s *codexSession) resolveServerInteraction(
	rawID json.RawMessage, method string, params json.RawMessage,
	req InteractionRequest, active *codexActiveTurn, handler InteractionHandler, turnCtx context.Context,
) {
	dec, err := handler(turnCtx, req)
	if err != nil {
		dec = InteractionDecision{Decision: DecisionCancelTurn, Message: err.Error()}
	}
	res, rpcErr, shouldInterrupt := buildCodexInteractionReply(method, params, req, dec)
	if rpcErr != nil {
		_ = s.writeJSON(map[string]any{"id": rawID, "error": rpcErr})
	} else {
		_ = s.writeJSON(map[string]any{"id": rawID, "result": res})
	}
	if !shouldInterrupt {
		return
	}
	s.mu.Lock()
	tid := ""
	if s.active == active {
		if dec.Actor == "policy" {
			if req.Kind == InteractionInput {
				s.active.blockedCode = TurnBlockedUserInput
			} else {
				s.active.blockedCode = TurnBlockedApproval
			}
			s.active.blockedMsg = firstNonEmpty(dec.Message, "Blocked interactive request")
		}
		tid = s.active.turnID
	}
	s.mu.Unlock()
	if tid != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = s.request(ctx, "turn/interrupt", map[string]any{"threadId": s.threadID, "turnId": tid})
	}
}

func (s *codexSession) rejectUnhandledServerRequest(rawID json.RawMessage, method string) {
	isApproval := strings.Contains(method, "Approval") || strings.Contains(method, "requestApproval")
	code := TurnBlockedUserInput
	msg := "Unsupported interactive user input requested by worker: " + method
	if isApproval {
		code = TurnBlockedApproval
		msg = "Unsupported interactive approval requested by worker: " + method
	}
	if method == "item/commandExecution/requestApproval" || method == "item/fileChange/requestApproval" || method == "execCommandApproval" || method == "applyPatchApproval" {
		_ = s.writeJSON(map[string]any{"id": rawID, "result": map[string]any{"decision": "cancel"}})
	} else {
		_ = s.writeJSON(map[string]any{"id": rawID, "error": map[string]any{"code": -32001, "message": msg}})
	}
	var tid string
	s.mu.Lock()
	if s.active != nil {
		s.active.blockedCode = code
		s.active.blockedMsg = msg
		tid = s.active.turnID
		if s.active.onEvent != nil {
			s.active.onEvent(AdapterEvent{Kind: "system", Summary: msg})
		}
	}
	s.mu.Unlock()
	if tid != "" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = s.request(ctx, "turn/interrupt", map[string]any{
				"threadId": s.threadID,
				"turnId":   tid,
			})
		}()
	}
}

func (s *codexSession) emitActiveEvent(ev AdapterEvent) {
	s.mu.Lock()
	at := s.active
	if at != nil && at.onEvent != nil {
		at.onEvent(ev)
	}
	s.mu.Unlock()
}

func (s *codexSession) handleNotification(method string, params json.RawMessage) {
	switch method {
	case "guardianWarning":
		s.handleGuardianWarningNotification(params)
	case "item/autoApprovalReview/started":
		s.handleAutoApprovalStartedNotification(params)
	case "item/autoApprovalReview/completed":
		s.handleAutoApprovalCompletedNotification(params)
	case "item/agentMessage/delta":
		s.handleAgentDeltaNotification(params)
	case "item/started":
		s.handleItemStartedNotification(params)
	case "item/completed":
		s.handleItemCompletedNotification(params)
	case "turn/completed":
		s.handleTurnCompletedNotification(params)
	default:
		if strings.HasSuffix(method, "Delta") || strings.HasSuffix(method, "/delta") {
			s.emitActiveEvent(AdapterEvent{Kind: "delta", Bytes: len(params)})
		}
	}
}

func (s *codexSession) handleGuardianWarningNotification(params json.RawMessage) {
	summary, isEcho, ok := parseCodexGuardianWarning(params)
	if !ok {
		return
	}
	s.mu.Lock()
	at := s.active
	if at != nil {
		if isEcho && len(at.activeReviews) > 0 && at.guardianEchoBudget > 0 {
			at.guardianEchoBudget--
			s.mu.Unlock()
			return
		}
		if at.onEvent != nil {
			at.onEvent(AdapterEvent{Kind: "approval_auto", Summary: summary})
		}
	}
	s.mu.Unlock()
}

func (s *codexSession) handleAutoApprovalStartedNotification(params json.RawMessage) {
	turnID, reviewID, summary, ok := parseCodexAutoApprovalStarted(params)
	if !ok {
		return
	}
	s.mu.Lock()
	at := s.active
	if at != nil && (at.turnID == "" || at.turnID == turnID) {
		if reviewID != "" {
			if at.activeReviews == nil {
				at.activeReviews = map[string]struct{}{}
			}
			if _, exists := at.activeReviews[reviewID]; !exists {
				at.activeReviews[reviewID] = struct{}{}
				at.guardianEchoBudget++
			}
		}
		if at.onEvent != nil {
			at.onEvent(AdapterEvent{
				Kind:       "approval_auto",
				ItemID:     codexReviewItemID(reviewID),
				ToolStatus: "running",
				Summary:    summary,
			})
		}
	}
	s.mu.Unlock()
}

func (s *codexSession) handleAutoApprovalCompletedNotification(params json.RawMessage) {
	turnID, reviewID, toolStatus, summary, ok := parseCodexAutoApprovalCompleted(params)
	if !ok {
		return
	}
	s.mu.Lock()
	at := s.active
	if at != nil && (at.turnID == "" || at.turnID == turnID) {
		if reviewID != "" && at.activeReviews != nil {
			delete(at.activeReviews, reviewID)
			if at.guardianEchoBudget > len(at.activeReviews) {
				at.guardianEchoBudget = len(at.activeReviews)
			}
		}
		if at.onEvent != nil {
			at.onEvent(AdapterEvent{
				Kind:       "approval_auto",
				ItemID:     codexReviewItemID(reviewID),
				ToolStatus: toolStatus,
				Summary:    summary,
			})
		}
	}
	s.mu.Unlock()
}

func (s *codexSession) handleAgentDeltaNotification(params json.RawMessage) {
	var p codexAgentDeltaNotification
	if json.Unmarshal(params, &p) != nil {
		return
	}
	s.mu.Lock()
	at := s.active
	if at != nil && (at.turnID == "" || at.turnID == p.TurnID) {
		if at.deltas[p.ItemID] == nil {
			at.deltas[p.ItemID] = &strings.Builder{}
		}
		at.deltas[p.ItemID].WriteString(p.Delta)
		if at.onEvent != nil {
			at.onEvent(AdapterEvent{Kind: "delta", ItemID: p.ItemID, Summary: "streaming", VisibleDelta: p.Delta, Bytes: len(p.Delta)})
		}
	}
	s.mu.Unlock()
}

func (s *codexSession) handleItemStartedNotification(params json.RawMessage) {
	var p codexItemNotification
	if json.Unmarshal(params, &p) != nil {
		return
	}
	var changePaths []string
	if p.Item.Type == "fileChange" && p.Item.ID != "" && len(p.Item.Changes) > 0 {
		for _, ch := range p.Item.Changes {
			changePaths = appendUniquePath(changePaths, ch.Path)
			if ch.Kind != nil {
				changePaths = appendUniquePath(changePaths, ch.Kind.MovePath)
			}
		}
	}
	kind, summary, ok := summarizeCodexItem(p.Item)
	ev := AdapterEvent{Kind: "progress", ItemID: p.Item.ID, Phase: p.Item.Phase, Summary: summary}
	if isCodexToolItemType(p.Item.Type) {
		ev.Kind = kind
		ev.ToolStatus = "running"
	}
	s.mu.Lock()
	at := s.active
	if at != nil && (at.turnID == "" || at.turnID == p.TurnID) {
		if len(changePaths) > 0 {
			if at.itemPaths == nil {
				at.itemPaths = map[string][]string{}
			}
			at.itemPaths[p.Item.ID] = changePaths
		}
		if ok && summary != "" && at.onEvent != nil {
			at.onEvent(ev)
		}
	}
	s.mu.Unlock()
}

func (s *codexSession) handleItemCompletedNotification(params json.RawMessage) {
	var p codexItemNotification
	if json.Unmarshal(params, &p) != nil {
		return
	}
	it, isAsyncQuestion := buildCodexCompletedNativeItem(p.Item)
	s.mu.Lock()
	at := s.active
	if at != nil && (at.turnID == "" || at.turnID == p.TurnID) {
		at.items = append(at.items, it)
		if at.onEvent != nil {
			if kind, summary, ok := summarizeCodexItem(p.Item); ok {
				toolStatus, exitCode := codexCompletedEventMeta(p.Item)
				at.onEvent(AdapterEvent{
					Kind:       kind,
					ItemID:     it.ItemID,
					Phase:      it.Phase,
					Summary:    summary,
					ToolStatus: toolStatus,
					ExitCode:   exitCode,
					Item:       &it,
				})
			}
		}
	}
	s.mu.Unlock()
	if isAsyncQuestion && at != nil {
		handleCodexAsyncQuestions(s, at, p.Item)
	}
}

func (s *codexSession) handleTurnCompletedNotification(params json.RawMessage) {
	var p codexTurnCompletedNotification
	if json.Unmarshal(params, &p) != nil {
		return
	}
	s.mu.Lock()
	at := s.active
	if at != nil && (at.turnID == "" || at.turnID == p.Turn.ID) {
		state := mapCodexTurnStatus(p.Turn.Status)
		errCode, errMsg := "", ""
		if at.blockedCode != "" {
			state = at.blockedCode
			errCode = at.blockedCode
			errMsg = at.blockedMsg
		} else if p.Turn.Error != nil && p.Turn.Error.Message != "" {
			errCode = "native_turn_error"
			errMsg = p.Turn.Error.Message
		}
		s.finishActiveLocked(at, TurnOutcome{
			State:        state,
			NativeTurnID: p.Turn.ID,
			Items:        append([]NativeItem(nil), at.items...),
			ErrorCode:    errCode,
			ErrorMessage: errMsg,
		})
	}
	s.mu.Unlock()
}

func (s *codexSession) finishActiveLocked(at *codexActiveTurn, outcome TurnOutcome) {
	if s.active == at {
		s.active = nil
	}
	at.doneOnce.Do(func() {
		if at.turnCancel != nil {
			at.turnCancel()
		}
		at.done <- outcome
		close(at.done)
	})
}
