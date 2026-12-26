package workspace

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/transport"
)

// RoleEndpoint registers one tools-enabled active role with the shared
// process-private HTTP bridge.
type RoleEndpoint struct {
	RoleID      string
	AgentID     string
	WorkspaceID string
	Service     *Service
}

func Serve(service *Service) (*Transport, error) {
	return transport.Serve(wrapBridgeService(service))
}

func ServeWithSlots(service *Service, ioCap, waitCap, controlCap int) (*Transport, error) {
	return transport.ServeWithSlots(wrapBridgeService(service), ioCap, waitCap, controlCap)
}

// ServeMulti starts a process-private multi-role bridge bound immutably to
// gatewayEpoch. Every request is strictly classified into one of 5 host-bound
// categories with zero fallback to "default".
func ServeMulti(gatewayEpoch uint64, roles map[string]RoleEndpoint) (*Transport, error) {
	return ServeMultiWithSlots(gatewayEpoch, roles, 24, 48, 24)
}

func ServeMultiWithSlots(gatewayEpoch uint64, roles map[string]RoleEndpoint, ioCap, waitCap, controlCap int) (*Transport, error) {
	adapted := make(map[string]transport.RoleEndpoint, len(roles))
	for k, ep := range roles {
		adapted[k] = transport.RoleEndpoint{
			RoleID:      ep.RoleID,
			AgentID:     ep.AgentID,
			WorkspaceID: ep.WorkspaceID,
			Service:     wrapBridgeService(ep.Service),
		}
	}
	return transport.ServeMultiWithSlots(gatewayEpoch, adapted, ioCap, waitCap, controlCap)
}

func wrapBridgeService(s *Service) transport.BridgeService {
	if s == nil {
		return nil
	}
	return bridgeServiceAdapter{s: s}
}

type bridgeServiceAdapter struct{ s *Service }

func (a bridgeServiceAdapter) ConfigurePDFRuntime(nodePath, workerScript, clawpdfPath string) {
	a.s.ConfigurePDFRuntime(nodePath, workerScript, clawpdfPath)
}
func (a bridgeServiceAdapter) PolicyRevision() string {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	return a.s.policy
}
func (a bridgeServiceAdapter) LookupOpState(id string) string {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if op, ok := a.s.records[id]; ok {
		return op.State
	}
	return ""
}
func (a bridgeServiceAdapter) VerifyTurn(run, conversation string) (Scope, error) {
	a.s.mu.Lock()
	scope := a.s.scope
	turn := a.s.turn
	a.s.mu.Unlock()
	if turn == "" || run != turn || !strings.EqualFold(conversation, scope.Conversation) {
		return Scope{}, fail("invalid_turn")
	}
	return scope, nil
}
func (a bridgeServiceAdapter) PermitBridge(req bridgeRequest) error { return a.s.permitBridge(req) }
func (a bridgeServiceAdapter) ReleaseDeniedPoll(scope Scope, req bridgeRequest) {
	a.s.releaseDeniedPoll(scope, req)
}
func (a bridgeServiceAdapter) ChatPolicy() any { return a.s.chatPolicy() }
func (a bridgeServiceAdapter) RecentChatResults(req bridgeRequest) ([]string, error) {
	return a.s.recentChatResults(req)
}
func (a bridgeServiceAdapter) CallPlatform(ctx context.Context, req bridgeRequest) (any, error) {
	return a.s.callPlatform(ctx, req)
}
func (a bridgeServiceAdapter) Register(req Register) (Operation, error) { return a.s.Register(req) }
func (a bridgeServiceAdapter) SealBatch(req SealBatch) error            { return a.s.SealBatch(req) }
func (a bridgeServiceAdapter) AcquireBoundedPoll(ctx context.Context, id, fingerprint string, waitMs int) (map[string]any, error) {
	return a.s.acquireBoundedPoll(ctx, id, fingerprint, waitMs)
}
func (a bridgeServiceAdapter) BeginContext(ctx context.Context, req Begin) (Operation, error) {
	return a.s.BeginContext(ctx, req)
}
func (a bridgeServiceAdapter) CancelCall(id, detail string) error { return a.s.CancelCall(id, detail) }
func (a bridgeServiceAdapter) End(id, state, detail string) (Operation, error) {
	return a.s.End(id, state, detail)
}
func (a bridgeServiceAdapter) NativeRead(id, path string) ([]byte, error) {
	return a.s.NativeRead(id, path)
}
func (a bridgeServiceAdapter) ReadBootstrap(ctx context.Context, path string) ([]byte, error) {
	return a.s.readBootstrap(ctx, path)
}
func (a bridgeServiceAdapter) NativeReadMedia(ctx context.Context, req bridgeRequest) (any, error) {
	return a.s.NativeReadMedia(ctx, req)
}
func (a bridgeServiceAdapter) NativeReadPDF(ctx context.Context, req bridgeRequest) (json.RawMessage, error) {
	return a.s.NativeReadPDF(ctx, req)
}
func (a bridgeServiceAdapter) MaterializeAttachment(ctx context.Context, req bridgeRequest) (any, error) {
	return a.s.materializeAttachment(ctx, req)
}
func (a bridgeServiceAdapter) StatBootstrap(ctx context.Context, path string) (*Entry, error) {
	return a.s.statBootstrap(ctx, path)
}
func (a bridgeServiceAdapter) StatWithCall(id, path string) (*Entry, error) {
	return a.s.StatWithCall(id, path)
}
func (a bridgeServiceAdapter) ReadDirectoryContext(ctx context.Context, path string) ([]Entry, error) {
	return a.s.ReadDirectoryContext(ctx, path)
}
func (a bridgeServiceAdapter) ReadDirectoryWithCall(id, path string) ([]Entry, error) {
	return a.s.ReadDirectoryWithCall(id, path)
}
func (a bridgeServiceAdapter) SearchWithCallContext(ctx context.Context, id, path, query, cursor string, content, recursive bool) (Page, error) {
	return a.s.SearchWithCallContext(ctx, id, path, query, cursor, content, recursive)
}
func (a bridgeServiceAdapter) Write(id, path string, data []byte, exclusive bool) (string, error) {
	return a.s.Write(id, path, data, exclusive)
}
func (a bridgeServiceAdapter) Remove(id, path string) error { return a.s.Remove(id, path) }
func (a bridgeServiceAdapter) Mkdir(id, path string) error  { return a.s.Mkdir(id, path) }
func (a bridgeServiceAdapter) CallWeb(ctx context.Context, req bridgeRequest) (any, error) {
	return a.s.callWeb(ctx, req)
}
func (a bridgeServiceAdapter) StartExec(ctx context.Context, req ExecStartRequest) (ExecResult, error) {
	return a.s.StartExec(ctx, req)
}
func (a bridgeServiceAdapter) WaitApproval(ctx context.Context, req ExecApprovalWaitRequest) (ExecResult, error) {
	return a.s.WaitApproval(ctx, req)
}
func (a bridgeServiceAdapter) PollExec(ctx context.Context, req ExecPollRequest) (ExecResult, error) {
	return a.s.PollExec(ctx, req)
}
func (a bridgeServiceAdapter) ControlExec(req ExecControlRequest) (ExecResult, error) {
	return a.s.ControlExec(req)
}
func (a bridgeServiceAdapter) KillExec(req ExecKillRequest) (ExecResult, error) {
	return a.s.KillExec(req)
}

func (s *Service) checkImmediatePollLocked(id, fingerprint string) (map[string]any, error) {
	c := s.callsByID[id]
	if c == nil {
		return nil, nil
	}
	if fingerprint != "" && c.op.Fingerprint != fingerprint {
		return nil, fail("fingerprint_mismatch")
	}
	return map[string]any{"granted": true, "operation": publicOperation(c.op)}, nil
}

func (s *Service) resolveMissingPollEntry(id, fingerprint string) (map[string]any, error) {
	s.mu.Lock()
	prior, hasPrior := s.records[id]
	s.mu.Unlock()
	if !hasPrior {
		return nil, fail("not_found")
	}
	if fingerprint != "" && prior.Fingerprint != fingerprint {
		return nil, fail("fingerprint_mismatch")
	}
	return map[string]any{"granted": false, "terminal": true, "operation": publicOperation(prior)}, nil
}

// acquireBoundedPoll waits up to waitMs (capped at 4s) for a registered call to
// receive its grant without cancelling the queued registration on poll timeout.
func (s *Service) acquireBoundedPoll(reqCtx context.Context, id, fingerprint string, waitMs int) (map[string]any, error) {
	s.mu.Lock()
	imm, immErr := s.checkImmediatePollLocked(id, fingerprint)
	s.mu.Unlock()
	if imm != nil || immErr != nil {
		return imm, immErr
	}

	timeout := 3500 * time.Millisecond
	if waitMs > 0 && waitMs < 4000 {
		timeout = time.Duration(waitMs) * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		s.sched.mu.Lock()
		e, ok := s.sched.entries[id]
		if !ok {
			s.sched.mu.Unlock()
			return s.resolveMissingPollEntry(id, fingerprint)
		}
		if e.sealed && fingerprint != "" && e.fingerprint != "" && e.fingerprint != fingerprint {
			s.sched.mu.Unlock()
			return nil, fail("fingerprint_mismatch")
		}
		if e.admissionClosed && !e.granted {
			reason := e.cancelReason
			s.sched.releaseEntryLocked(e)
			s.sched.mu.Unlock()
			s.mu.Lock()
			s.releaseRegisteredSlotLocked(id, reason)
			s.mu.Unlock()
			if reason == "" {
				reason = "cancelled"
			}
			return nil, fail(reason)
		}
		if !e.granted {
			okGrant, reason := s.sched.canGrantLocked(e)
			if okGrant {
				s.sched.grantLocked(e)
				s.sched.mu.Unlock()
				op, err := s.prepareGrantedCall(e)
				if err != nil {
					return nil, err
				}
				return map[string]any{"granted": true, "operation": op}, nil
			}
			e.phase, e.waitReason = PhaseQueued, reason
			waitCh := s.sched.notify
			s.sched.mu.Unlock()
			curOp := s.markPollQueued(id, reason)
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return map[string]any{"granted": false, "operation": curOp}, nil
			}
			timer := time.NewTimer(remaining)
			select {
			case <-waitCh:
				timer.Stop()
			case <-timer.C:
				return map[string]any{"granted": false, "operation": curOp}, nil
			case <-reqCtx.Done():
				timer.Stop()
				return nil, fail("cancelled")
			}
			continue
		}
		s.sched.mu.Unlock()
		op, err := s.prepareGrantedCall(e)
		if err != nil {
			return nil, err
		}
		return map[string]any{"granted": true, "operation": op}, nil
	}
}

func (s *Service) markPollQueued(id, reason string) Operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, exists := s.records[id]
	if !exists || op.State != "started" {
		return Operation{}
	}
	if op.Phase != PhaseQueued || op.WaitReason != reason {
		s.sequence++
		op.Sequence = s.sequence
		op.Phase = PhaseQueued
		op.WaitReason = reason
		s.records[id] = op
	}
	return publicOperation(op)
}
