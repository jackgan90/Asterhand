package workspace

import (
	"context"
	"sort"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	wsexec "github.com/jackgan90/Asterhand/internal/workspace/exec"
)

func (s *Service) SetHomeRoot(home string) {
	s.mu.Lock()
	s.homeRoot = home
	s.mu.Unlock()
}

func (s *Service) SetBundledNodeDir(dir string) {
	s.mu.Lock()
	s.bundledNodeDir = dir
	s.mu.Unlock()
}

func (s *Service) ConfigureTrust(mode, trustRev string, rules []config.TrustRule) {
	if s == nil || s.exec == nil {
		return
	}
	s.exec.ConfigureTrust(mode, trustRev, rules)
}

func (s *Service) SetTrustCallbacks(persistFn func([]config.TrustRule) error, onApprovalPending func()) {
	if s == nil || s.exec == nil {
		return
	}
	s.exec.SetTrustCallbacks(persistFn, onApprovalPending)
}

func (s *Service) StartExec(ctx context.Context, req ExecStartRequest) (ExecResult, error) {
	return s.exec.StartExec(ctx, req)
}

func (s *Service) WaitApproval(ctx context.Context, req ExecApprovalWaitRequest) (ExecResult, error) {
	return s.exec.WaitApproval(ctx, req)
}

func (s *Service) ApproveTool(conversationID, approvalID, decision string) error {
	_, err := s.ApproveToolCall(conversationID, approvalID, decision)
	return err
}

func (s *Service) ApproveToolCall(conversationID, approvalID, decision string) (string, error) {
	return s.ApproveToolCallForTurn(conversationID, "", approvalID, decision)
}

func (s *Service) ApproveToolCallForTurn(conversationID, turnID, approvalID, decision string) (string, error) {
	if s == nil || s.exec == nil {
		return "", fail("unsupported_platform")
	}
	return s.exec.ApproveToolCallForTurn(conversationID, turnID, approvalID, decision)
}

func (s *Service) PollExec(ctx context.Context, req ExecPollRequest) (ExecResult, error) {
	return s.exec.PollExec(ctx, req)
}

func (s *Service) ControlExec(req ExecControlRequest) (ExecResult, error) {
	return s.exec.ControlExec(req)
}

func (s *Service) KillExec(req ExecKillRequest) (ExecResult, error) {
	return s.exec.KillExec(req)
}

// PendingApprovals returns a bounded, Sequence-sorted list of active calls awaiting
// human approval in the given conversation (and optional turn), independent of activity paging.
func (s *Service) PendingApprovals(conversation, turn string) []Operation {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled {
		return nil
	}
	var items []Operation
	for _, c := range s.callsByID {
		op := c.op
		if conversation != "" && op.Scope.Conversation != conversation {
			continue
		}
		if turn != "" && op.Scope.Turn != turn {
			continue
		}
		if op.State != "started" || op.Phase != PhaseAwaitingApproval || op.Approval == nil || op.Approval.Status != "pending" {
			continue
		}
		pub := publicOperation(op)
		pub.Changes = nil
		items = append(items, pub)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Sequence < items[j].Sequence })
	return items
}

func (s *Service) updateCallApprovalRecord(callID, phase, waitReason, approvalMode, detail string, view *ApprovalView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.callsByID[callID]
	if c == nil {
		return
	}
	s.sequence++
	c.op.Sequence = s.sequence
	if phase != "" {
		c.op.Phase = phase
	}
	c.op.WaitReason = waitReason
	if approvalMode != "" {
		c.op.ApprovalMode = approvalMode
	}
	if detail != "" {
		c.op.Detail = detail
	}
	if view != nil {
		cp := *view
		c.op.Approval = &cp
	}
	s.records[callID] = publicOperation(c.op)
}

func (s *Service) ensureExecQuotaAndActivity() error {
	s.mu.Lock()
	over := s.overQuota
	s.mu.Unlock()
	if over {
		return fail("workspace_limit")
	}
	if _, _, err := s.measureWorkspaceDisk(0, 0); err != nil {
		if Code(err) == "workspace_limit" {
			s.mu.Lock()
			s.overQuota = true
			s.mu.Unlock()
		}
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.pruneAndReserveActivityLocked(MaxOperationBytes); err != nil {
		return err
	}
	s.reservedActivityBytes += MaxOperationBytes
	return nil
}

func (s *Service) refundExecActivity() {
	s.mu.Lock()
	if s.reservedActivityBytes >= MaxOperationBytes {
		s.reservedActivityBytes -= MaxOperationBytes
	} else {
		s.reservedActivityBytes = 0
	}
	s.mu.Unlock()
}

func (s *Service) reconcileAfterExec(turn string, forceTempClean bool) (unsafeLinks bool, overQuota bool, err error) {
	unsafe, linkErr := scanUnsafeWorkspaceLinks(s.root)
	if linkErr != nil {
		return false, false, linkErr
	}
	_, _, quotaErr := s.measureWorkspaceDisk(0, 0)
	overQ := Code(quotaErr) == "workspace_limit"
	if quotaErr != nil && !overQ {
		return unsafe, false, quotaErr
	}
	var cleanErr error
	if s.exec != nil && (forceTempClean || turn != "") {
		cleanErr = s.exec.CleanupTemp(turn, forceTempClean)
	}
	s.mu.Lock()
	s.publishGen++
	s.overQuota = overQ
	s.mu.Unlock()
	return unsafe, overQ, cleanErr
}

func (s *Service) refreshOverQuotaIfNeeded() {
	s.mu.Lock()
	over := s.overQuota
	s.mu.Unlock()
	if !over {
		return
	}
	_, _, err := s.measureWorkspaceDisk(0, 0)
	s.mu.Lock()
	s.overQuota = Code(err) == "workspace_limit"
	s.mu.Unlock()
}

func (s *Service) persistDetachedStart(id string, scope Scope, summary string, started time.Time) error {
	s.mu.Lock()
	s.sequence++
	bgOp := Operation{
		ID:          id,
		Scope:       scope,
		Tool:        "exec_command",
		Summary:     summary,
		Fingerprint: "exec:" + id,
		Sequence:    s.sequence,
		Started:     started,
		State:       "started",
		Phase:       PhaseRunning,
		Changes:     []Change{},
	}
	s.mu.Unlock()

	raw, err := s.persist(bgOp)
	if err != nil {
		return err
	}

	s.mu.Lock()
	s.pinJournalLocked(id)
	s.journalSizes[id] = int64(len(raw))
	s.records[id] = publicOperation(bgOp)
	s.mu.Unlock()
	return nil
}

func (s *Service) persistDetachedTerminal(id string, scope Scope, summary string, started time.Time, state, detail string) {
	s.mu.Lock()
	op, exists := s.records[id]
	if !exists {
		op = Operation{
			ID:          id,
			Scope:       scope,
			Tool:        "exec_command",
			Summary:     summary,
			Fingerprint: "exec:" + id,
			Started:     started,
			Changes:     []Change{},
		}
	}
	if op.State != "started" && state != "unknown" {
		if s.reservedActivityBytes >= MaxOperationBytes {
			s.reservedActivityBytes -= MaxOperationBytes
		} else {
			s.reservedActivityBytes = 0
		}
		s.unpinJournalLocked(id)
		_ = s.pruneLocked()
		s.mu.Unlock()
		return
	}
	op.State = state
	op.Phase = PhaseTerminal
	op.WaitReason = ""
	op.Detail = detail
	op.Finished = time.Now().UTC()
	s.sequence++
	op.Sequence = s.sequence
	s.mu.Unlock()

	raw, persistErr := s.persist(op)
	if persistErr != nil {
		op.State = "unknown"
	}

	s.mu.Lock()
	if cur, ok := s.records[id]; !ok || cur.State == "started" || op.State == "unknown" {
		if op.Sequence < s.sequence {
			s.sequence++
			op.Sequence = s.sequence
		}
		if persistErr == nil {
			s.journalSizes[id] = int64(len(raw))
		}
		s.records[id] = publicOperation(op)
		if op.State == "unknown" {
			s.blocked = true
			s.closeOtherModifyingAdmissionsLocked(id)
		}
	}
	if s.reservedActivityBytes >= MaxOperationBytes {
		s.reservedActivityBytes -= MaxOperationBytes
	} else {
		s.reservedActivityBytes = 0
	}
	s.unpinJournalLocked(id)
	_ = s.pruneLocked()
	s.mu.Unlock()
}

type execCallHandle struct {
	s        *Service
	c        *call
	e        *schedEntry
	homeRoot string
	nodeDir  string
}

func (h *execCallHandle) CallID() string          { return h.c.op.ID }
func (h *execCallHandle) Scope() Scope            { return h.c.op.Scope }
func (h *execCallHandle) Summary() string         { return h.c.op.Summary }
func (h *execCallHandle) HomeRoot() string        { return h.homeRoot }
func (h *execCallHandle) NodeDir() string         { return h.nodeDir }
func (h *execCallHandle) IsAdmissionClosed() bool { return h.e.isAdmissionClosed(h.s.sched) }
func (h *execCallHandle) SetPhase(phase, waitReason string) {
	h.s.sched.mu.Lock()
	if phase == PhaseRunning {
		if h.e.phase == PhaseAwaitingApproval {
			h.e.phase = PhaseRunning
			h.e.waitReason = ""
		}
	} else {
		h.e.phase = phase
		h.e.waitReason = waitReason
	}
	h.s.sched.broadcastLocked()
	h.s.sched.mu.Unlock()
}
func (h *execCallHandle) Leave(eff string) {
	h.s.leaveCallIO(h.e, Effect(eff), DefaultRoot, "")
}

type execHost struct{ s *Service }

func (h execHost) WorkspaceRoot() string { return h.s.root }

func (h execHost) EnterExecCall(id, expectedTool string, allowAwaiting bool) (wsexec.CallHandle, error) {
	s := h.s
	s.mu.Lock()
	if !s.enabled || !platformSupported() {
		s.mu.Unlock()
		return nil, fail("not_authorized")
	}
	if s.blocked {
		s.mu.Unlock()
		return nil, fail("reconciliation_required")
	}
	c := s.lookupActiveCallLocked(id)
	homeRoot := s.homeRoot
	nodeDir := s.bundledNodeDir
	s.mu.Unlock()
	if c == nil || c.entry == nil {
		return nil, fail("invalid_call")
	}
	e := c.entry
	s.sched.mu.Lock()
	phaseOK := e.phase == PhaseRunning || e.phase == PhasePreparing || (allowAwaiting && e.phase == PhaseAwaitingApproval)
	if e.tool != expectedTool || !phaseOK || e.admissionClosed {
		reason := "invalid_call"
		if e.admissionClosed {
			reason = "cancelled"
		}
		s.sched.mu.Unlock()
		return nil, fail(reason)
	}
	e.inflight++
	s.sched.mu.Unlock()
	return &execCallHandle{s: s, c: c, e: e, homeRoot: homeRoot, nodeDir: nodeDir}, nil
}

func (h execHost) HasActiveCall(callID string) bool {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	return h.s.callsByID[callID] != nil
}

func (h execHost) CallAdmissionClosed(callID string) (bool, string) {
	h.s.sched.mu.Lock()
	defer h.s.sched.mu.Unlock()
	e := h.s.sched.entries[callID]
	if e == nil {
		return true, ""
	}
	return e.admissionClosed, e.cancelReason
}

func (h execHost) CheckExecGrant(scope Scope) error { return h.s.checkExecGrant(scope) }

func (h execHost) InvalidatePeerApprovals(source, grant string) {
	h.s.InvalidatePeerApprovals(source, grant)
}

func (h execHost) UpdateCallApprovalRecord(callID, phase, waitReason, approvalMode, detail string, view *ApprovalView) {
	h.s.updateCallApprovalRecord(callID, phase, waitReason, approvalMode, detail, view)
}

func (h execHost) EnsureExecQuotaAndActivity() error { return h.s.ensureExecQuotaAndActivity() }
func (h execHost) RefundExecActivity()               { h.s.refundExecActivity() }

func (h execHost) CheckWorkspaceQuota() error {
	_, _, err := h.s.measureWorkspaceDisk(0, 0)
	return err
}

func (h execHost) MarkOverQuota() {
	h.s.mu.Lock()
	h.s.overQuota = true
	h.s.mu.Unlock()
}

func (h execHost) ReconcileAfterExec(turn string, forceTempClean bool) (bool, error) {
	unsafe, _, err := h.s.reconcileAfterExec(turn, forceTempClean)
	return unsafe, err
}

func (h execHost) PersistDetachedStart(id string, scope Scope, summary string, started time.Time) error {
	return h.s.persistDetachedStart(id, scope, summary, started)
}

func (h execHost) PersistDetachedTerminal(id string, scope Scope, summary string, started time.Time, state, detail string) {
	h.s.persistDetachedTerminal(id, scope, summary, started, state, detail)
}

func (h execHost) AddActiveExec(delta int32) {
	if h.s.sched.activeExec.Add(delta) < 0 {
		h.s.sched.activeExec.Store(0)
	}
}

func (h execHost) StoreActiveExec(val int32) { h.s.sched.activeExec.Store(val) }

func (h execHost) AddAwaitingApproval(delta int32) {
	if h.s.sched.awaitingApproval.Add(delta) < 0 {
		h.s.sched.awaitingApproval.Store(0)
	}
}

func (h execHost) StoreAwaitingApproval(val int32) { h.s.sched.awaitingApproval.Store(val) }
func (h execHost) WakeScheduler()                  { h.s.sched.wake() }
func (h execHost) ProtectedDirs(homeRoot string) []sandbox.ProtectedDir {
	return defaultProtectedDirs(homeRoot)
}
