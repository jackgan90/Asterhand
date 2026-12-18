package workers

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
)

type pendingInteraction struct {
	mu              sync.Mutex
	view            InteractionView
	resolved        bool
	ctx             context.Context
	rt              *runningTurn
	decisionCh      chan InteractionDecision
	escalateStop    chan struct{}
	escalateResetCh chan time.Duration
	escalateOnce    sync.Once
}

func (pi *pendingInteraction) resetEscalationTimer(d time.Duration) {
	if pi.escalateResetCh == nil {
		return
	}
	select {
	case pi.escalateResetCh <- d:
	default:
		select {
		case <-pi.escalateResetCh:
		default:
		}
		select {
		case pi.escalateResetCh <- d:
		default:
		}
	}
}

func (pi *pendingInteraction) stopEscalationTimer() {
	pi.escalateOnce.Do(func() {
		if pi.escalateStop != nil {
			close(pi.escalateStop)
		}
	})
}

func (pi *pendingInteraction) claim() bool {
	pi.mu.Lock()
	if pi.resolved {
		pi.mu.Unlock()
		return false
	}
	pi.resolved = true
	pi.mu.Unlock()
	pi.stopEscalationTimer()
	return true
}

func (pi *pendingInteraction) deliver(dec InteractionDecision) {
	pi.decisionCh <- dec
}

func (pi *pendingInteraction) resolve(dec InteractionDecision) bool {
	if !pi.claim() {
		return false
	}
	pi.deliver(dec)
	return true
}

func (pi *pendingInteraction) markResolved() bool {
	return pi.claim()
}

func (pi *pendingInteraction) isResolved() bool {
	pi.mu.Lock()
	defer pi.mu.Unlock()
	return pi.resolved
}

func (pi *pendingInteraction) snapshot() InteractionView {
	pi.mu.Lock()
	defer pi.mu.Unlock()
	v := pi.view
	if len(v.Paths) > 0 {
		v.Paths = append([]string(nil), v.Paths...)
	}
	if len(v.Questions) > 0 {
		qs := make([]InteractionQuestion, len(v.Questions))
		for i, q := range v.Questions {
			if len(q.Options) > 0 {
				q.Options = append([]InteractionOption(nil), q.Options...)
			}
			qs[i] = q
		}
		v.Questions = qs
	}
	return v
}

func hasSecretQuestion(questions []InteractionQuestion) bool {
	for _, q := range questions {
		if q.IsSecret {
			return true
		}
	}
	return false
}

func defaultInteractionProgress(view InteractionView) string {
	if view.Kind == InteractionInput {
		return "Waiting for input: " + truncateSummary(view.Summary, 120)
	}
	return "Waiting for human approval: " + truncateSummary(view.Summary, 120)
}

func resolvedInteractionProgress(kind, decision string) string {
	if kind == InteractionApproval {
		return fmt.Sprintf("Approval resolved (%s); resuming...", decision)
	}
	return "Input delivered; resuming..."
}

func (s *Service) pendingListForTurnLocked(turnID string) []*pendingInteraction {
	type item struct {
		pi   *pendingInteraction
		view InteractionView
	}
	var list []item
	for _, pi := range s.interactions {
		if pi.isResolved() {
			continue
		}
		v := pi.snapshot()
		if v.TurnID == turnID {
			list = append(list, item{pi: pi, view: v})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return compareInteractionView(list[i].view, list[j].view)
	})
	out := make([]*pendingInteraction, len(list))
	for i := range list {
		out[i] = list[i].pi
	}
	return out
}

func (s *Service) pendingForTurnLocked(turnID string) *InteractionView {
	list := s.pendingListForTurnLocked(turnID)
	if len(list) == 0 {
		return nil
	}
	v := list[0].snapshot()
	return &v
}

// syncTurnInteractionStateLocked derives the turn's waiting/running state and
// timeout pause window strictly from the entire unresolved interaction set for
// turnID. waitingProgress applies only when updating a waiting turn (e.g. defer);
// resumingProgress applies only when the last pending interaction resolves.
// Caller must hold s.mu.
func (s *Service) syncTurnInteractionStateLocked(turnID string, rt *runningTurn, waitingProgress, resumingProgress string, now time.Time, resumeRunning bool) {
	if rt == nil {
		rt = s.activeTurns[turnID]
	}
	remaining := s.pendingListForTurnLocked(turnID)
	if len(remaining) > 0 {
		if rt != nil && rt.waitingSince.IsZero() {
			rt.waitingSince = now
		}
		head := remaining[0].snapshot()
		nextState := TurnWaitingInput
		if head.Kind == InteractionApproval {
			nextState = TurnWaitingApproval
		}
		if cur, err := s.store.GetTurn(turnID); err == nil && !IsTurnTerminal(cur.State) && cur.State != TurnReconcile {
			prevState := cur.State
			prevReqID := ""
			if cur.PendingInteraction != nil {
				prevReqID = cur.PendingInteraction.RequestID
			}
			cur.State = nextState
			cur.PendingInteraction = &head
			if waitingProgress != "" {
				cur.Progress = waitingProgress
			} else if prevReqID != head.RequestID || prevState != nextState || cur.Progress == "" {
				cur.Progress = defaultInteractionProgress(head)
			}
			cur.UpdatedAt = now
			if s.store.SaveTurn(cur) == nil && rt != nil {
				rt.lastProgress = cur.Progress
			}
		}
		return
	}

	if rt != nil {
		if !rt.waitingSince.IsZero() {
			rt.pausedTotal += now.Sub(rt.waitingSince)
			rt.waitingSince = time.Time{}
		}
		rt.lastEventAt = now
	}
	if cur, err := s.store.GetTurn(turnID); err == nil && !IsTurnTerminal(cur.State) && cur.State != TurnReconcile {
		cur.PendingInteraction = nil
		if resumeRunning {
			cur.State = TurnRunning
			if resumingProgress != "" {
				cur.Progress = resumingProgress
			}
		}
		cur.UpdatedAt = now
		if s.store.SaveTurn(cur) == nil && rt != nil {
			rt.lastProgress = cur.Progress
		}
	}
}

func (s *Service) evaluateApprovalAutoPolicy(turnID string, effWorker Worker, req InteractionRequest, risk RiskAssessment) (InteractionDecision, bool) {
	if req.Kind != InteractionApproval {
		return InteractionDecision{}, false
	}
	if risk.HardDeny {
		s.appendInteractionLog(turnID, "approval_denied", fmt.Sprintf("Blocked escalation (%s): %s", req.ToolName, strings.Join(risk.Reasons, "; ")))
		return InteractionDecision{Decision: DecisionDeny, Message: strings.Join(risk.Reasons, "; "), Actor: "policy"}, true
	}
	if effWorker.ApprovalMode == ApprovalModeStrictDeny {
		s.appendInteractionLog(turnID, "approval_denied", fmt.Sprintf("Strict-deny policy blocked approval request (%s)", firstNonEmptyStr(req.Summary, req.ToolName)))
		return InteractionDecision{Decision: DecisionCancelTurn, Message: "Approval rejected under strict_deny approval_mode", Actor: "policy"}, true
	}
	if effWorker.SessionAutoApprove && !risk.HardRedline {
		s.appendInteractionLog(turnID, "approval_auto", fmt.Sprintf("Session auto-approved %s: %s", firstNonEmptyStr(req.ToolName, "action"), firstNonEmptyStr(req.Summary, truncateSummary(req.Command, 120))))
		return InteractionDecision{Decision: DecisionAllowOnce, Actor: "policy"}, true
	}
	return InteractionDecision{}, false
}

func buildInteractionView(reqID string, effWorker Worker, turnID string, req InteractionRequest, risk RiskAssessment, isSecretInput bool, now time.Time) InteractionView {
	summary := strings.TrimSpace(req.Summary)
	if summary == "" {
		if req.Kind == InteractionInput && len(req.Questions) > 0 {
			summary = truncateSummary(req.Questions[0].Question, 160)
		} else {
			summary = firstNonEmptyStr(truncateSummary(req.Command, 160), req.ToolName, "Interactive request")
		}
	}
	view := InteractionView{
		RequestID:        reqID,
		Kind:             req.Kind,
		WorkerID:         effWorker.ID,
		WorkerAlias:      effWorker.Alias,
		WorkspaceID:      effWorker.WorkspaceID,
		WorkspaceRoot:    effWorker.WorkspaceRoot,
		HarnessID:        effWorker.HarnessID,
		TurnID:           turnID,
		ToolName:         req.ToolName,
		Summary:          summary,
		Command:          req.Command,
		Paths:            append([]string(nil), req.Paths...),
		Reason:           strings.TrimSpace(req.Reason),
		RiskLevel:        risk.RiskLevel,
		HardRedline:      risk.HardRedline,
		OutsideWorkspace: risk.OutsideWorkspace,
		AllowSessionOK:   req.Kind == InteractionApproval && !risk.HardRedline,
		ExplicitRequired: req.ExplicitRequired,
		Questions:        req.Questions,
		VisibleToHuman:   req.Kind == InteractionApproval || isSecretInput,
		CreatedAt:        now,
	}
	if len(risk.Reasons) > 0 && view.Reason == "" {
		view.Reason = strings.Join(risk.Reasons, "; ")
	}
	return view
}

// handleTurnInteraction is called by adapters (from a worker goroutine, never
// holding adapter stdio locks) whenever a native harness requests permission
// approval or user input.
func (s *Service) handleTurnInteraction(ctx context.Context, rt *runningTurn, w *Worker, t *Turn, req InteractionRequest) (InteractionDecision, error) {
	if req.Kind == "" {
		req.Kind = InteractionApproval
	}
	now := s.now().UTC()
	turnID := t.ID

	// Read latest worker flags (e.g. session_auto_approve toggled by human) into a local snapshot.
	effWorker := *w
	if curWorker, err := s.store.GetWorker(w.ID); err == nil {
		effWorker = curWorker
	}

	risk := EvaluateInteractionRisk(s.home, effWorker.WorkspaceRoot, effWorker.AccessMode, req)
	if dec, handled := s.evaluateApprovalAutoPolicy(turnID, effWorker, req, risk); handled {
		return dec, nil
	}

	reqID := "wir_" + model.ID()
	isSecretInput := req.Kind == InteractionInput && hasSecretQuestion(req.Questions)
	view := buildInteractionView(reqID, effWorker, turnID, req, risk, isSecretInput, now)

	pi := &pendingInteraction{
		view:            view,
		ctx:             ctx,
		rt:              rt,
		decisionCh:      make(chan InteractionDecision, 1),
		escalateStop:    make(chan struct{}),
		escalateResetCh: make(chan time.Duration, 1),
	}

	waitState := TurnWaitingApproval
	progressMsg := defaultInteractionProgress(view)
	var grace time.Duration
	if req.Kind == InteractionInput {
		waitState = TurnWaitingInput
		if !isSecretInput {
			grace = s.budgets.InputCallerGrace
			if grace <= 0 {
				grace = 15 * time.Second
			}
			escAt := now.Add(grace)
			pi.view.EscalateAt = &escAt
		}
	}

	s.mu.Lock()
	if rt.cancelled || ctx.Err() != nil {
		s.mu.Unlock()
		return InteractionDecision{Decision: DecisionCancelTurn, Actor: "system"}, nil
	}
	s.interactions[reqID] = pi
	s.syncTurnInteractionStateLocked(turnID, rt, "", "", now, false)
	s.mu.Unlock()

	s.appendInteractionLog(turnID, waitState, progressMsg)
	s.notifyWaiters(turnID)
	s.notifyInteractionsChanged()

	if req.Kind == InteractionInput && !isSecretInput {
		s.startEscalationTimer(reqID, turnID, pi, rt, grace)
	}

	dec := s.awaitInteractionDecision(ctx, rt, reqID, turnID, req, pi)
	pi.stopEscalationTimer()
	if isSecretInput && dec.Decision == DecisionAnswer {
		if err := s.ensureTurnSecretInputPersisted(turnID); err != nil {
			dec = InteractionDecision{Decision: DecisionCancelTurn, Message: "Failed to persist secret-input protection flag", Actor: "policy"}
		}
	}

	s.appendInteractionLog(turnID, "interaction_resolved", formatDecisionLog(req, dec))
	s.notifyWaiters(turnID)
	s.notifyInteractionsChanged()
	return dec, nil
}

func (s *Service) startEscalationTimer(reqID, turnID string, pi *pendingInteraction, rt *runningTurn, grace time.Duration) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		timer := time.NewTimer(grace)
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
				s.escalateInteractionToHuman(reqID, turnID, "")
				return
			case newDur := <-pi.escalateResetCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(newDur)
			case <-pi.escalateStop:
				return
			case <-rt.cancelCh:
				return
			}
		}
	}()
}

func (s *Service) awaitInteractionDecision(ctx context.Context, rt *runningTurn, reqID, turnID string, req InteractionRequest, pi *pendingInteraction) InteractionDecision {
	waitTimeout := s.budgets.InteractionTimeout
	if waitTimeout <= 0 {
		waitTimeout = 30 * time.Minute
	}
	timeoutTimer := time.NewTimer(waitTimeout)
	defer timeoutTimer.Stop()

	var fallback InteractionDecision
	select {
	case dec := <-pi.decisionCh:
		return dec
	case <-rt.cancelCh:
		fallback = InteractionDecision{Decision: DecisionCancelTurn, Message: "Turn cancelled while waiting for interaction", Actor: "policy"}
	case <-ctx.Done():
		fallback = InteractionDecision{Decision: DecisionCancelTurn, Message: "Context cancelled while waiting for interaction", Actor: "policy"}
	case <-timeoutTimer.C:
		fallback = InteractionDecision{Decision: DecisionDeny, Message: "Timed out waiting for user response", Actor: "timeout"}
	}

	// Arbitrate fallback against DecideInteractionHuman / ReplyTurn under s.mu
	// so only one winner can claim pi and commit any associated session grant.
	now := s.now().UTC()
	s.mu.Lock()
	won := pi.claim()
	if won {
		delete(s.interactions, reqID)
		s.syncTurnInteractionStateLocked(turnID, rt, "", resolvedInteractionProgress(req.Kind, fallback.Decision), now, fallback.Decision != DecisionCancelTurn)
	}
	s.mu.Unlock()
	if won {
		return fallback
	}
	return <-pi.decisionCh
}

func (s *Service) markInputObservedByCaller(turnID, requestID string, check func() error) {
	s.mu.Lock()
	var pi *pendingInteraction
	if requestID != "" {
		if cand, ok := s.interactions[requestID]; ok && !cand.isResolved() && cand.snapshot().TurnID == turnID {
			pi = cand
		}
	} else {
		for _, cand := range s.pendingListForTurnLocked(turnID) {
			if cand.snapshot().Kind == InteractionInput {
				pi = cand
				break
			}
		}
	}
	s.mu.Unlock()
	if pi == nil {
		return
	}

	claimedGrace := s.budgets.InputClaimedGrace
	if claimedGrace <= 0 {
		base := s.budgets.InputCallerGrace
		if base <= 0 {
			base = 15 * time.Second
		}
		if base >= time.Second {
			claimedGrace = 30 * time.Second
		} else {
			claimedGrace = 2 * base
		}
	}

	now := s.now().UTC()
	nextAt := now.Add(claimedGrace)
	pi.mu.Lock()
	if pi.resolved || pi.view.Kind != InteractionInput || pi.view.VisibleToHuman || pi.view.ClaimedByCaller || check != nil && check() != nil {
		pi.mu.Unlock()
		return
	}
	pi.view.ClaimedByCaller = true
	pi.view.EscalateAt = &nextAt
	pi.mu.Unlock()

	pi.resetEscalationTimer(claimedGrace)
	s.mu.Lock()
	s.syncTurnInteractionStateLocked(turnID, nil, "", "", now, false)
	s.mu.Unlock()
	s.notifyInteractionsChanged()
}

func (s *Service) escalateInteractionToHuman(requestID, turnID, note string) bool {
	s.mu.Lock()
	pi, ok := s.interactions[requestID]
	s.mu.Unlock()
	if !ok {
		return false
	}
	pi.mu.Lock()
	if pi.resolved || pi.view.VisibleToHuman {
		pi.mu.Unlock()
		return false
	}
	pi.view.VisibleToHuman = true
	pi.view.EscalateAt = nil
	if trimmed := truncateSummary(strings.TrimSpace(note), 1000); trimmed != "" {
		pi.view.EscalationNote = trimmed
	}
	pi.mu.Unlock()
	pi.stopEscalationTimer()

	now := s.now().UTC()
	s.mu.Lock()
	s.syncTurnInteractionStateLocked(turnID, nil, "", "", now, false)
	s.mu.Unlock()
	s.notifyWaiters(turnID)
	s.notifyInteractionsChanged()
	return true
}

func (s *Service) ensureTurnSecretInputPersisted(turnID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.store.GetTurn(turnID)
	if err != nil {
		return err
	}
	if cur.HasSecretInput {
		return nil
	}
	cur.HasSecretInput = true
	cur.UpdatedAt = s.now().UTC()
	return s.store.SaveTurn(cur)
}

func (s *Service) pendingForTurn(turnID string) *InteractionView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pendingForTurnLocked(turnID)
}

func (s *Service) appendInteractionLog(turnID, kind, summary string) {
	_, _ = s.store.AppendLog(turnID, LogEntry{
		Timestamp: s.now().UTC(),
		Kind:      kind,
		Summary:   truncateSummary(summary, 500),
	})
}

func formatDecisionLog(req InteractionRequest, dec InteractionDecision) string {
	if req.Kind == InteractionInput {
		if dec.Decision == DecisionCancelTurn {
			return fmt.Sprintf("Input cancelled (%s)", dec.Actor)
		}
		if hasSecretQuestion(req.Questions) {
			return fmt.Sprintf("Input answered by %s (secret redacted)", firstNonEmptyStr(dec.Actor, "user"))
		}
		ans := strings.TrimSpace(dec.Text)
		if ans == "" && len(dec.Answers) > 0 {
			for _, vals := range dec.Answers {
				if len(vals) > 0 {
					ans = strings.Join(vals, ", ")
					break
				}
			}
		}
		return fmt.Sprintf("Input answered by %s: %s", firstNonEmptyStr(dec.Actor, "user"), truncateSummary(ans, 140))
	}
	return fmt.Sprintf("Approval %s by %s (%s)", dec.Decision, firstNonEmptyStr(dec.Actor, "user"), firstNonEmptyStr(req.ToolName, "action"))
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
