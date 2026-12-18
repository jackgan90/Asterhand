package workspace

import (
	"context"
	"errors"
	"strings"
	"time"
)

func registerPlatformDescriptors(register func(ToolDescriptor)) {
	for tool, spec := range platformSchema.Tools {
		register(ToolDescriptor{Name: tool, Assistant: true, Semantic: "platform." + spec.Subsystem, Prepare: func(in DescriptorInput) (PreparedPlan, error) {
			readOnly := spec.ReadOnly
			if spec.Actions != nil {
				action, ok := spec.Actions[in.PlatformAction]
				if !ok {
					return PreparedPlan{}, fail("invalid_request")
				}
				readOnly = action.ReadOnly
			} else if in.PlatformAction != "" {
				return PreparedPlan{}, fail("invalid_request")
			}
			if len(in.Targets) != 0 || in.Path != "" || in.NewBytes != 0 {
				return PreparedPlan{}, fail("invalid_request")
			}
			return PreparedPlan{
				Tool: tool, Semantic: "platform." + spec.Subsystem, Platform: true, PlatformReadOnly: readOnly,
				Claims: []ResourceClaim{{Domain: DomainPlatform, Root: "platform", Key: spec.Subsystem, Coverage: CoverageExact, Access: AccessShared}},
			}, nil
		}})
	}
}

func (s *Service) ConfigurePlatformBridge(bridge PlatformBridge) {
	s.mu.Lock()
	s.platformBridge = bridge
	s.mu.Unlock()
}

func (s *Service) recentChatResults(req bridgeRequest) ([]string, error) {
	s.mu.Lock()
	scope := s.scope
	active := func() bool {
		return s.enabled && s.turn != "" && !s.turnCancelled && scope == s.scope &&
			strings.EqualFold(scope.Conversation, req.Conversation) && req.Conversation != "" &&
			(req.Run == "" || req.Run == s.turn)
	}
	if !active() {
		s.mu.Unlock()
		return nil, fail("invalid_turn")
	}
	reader, ok := s.platformBridge.(interface {
		RecentChatResults(string) ([]string, error)
	})
	s.mu.Unlock()
	if !ok {
		return nil, nil
	}
	items, err := reader.RecentChatResults(scope.Conversation)
	if err != nil {
		return nil, err
	}
	if !s.chatPolicy().Chat {
		return nil, fail("not_authorized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !active() {
		return nil, fail("invalid_turn")
	}
	return items, nil
}

func (s *Service) enterPlatformCall(ctx context.Context, req bridgeRequest, action, digest string, timeout time.Duration) (context.Context, *schedEntry, PlatformBridge, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	if s.turn == "" || req.Run != s.turn || !strings.EqualFold(req.Conversation, s.scope.Conversation) {
		return nil, nil, nil, time.Time{}, fail("invalid_turn")
	}
	if !s.enabled || !platformSupported() || s.scope.Policy != s.policy || s.blocked {
		return nil, nil, nil, time.Time{}, fail("not_authorized")
	}
	if s.platformClosed || s.turnCancelled {
		return nil, nil, nil, time.Time{}, fail("cancelled")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, time.Time{}, fail(platformContextCode(err))
	}
	c := s.callsByID[req.ID]
	if c == nil || c.op.Scope != s.scope || c.op.Tool != req.Tool || c.entry == nil || !c.entry.plan.Platform {
		return nil, nil, nil, time.Time{}, fail("invalid_call")
	}
	e := c.entry
	if action != e.platformAction || digest != e.platformDigest || req.PlatformAction != action || req.PlatformDigest != digest {
		return nil, nil, nil, time.Time{}, fail("fingerprint_mismatch")
	}
	if e.platformExecuted {
		return nil, nil, nil, time.Time{}, fail("duplicate_execution")
	}
	if e.admissionClosed || e.phase != PhaseRunning || s.sched.entries[e.id] != e {
		return nil, nil, nil, time.Time{}, fail("cancelled")
	}
	if s.platformBridge == nil {
		return nil, nil, nil, time.Time{}, fail("platform_unavailable")
	}
	ctx, e.cancelFn = context.WithTimeout(ctx, timeout)
	e.platformExecuted = true
	e.inflight++
	s.platformInflight++
	return ctx, e, s.platformBridge, c.op.Started, nil
}

func (s *Service) callPlatform(ctx context.Context, req bridgeRequest) (any, error) {
	args, action, digest, err := normalizePlatformArgs(req.Tool, req.PlatformArgs)
	if err != nil {
		return nil, err
	}
	timeout := 15 * time.Second
	if action == "wait" || req.Tool == "coding_harnesses_list" && args.Bool("include_models") {
		timeout = 30 * time.Second
	}
	ctx, e, bridge, started, err := s.enterPlatformCall(ctx, req, action, digest, timeout)
	if err != nil {
		return nil, err
	}
	outcome := PlatformUnknown
	detail := "platform_failure"
	defer func() { s.leavePlatformCall(e, outcome, detail) }()
	if err = ctx.Err(); err != nil {
		outcome, detail = PlatformCancelled, platformContextCode(err)
		return nil, fail(detail)
	}
	if !s.scopePolicy(e.scope).permitsPlan(e.tool, e.plan) {
		outcome, detail = PlatformFailed, "not_authorized"
		return nil, fail(detail)
	}
	result, err := bridge.Call(ctx, PlatformRequest{
		Source: e.scope.Source, Grant: e.scope.Grant,
		RoleID: e.scope.RoleID, DelegationDepth: e.scope.DelegationDepth,
		Conversation: e.scope.Conversation, Turn: e.scope.Turn,
		Tool: req.Tool, Action: action, OperationID: "chat_" + req.ID[:min(len(req.ID), 32)], Started: started, Args: args,
	})
	outcome = result.Outcome
	if outcome == PlatformNone || outcome == "" {
		switch {
		case err == nil:
			outcome = PlatformCommitted
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			outcome = PlatformCancelled
		default:
			outcome = PlatformFailed
		}
	}
	if err != nil {
		detail = platformContextCode(err)
		var conflict *Error
		if detail == "worktree_busy" && errors.As(err, &conflict) {
			return nil, conflict
		}
		return nil, fail(detail)
	}
	detail = ""
	if !PlatformJSONFits(result.Value) {
		detail = "response_limit"
		if e.plan.PlatformReadOnly {
			outcome = PlatformFailed
		}
		return nil, fail(detail)
	}
	return result.Value, nil
}

func platformContextCode(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	var domain *Error
	if errors.As(err, &domain) {
		return domain.Code
	}
	return "platform_failure"
}

func (s *Service) leavePlatformCall(e *schedEntry, outcome PlatformOutcome, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	if e.cancelFn != nil {
		e.cancelFn()
		e.cancelFn = nil
	}
	e.platformOutcome, e.platformDetail = outcome, detail
	e.inflight--
	s.platformInflight--
	s.sched.broadcastLocked()
}

func (s *Service) finishPlatformPreparation() {
	s.mu.Lock()
	s.sched.mu.Lock()
	s.platformPreparing--
	s.sched.broadcastLocked()
	s.sched.mu.Unlock()
	s.mu.Unlock()
}

// BeginPlatformShutdown signals active calls and closes platform admission
// for the lifetime of the service. It does not wait for domain work.
func (s *Service) BeginPlatformShutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.platformShutdown = true
	s.closePlatformAdmissionLocked("", "runtime_stopped")
}

// DrainPlatform closes platform admission and waits for actual preparation and
// domain work to exit. Only a new turn can reopen a drained workspace service.
func (s *Service) DrainPlatform(ctx context.Context) error {
	return s.drainPlatform(ctx, "", "runtime_stopped")
}

func (s *Service) drainPlatform(ctx context.Context, turn, reason string) error {
	s.mu.Lock()
	if turn != "" && s.turn != turn {
		s.mu.Unlock()
		return nil
	}
	s.closePlatformAdmissionLocked(turn, reason)
	s.mu.Unlock()
	for {
		s.mu.Lock()
		if turn != "" && s.turn != turn || s.platformPreparing == 0 && s.platformInflight == 0 {
			s.mu.Unlock()
			return nil
		}
		s.sched.mu.Lock()
		notify := s.sched.notify
		s.sched.mu.Unlock()
		s.mu.Unlock()
		select {
		case <-notify:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *Service) closePlatformAdmissionLocked(turn, reason string) {
	s.platformClosed = true
	s.sched.mu.Lock()
	for _, e := range s.sched.entries {
		if !isPlatformTool(e.tool) || turn != "" && e.scope.Turn != turn {
			continue
		}
		e.admissionClosed = true
		if e.cancelReason == "" {
			e.cancelReason = reason
		}
		if e.cancelFn != nil {
			e.cancelFn()
		}
	}
	s.sched.broadcastLocked()
	s.sched.mu.Unlock()
}

func (s *Service) finishPlatformTurn(turn, reason string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.drainPlatform(ctx, turn, reason); err != nil {
		return err
	}
	s.sched.mu.Lock()
	var ids []string
	for id, e := range s.sched.entries {
		if e.scope.Turn == turn && isPlatformTool(e.tool) {
			ids = append(ids, id)
		}
	}
	s.sched.mu.Unlock()
	var result error
	for _, id := range ids {
		_, err := s.End(id, "cancelled", reason)
		if Code(err) != "not_found" {
			result = errors.Join(result, err)
		}
	}
	return result
}

func platformEndState(e *schedEntry, state, detail string) (string, string) {
	switch e.platformOutcome {
	case PlatformCommitted:
		return "completed", ""
	case PlatformFailed:
		return "failed", e.platformDetail
	case PlatformCancelled:
		if e.cancelReason != "" {
			return "cancelled", e.cancelReason
		}
		return "cancelled", e.platformDetail
	case PlatformUnknown:
		return "unknown", e.platformDetail
	}
	if e.cancelReason != "" {
		detail = e.cancelReason
	}
	if e.plan.PlatformReadOnly && e.cancelReason != "" {
		return "cancelled", detail
	}
	if !e.platformExecuted && state == "failed" && e.cancelReason == "" {
		return state, detail
	}
	if e.plan.PlatformReadOnly || state == "cancelled" && detail != "runtime_stopped" {
		return "cancelled", detail
	}
	return "unknown", detail
}
