package workspace

import (
	"context"
	"crypto/rand"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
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
	Service     *Service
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
	mu           sync.Mutex
	epoch        uint64
	byRole       map[string]RoleEndpoint
	byAgent      map[string]RoleEndpoint
	byWorkspace  map[string]RoleEndpoint
	turnsByRole  map[string]RuntimeTurnBinding // roleID -> active turn binding
	callsByID    map[string]boundCall          // callID -> boundCall
	batchesByID  map[string]boundCall          // batchID -> boundCall
}

// ServeMulti starts a process-private multi-role bridge bound immutably to
// gatewayEpoch. Every request is strictly classified into one of 5 host-bound
// categories with zero fallback to "default".
func ServeMulti(gatewayEpoch uint64, roles map[string]RoleEndpoint) (*Transport, error) {
	return ServeMultiWithSlots(gatewayEpoch, roles, 24, 48, 24)
}

func ServeMultiWithSlots(gatewayEpoch uint64, roles map[string]RoleEndpoint, ioCap, waitCap, controlCap int) (*Transport, error) {
	if gatewayEpoch == 0 || len(roles) == 0 {
		return nil, fail("invalid_request")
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
			return nil, fail("invalid_request")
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
	t.server = &http.Server{Handler: t, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 4096}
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
		return fail("stale_epoch")
	}
	ep, ok := t.multi.byRole[binding.RoleID]
	if !ok || ep.AgentID != binding.AgentID || ep.WorkspaceID != binding.WorkspaceID {
		return fail("not_authorized")
	}
	if binding.ConversationID == "" || binding.RunID == "" || binding.PolicyRevision == "" {
		return fail("invalid_turn")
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

func (mt *multiTransport) resolveEndpointLocked(req bridgeRequest) (RoleEndpoint, bool) {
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

func matchesBinding(b RuntimeTurnBinding, ep RoleEndpoint, req bridgeRequest) bool {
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

func (mt *multiTransport) matchesCallEnvelope(bc boundCall, req bridgeRequest) bool {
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
func (t *Transport) callMulti(ctx context.Context, req bridgeRequest) (any, error) {
	mt := t.multi
	mt.mu.Lock()
	if req.GatewayEpoch != mt.epoch {
		mt.mu.Unlock()
		return nil, fail("stale_epoch")
	}

	// Class 1: Bootstrap read-only access bound strictly to a registered WorkspaceID.
	if req.Bootstrap && req.ID == "" && (req.Action == "read" || req.Action == "stat" || req.Action == "list") {
		if req.WorkspaceID == "" {
			mt.mu.Unlock()
			return nil, fail("not_authorized")
		}
		ep, ok := mt.resolveEndpointLocked(req)
		mt.mu.Unlock()
		if !ok {
			return nil, fail("not_authorized")
		}
		return t.callOnService(ctx, ep.Service, req)
	}

	// Class 2: chat/policy and chat/results require exact active RuntimeTurnBinding.
	if req.Action == "chat/policy" || req.Action == "chat/results" {
		ep, ok := mt.resolveEndpointLocked(req)
		if !ok {
			mt.mu.Unlock()
			return nil, fail("not_authorized")
		}
		b, active := mt.turnsByRole[ep.RoleID]
		mt.mu.Unlock()
		if !active || !matchesBinding(b, ep, req) {
			return nil, fail("invalid_turn")
		}
		return t.callOnService(ctx, ep.Service, req)
	}

	// Class 3: register and valid first begin require exact active RuntimeTurnBinding
	// and atomically bind (callID / batchID) to (RoleID, AgentID, WorkspaceID, RunID, PolicyRevision).
	if req.Action == "register" || req.Action == "begin" {
		ep, ok := mt.resolveEndpointLocked(req)
		if !ok || req.ID == "" {
			mt.mu.Unlock()
			return nil, fail("not_authorized")
		}
		b, active := mt.turnsByRole[ep.RoleID]
		if !active || !matchesBinding(b, ep, req) {
			mt.mu.Unlock()
			return nil, fail("invalid_turn")
		}
		if req.Action == "register" && req.Batch == "" {
			mt.mu.Unlock()
			return nil, fail("invalid_batch")
		}
		bc := boundCall{
			RoleID:         b.RoleID,
			AgentID:        b.AgentID,
			WorkspaceID:    b.WorkspaceID,
			ConversationID: b.ConversationID,
			RunID:          b.RunID,
			PolicyRevision: b.PolicyRevision,
		}
		if prev, exists := mt.callsByID[req.ID]; exists && prev != bc {
			mt.mu.Unlock()
			return nil, fail("identity_conflict")
		}
		if req.Action == "register" {
			if prevBatch, exists := mt.batchesByID[req.Batch]; exists && prevBatch != bc {
				mt.mu.Unlock()
				return nil, fail("identity_conflict")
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
			if cur, ok := mt.callsByID[req.ID]; ok && cur == bc {
				if ep.Service.lookupOpState(req.ID) == "" {
					delete(mt.callsByID, req.ID)
				}
			}
			mt.mu.Unlock()
		}
		return val, err
	}

	// Class 5: seal, end, cancel must hit original batch/call ownership.
	if req.Action == "seal" {
		if req.Batch == "" {
			mt.mu.Unlock()
			return nil, fail("invalid_batch")
		}
		bb, ok := mt.batchesByID[req.Batch]
		if !ok || !mt.matchesCallEnvelope(bb, req) {
			mt.mu.Unlock()
			return nil, fail("invalid_batch")
		}
		ep, epOK := mt.byRole[bb.RoleID]
		b, active := mt.turnsByRole[bb.RoleID]
		if !epOK || !active || !matchesBinding(b, ep, req) {
			mt.mu.Unlock()
			return nil, fail("invalid_turn")
		}
		// Verify every item in the seal payload belongs to this exact role & batch call.
		for _, item := range req.Items {
			bc, exists := mt.callsByID[item.ID]
			if !exists || bc != bb {
				mt.mu.Unlock()
				return nil, fail("identity_conflict")
			}
		}
		mt.mu.Unlock()
		return t.callOnService(ctx, ep.Service, req)
	}
	if req.Action == "end" || req.Action == "cancel" {
		if req.ID == "" {
			mt.mu.Unlock()
			return nil, fail("invalid_call")
		}
		bc, ok := mt.callsByID[req.ID]
		if !ok || !mt.matchesCallEnvelope(bc, req) {
			mt.mu.Unlock()
			return nil, fail("not_authorized")
		}
		ep, epOK := mt.byRole[bc.RoleID]
		mt.mu.Unlock()
		if !epOK {
			return nil, fail("not_authorized")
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
	if req.ID == "" {
		mt.mu.Unlock()
		return nil, fail("invalid_call")
	}
	bc, ok := mt.callsByID[req.ID]
	if !ok || !mt.matchesCallEnvelope(bc, req) {
		mt.mu.Unlock()
		return nil, fail("not_authorized")
	}
	ep, epOK := mt.byRole[bc.RoleID]
	if !epOK || ep.WorkspaceID != bc.WorkspaceID {
		mt.mu.Unlock()
		return nil, fail("not_authorized")
	}
	mt.mu.Unlock()
	if ep.Service.Status().Policy != bc.PolicyRevision {
		return nil, fail("not_authorized")
	}
	return t.callOnService(ctx, ep.Service, req)
}

func (s *Service) lookupOpState(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if op, ok := s.records[id]; ok {
		return op.State
	}
	return ""
}
