package transport

import (
	"context"
	"crypto/rand"
	"net"
	"strings"
	"sync"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

// RuntimeTurnBinding is explicitly established by the Asterhand host when a
// role's turn crosses admission into the managed OpenClaw Gateway.
type RuntimeTurnBinding struct {
	GatewayEpoch   uint64
	RoleID         string
	AgentID        string
	WorkspaceID    string
	ConversationID string
	RunID          string
	PolicyRevision string
}

// RoleEndpoint registers one tools-enabled active role with the shared
// process-private HTTP bridge.
type RoleEndpoint struct {
	RoleID      string
	AgentID     string
	WorkspaceID string
	Service     BridgeService
}

type boundCall struct {
	RoleID         string
	AgentID        string
	WorkspaceID    string
	ConversationID string
	RunID          string
	PolicyRevision string
}

type multiTransport struct {
	mu          sync.Mutex
	epoch       uint64
	byRole      map[string]RoleEndpoint
	byAgent     map[string]RoleEndpoint
	byWorkspace map[string]RoleEndpoint
	turnsByRole map[string]RuntimeTurnBinding // roleID -> active turn binding
	callsByID   map[string]boundCall          // callID -> boundCall
	batchesByID map[string]boundCall          // batchID -> boundCall
}

// ServeMulti starts a process-private multi-role bridge bound immutably to
// gatewayEpoch. Every request is strictly classified into one of 5 host-bound
// categories with zero fallback to "default".
func ServeMulti(gatewayEpoch uint64, roles map[string]RoleEndpoint) (*Transport, error) {
	return ServeMultiWithSlots(gatewayEpoch, roles, 24, 48, 24)
}

func ServeMultiWithSlots(gatewayEpoch uint64, roles map[string]RoleEndpoint, ioCap, waitCap, controlCap int) (*Transport, error) {
	if gatewayEpoch == 0 || len(roles) == 0 {
		return nil, contract.Fail("invalid_request")
	}
	mt := &multiTransport{
		epoch:       gatewayEpoch,
		byRole:      make(map[string]RoleEndpoint, len(roles)),
		byAgent:     make(map[string]RoleEndpoint, len(roles)),
		byWorkspace: make(map[string]RoleEndpoint, len(roles)),
		turnsByRole: make(map[string]RuntimeTurnBinding),
		callsByID:   make(map[string]boundCall),
		batchesByID: make(map[string]boundCall),
	}
	for _, ep := range roles {
		if ep.RoleID == "" || ep.AgentID == "" || ep.WorkspaceID == "" || ep.Service == nil {
			return nil, contract.Fail("invalid_request")
		}
		mt.byRole[ep.RoleID] = ep
		mt.byAgent[ep.AgentID] = ep
		mt.byWorkspace[ep.WorkspaceID] = ep
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	t := &Transport{
		URL:          "http://" + listener.Addr().String(),
		Token:        rand.Text(),
		multi:        mt,
		totalSlots:   make(chan struct{}, ioCap+waitCap+controlCap),
		ioSlots:      make(chan struct{}, ioCap),
		waitSlots:    make(chan struct{}, waitCap),
		controlSlots: make(chan struct{}, controlCap),
	}
	t.server = newHTTPServer(t)
	go func() { _ = t.server.Serve(listener) }()
	return t, nil
}

// BindTurn explicitly registers an active turn binding on the multi-role bridge.
func (t *Transport) BindTurn(binding RuntimeTurnBinding) error {
	if t == nil || t.multi == nil {
		return nil
	}
	t.multi.mu.Lock()
	defer t.multi.mu.Unlock()
	if binding.GatewayEpoch != t.multi.epoch {
		return contract.Fail("stale_epoch")
	}
	ep, ok := t.multi.byRole[binding.RoleID]
	if !ok || ep.AgentID != binding.AgentID || ep.WorkspaceID != binding.WorkspaceID {
		return contract.Fail("not_authorized")
	}
	if binding.ConversationID == "" || binding.RunID == "" || binding.PolicyRevision == "" {
		return contract.Fail("invalid_turn")
	}
	t.multi.turnsByRole[binding.RoleID] = binding
	return nil
}

// UnbindTurn removes an active turn binding and forgets its call/batch records.
func (t *Transport) UnbindTurn(roleID, runID string) {
	if t == nil || t.multi == nil {
		return
	}
	t.multi.mu.Lock()
	defer t.multi.mu.Unlock()
	if cur, ok := t.multi.turnsByRole[roleID]; ok && (runID == "" || cur.RunID == runID) {
		delete(t.multi.turnsByRole, roleID)
	}
	for id, c := range t.multi.callsByID {
		if c.RoleID == roleID && (runID == "" || c.RunID == runID) {
			delete(t.multi.callsByID, id)
		}
	}
	for id, b := range t.multi.batchesByID {
		if b.RoleID == roleID && (runID == "" || b.RunID == runID) {
			delete(t.multi.batchesByID, id)
		}
	}
}

func (mt *multiTransport) resolveEndpointLocked(req contract.BridgeRequest) (RoleEndpoint, bool) {
	var ep RoleEndpoint
	var ok bool
	switch {
	case req.RoleID != "":
		ep, ok = mt.byRole[req.RoleID]
	case req.AgentID != "":
		ep, ok = mt.byAgent[req.AgentID]
	case req.WorkspaceID != "":
		ep, ok = mt.byWorkspace[req.WorkspaceID]
	default:
		return RoleEndpoint{}, false
	}
	if !ok {
		return RoleEndpoint{}, false
	}
	if req.RoleID != "" && req.RoleID != ep.RoleID {
		return RoleEndpoint{}, false
	}
	if req.AgentID != "" && req.AgentID != ep.AgentID {
		return RoleEndpoint{}, false
	}
	if req.WorkspaceID != "" && req.WorkspaceID != ep.WorkspaceID {
		return RoleEndpoint{}, false
	}
	return ep, true
}

func matchesBinding(b RuntimeTurnBinding, ep RoleEndpoint, req contract.BridgeRequest) bool {
	if b.GatewayEpoch == 0 || b.RoleID != ep.RoleID || b.AgentID != ep.AgentID || b.WorkspaceID != ep.WorkspaceID {
		return false
	}
	if req.Run == "" || req.Run != b.RunID {
		return false
	}
	if req.Conversation == "" || !strings.EqualFold(req.Conversation, b.ConversationID) {
		return false
	}
	return true
}

func (mt *multiTransport) matchesCallEnvelope(bc boundCall, req contract.BridgeRequest) bool {
	if req.RoleID != "" && req.RoleID != bc.RoleID {
		return false
	}
	if req.AgentID != "" && req.AgentID != bc.AgentID {
		return false
	}
	if req.WorkspaceID != "" && req.WorkspaceID != bc.WorkspaceID {
		return false
	}
	if req.Run != "" && req.Run != bc.RunID {
		return false
	}
	if req.Conversation != "" && !strings.EqualFold(req.Conversation, bc.ConversationID) {
		return false
	}
	return true
}

// callMulti enforces the 5-class host-bound private bridge rules with zero
// fallback to "default".
func (t *Transport) callMulti(ctx context.Context, req contract.BridgeRequest) (any, error) {
	mt := t.multi
	mt.mu.Lock()
	if req.GatewayEpoch != mt.epoch {
		mt.mu.Unlock()
		return nil, contract.Fail("stale_epoch")
	}
	switch {
	case req.Bootstrap && req.ID == "" && (req.Action == "read" || req.Action == "stat" || req.Action == "list"):
		return t.callMultiBootstrap(ctx, mt, req)
	case req.Action == "chat/policy" || req.Action == "chat/results":
		return t.callMultiTurnInfo(ctx, mt, req)
	case req.Action == "register" || req.Action == "begin":
		return t.callMultiRegisterOrBegin(ctx, mt, req)
	case req.Action == "seal":
		return t.callMultiSeal(ctx, mt, req)
	case req.Action == "end" || req.Action == "cancel":
		return t.callMultiEndOrCancel(ctx, mt, req)
	default:
		return t.callMultiBoundCall(ctx, mt, req)
	}
}

// Class 1: Bootstrap read-only access bound strictly to a registered WorkspaceID.
func (t *Transport) callMultiBootstrap(ctx context.Context, mt *multiTransport, req contract.BridgeRequest) (any, error) {
	if req.WorkspaceID == "" {
		mt.mu.Unlock()
		return nil, contract.Fail("not_authorized")
	}
	ep, ok := mt.resolveEndpointLocked(req)
	mt.mu.Unlock()
	if !ok {
		return nil, contract.Fail("not_authorized")
	}
	return t.callOnService(ctx, ep.Service, req)
}

// Class 2: chat/policy and chat/results require exact active RuntimeTurnBinding.
func (t *Transport) callMultiTurnInfo(ctx context.Context, mt *multiTransport, req contract.BridgeRequest) (any, error) {
	ep, ok := mt.resolveEndpointLocked(req)
	if !ok {
		mt.mu.Unlock()
		return nil, contract.Fail("not_authorized")
	}
	b, active := mt.turnsByRole[ep.RoleID]
	mt.mu.Unlock()
	if !active || !matchesBinding(b, ep, req) {
		return nil, contract.Fail("invalid_turn")
	}
	return t.callOnService(ctx, ep.Service, req)
}

// Class 3: register and valid first begin require exact active RuntimeTurnBinding
// and atomically bind (callID / batchID) to (RoleID, AgentID, WorkspaceID, RunID, PolicyRevision).
func (t *Transport) callMultiRegisterOrBegin(ctx context.Context, mt *multiTransport, req contract.BridgeRequest) (any, error) {
	ep, ok := mt.resolveEndpointLocked(req)
	if !ok || req.ID == "" {
		mt.mu.Unlock()
		return nil, contract.Fail("not_authorized")
	}
	b, active := mt.turnsByRole[ep.RoleID]
	if !active || !matchesBinding(b, ep, req) {
		mt.mu.Unlock()
		return nil, contract.Fail("invalid_turn")
	}
	if req.Action == "register" && req.Batch == "" {
		mt.mu.Unlock()
		return nil, contract.Fail("invalid_batch")
	}
	bc := boundCall{
		RoleID: b.RoleID, AgentID: b.AgentID, WorkspaceID: b.WorkspaceID,
		ConversationID: b.ConversationID, RunID: b.RunID, PolicyRevision: b.PolicyRevision,
	}
	if prev, exists := mt.callsByID[req.ID]; exists && prev != bc {
		mt.mu.Unlock()
		return nil, contract.Fail("identity_conflict")
	}
	if req.Action == "register" {
		if prevBatch, exists := mt.batchesByID[req.Batch]; exists && prevBatch != bc {
			mt.mu.Unlock()
			return nil, contract.Fail("identity_conflict")
		}
	}
	mt.callsByID[req.ID] = bc
	if req.Action == "register" {
		mt.batchesByID[req.Batch] = bc
	}
	mt.mu.Unlock()

	val, err := t.callOnService(ctx, ep.Service, req)
	if err != nil {
		// Roll back fresh registration on rejection so failed registrations never stick.
		mt.mu.Lock()
		if cur, ok := mt.callsByID[req.ID]; ok && cur == bc && ep.Service.LookupOpState(req.ID) == "" {
			delete(mt.callsByID, req.ID)
		}
		mt.mu.Unlock()
	}
	return val, err
}

// Class 5a: seal must hit original batch/call ownership and match every sealed item.
func (t *Transport) callMultiSeal(ctx context.Context, mt *multiTransport, req contract.BridgeRequest) (any, error) {
	if req.Batch == "" {
		mt.mu.Unlock()
		return nil, contract.Fail("invalid_batch")
	}
	bb, ok := mt.batchesByID[req.Batch]
	if !ok || !mt.matchesCallEnvelope(bb, req) {
		mt.mu.Unlock()
		return nil, contract.Fail("invalid_batch")
	}
	ep, epOK := mt.byRole[bb.RoleID]
	b, active := mt.turnsByRole[bb.RoleID]
	if !epOK || !active || !matchesBinding(b, ep, req) {
		mt.mu.Unlock()
		return nil, contract.Fail("invalid_turn")
	}
	for _, item := range req.Items {
		bc, exists := mt.callsByID[item.ID]
		if !exists || bc != bb {
			mt.mu.Unlock()
			return nil, contract.Fail("identity_conflict")
		}
	}
	mt.mu.Unlock()
	return t.callOnService(ctx, ep.Service, req)
}

// Class 5b: end and cancel must hit original call ownership.
func (t *Transport) callMultiEndOrCancel(ctx context.Context, mt *multiTransport, req contract.BridgeRequest) (any, error) {
	if req.ID == "" {
		mt.mu.Unlock()
		return nil, contract.Fail("invalid_call")
	}
	bc, ok := mt.callsByID[req.ID]
	if !ok || !mt.matchesCallEnvelope(bc, req) {
		mt.mu.Unlock()
		return nil, contract.Fail("not_authorized")
	}
	ep, epOK := mt.byRole[bc.RoleID]
	mt.mu.Unlock()
	if !epOK {
		return nil, contract.Fail("not_authorized")
	}
	val, err := t.callOnService(ctx, ep.Service, req)
	if req.Action == "end" && err == nil {
		mt.mu.Lock()
		delete(mt.callsByID, req.ID)
		mt.mu.Unlock()
	}
	return val, err
}

// Class 4: acquire, file I/O, exec/*, web/*, media/*, platform/call must hit
// an existing registered call bound to the exact (CallID, RoleID, RunID, PolicyRevision, WorkspaceID).
func (t *Transport) callMultiBoundCall(ctx context.Context, mt *multiTransport, req contract.BridgeRequest) (any, error) {
	if req.ID == "" {
		mt.mu.Unlock()
		return nil, contract.Fail("invalid_call")
	}
	bc, ok := mt.callsByID[req.ID]
	if !ok || !mt.matchesCallEnvelope(bc, req) {
		mt.mu.Unlock()
		return nil, contract.Fail("not_authorized")
	}
	ep, epOK := mt.byRole[bc.RoleID]
	if !epOK || ep.WorkspaceID != bc.WorkspaceID {
		mt.mu.Unlock()
		return nil, contract.Fail("not_authorized")
	}
	mt.mu.Unlock()
	if ep.Service.PolicyRevision() != bc.PolicyRevision {
		return nil, contract.Fail("not_authorized")
	}
	return t.callOnService(ctx, ep.Service, req)
}
