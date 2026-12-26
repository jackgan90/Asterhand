// Package exec owns script command parsing, trust/escalation policy evaluation,
// TOCTOU verification, approval tickets, foreground/background execution,
// quota monitoring, and turn shutdown for workspace script tools.
package exec

import (
	"context"
	"crypto/rand"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

// CallHandle represents an active scheduler/service admission lease for an
// exec_command or process_control call.
type CallHandle interface {
	CallID() string
	Scope() contract.Scope
	Summary() string
	HomeRoot() string
	NodeDir() string
	IsAdmissionClosed() bool
	SetPhase(phase, waitReason string)
	Leave(effect string)
}

// Host supplies workspace-owned admission, scheduler, quota, journal, and
// peer-grant checks to Manager.
//
// LOCK INVARIANT: Implementations of CheckExecGrant may read the peer database
// and MUST NEVER be called while holding Manager.mu or workspace Service.mu.
type Host interface {
	WorkspaceRoot() string
	EnterExecCall(callID, expectedTool string, allowAwaiting bool) (CallHandle, error)
	HasActiveCall(callID string) bool
	CallAdmissionClosed(callID string) (closed bool, reason string)
	CheckExecGrant(scope contract.Scope) error
	InvalidatePeerApprovals(source, grant string)
	UpdateCallApprovalRecord(callID, phase, waitReason, approvalMode, detail string, view *contract.ApprovalView)
	EnsureExecQuotaAndActivity() error
	RefundExecActivity()
	CheckWorkspaceQuota() error
	MarkOverQuota()
	ReconcileAfterExec(turn string, forceTempClean bool) (unsafeLinks bool, err error)
	PersistDetachedStart(id string, scope contract.Scope, summary string, started time.Time) error
	PersistDetachedTerminal(id string, scope contract.Scope, summary string, started time.Time, state, detail string)
	AddActiveExec(delta int32)
	StoreActiveExec(val int32)
	AddAwaitingApproval(delta int32)
	StoreAwaitingApproval(val int32)
	WakeScheduler()
	ProtectedDirs(homeRoot string) []sandbox.ProtectedDir
}

// CancelledApproval carries a cancelled approval card view back to the workspace
// host so it can update records outside Manager.mu.
type CancelledApproval struct {
	CallID string
	View   contract.ApprovalView
}

type approvalMeta struct {
	approvalMode     string
	userApproved     bool
	approvalDecision string
	approvalWaitMs   int64
}

type session struct {
	id               string
	scope            contract.Scope
	turn             string
	callID           string
	summary          string
	wsRoot           string
	tempRoot         string
	escalated        bool
	approvalMode     string
	userApproved     bool
	approvalDecision string
	approvalWaitMs   int64
	proc             sandbox.SessionProcess
	started          time.Time
	slotHeld         bool
	inFgWait         bool
	detached         bool
	exited           bool
	finalized        bool
	activeDec        bool
	unsafeLinks      bool
	pollCursor       int64
	stopReason       string
	resumed          bool
	cancelLaunch     context.CancelFunc
	lockedFiles      []io.Closer
	closeLocksOnce   sync.Once
	fgCancelCh       chan struct{}
	fgCancelOnce     sync.Once
	detachCh         chan struct{}
}

func (sess *session) closeLockedFiles() {
	if sess == nil {
		return
	}
	sess.closeLocksOnce.Do(func() {
		if sess.cancelLaunch != nil {
			sess.cancelLaunch()
		}
		closeLockedHandles(sess.lockedFiles)
		sess.lockedFiles = nil
	})
}

type Manager struct {
	host                      Host
	backend                   sandbox.Backend
	tempRoot                  string
	cleanMu                   sync.RWMutex
	mu                        sync.Mutex
	sessions                  map[string]*session
	fgByCall                  map[string]*session
	turnCounts                map[string]int
	turnStopped               map[string]string
	canceledCalls             map[string]string
	watchdogTurns             map[string]bool
	settledNotify             chan struct{}
	approvals                 map[string]*approvalTicket
	fgApprovalsByCall         map[string]*approvalTicket
	resolvedApprovals         map[string]*approvalTicket
	testTempBytes             int64
	testTempFiles             int
	policyMu                  sync.RWMutex
	execMode                  string
	trustRev                  string
	trustRules                []config.TrustRule
	sessionRules              map[string][]config.TrustRule
	sessionWorkspaceEscalated map[string]bool
	persistTrustFn            func([]config.TrustRule) error
	onApprovalPending         func()
	onAfterClaimBeforeSpawn   func(callID string)
}

func NewManager(host Host, backend sandbox.Backend, tempRoot string) *Manager {
	return &Manager{
		host:                      host,
		backend:                   backend,
		tempRoot:                  tempRoot,
		sessions:                  map[string]*session{},
		fgByCall:                  map[string]*session{},
		turnCounts:                map[string]int{},
		turnStopped:               map[string]string{},
		canceledCalls:             map[string]string{},
		watchdogTurns:             map[string]bool{},
		settledNotify:             make(chan struct{}),
		approvals:                 map[string]*approvalTicket{},
		fgApprovalsByCall:         map[string]*approvalTicket{},
		resolvedApprovals:         map[string]*approvalTicket{},
		execMode:                  config.ExecutionModeStandard,
		sessionRules:              map[string][]config.TrustRule{},
		sessionWorkspaceEscalated: map[string]bool{},
	}
}

func (m *Manager) Supported() bool {
	return m != nil && m.backend != nil && m.backend.Supported()
}

func (m *Manager) TempRoot() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tempRoot
}

func (m *Manager) Backend() sandbox.Backend {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.backend
}

func (m *Manager) SetBackend(b sandbox.Backend) {
	m.mu.Lock()
	m.backend = b
	m.mu.Unlock()
}

func (m *Manager) SetTestTempLimits(maxBytes int64, maxFiles int) {
	m.mu.Lock()
	m.testTempBytes = maxBytes
	m.testTempFiles = maxFiles
	m.mu.Unlock()
}

func (m *Manager) SetAfterClaimHook(fn func(callID string)) {
	m.mu.Lock()
	m.onAfterClaimBeforeSpawn = fn
	m.mu.Unlock()
}

func (m *Manager) SessionProcess(sessionID string) sandbox.SessionProcess {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess := m.sessions[sessionID]; sess != nil {
		return sess.proc
	}
	return nil
}

// IsApprovalPending checks whether the exact approval ticket is still active.
// Caller must verify peer grants via Host.CheckExecGrant BEFORE calling this.
func (m *Manager) IsApprovalPending(approvalID, callID string, scope contract.Scope) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tk := m.approvals[approvalID]
	return tk != nil && tk.callID == callID && tk.scope == scope && tk.decision == "" &&
		tk.cancelReason == "" && !tk.claimed && !tk.settled && time.Now().Before(tk.deadline)
}

// CancelPeerApprovals cancels all unclaimed pending approvals matching source+grant
// and returns the cancelled views so the caller updates records outside Manager.mu.
func (m *Manager) CancelPeerApprovals(source, grant string) ([]CancelledApproval, bool) {
	if m == nil || source == "" {
		return nil, false
	}
	var cancelled []CancelledApproval
	wake := false
	m.mu.Lock()
	for _, tk := range m.approvals {
		if tk.scope.Source != source || tk.scope.Grant != grant || tk.claimed || tk.settled {
			continue
		}
		if m.cancelApprovalTicketLocked(tk, "not_authorized") {
			wake = true
		}
		if tk.cancelReason == "not_authorized" {
			view := tk.view
			view.Targets = slices.Clone(view.Targets)
			cancelled = append(cancelled, CancelledApproval{CallID: tk.callID, View: view})
		}
	}
	m.mu.Unlock()
	return cancelled, wake
}

func (m *Manager) broadcastSettledLocked() {
	close(m.settledNotify)
	m.settledNotify = make(chan struct{})
}

func (m *Manager) decrementTurnCountLocked(turn string) {
	if cur := m.turnCounts[turn]; cur > 1 {
		m.turnCounts[turn] = cur - 1
	} else {
		delete(m.turnCounts, turn)
	}
}

func (m *Manager) releaseTurnSlotLocked(sess *session) {
	if sess == nil || !sess.slotHeld {
		return
	}
	sess.slotHeld = false
	m.decrementTurnCountLocked(sess.turn)
}

func (m *Manager) ClearTurnForStart(turn string) {
	if m == nil || turn == "" {
		return
	}
	m.mu.Lock()
	for _, sess := range m.sessions {
		if sess.turn == turn {
			sess.slotHeld = false
		}
	}
	delete(m.turnStopped, turn)
	delete(m.turnCounts, turn)
	m.mu.Unlock()
}

func (m *Manager) preRegisterSpawningSession(callID string, scope contract.Scope, summary, command string, escalated bool, meta approvalMeta, lockedFiles []io.Closer, cancelLaunch context.CancelFunc) (*session, error) {
	if summary == "" {
		if clean, err := contract.SanitizeSummary(contract.RedactCommandSummary(command)); err == nil {
			summary = clean
		}
	}
	wsRoot := ""
	if m.host != nil {
		wsRoot = m.host.WorkspaceRoot()
	}
	sess := &session{
		id:               "es_" + rand.Text(),
		scope:            scope,
		turn:             scope.Turn,
		callID:           callID,
		summary:          summary,
		wsRoot:           wsRoot,
		tempRoot:         m.tempRoot,
		escalated:        escalated,
		approvalMode:     meta.approvalMode,
		userApproved:     meta.userApproved,
		approvalDecision: meta.approvalDecision,
		approvalWaitMs:   meta.approvalWaitMs,
		started:          time.Now().UTC(),
		slotHeld:         true,
		inFgWait:         true,
		cancelLaunch:     cancelLaunch,
		lockedFiles:      lockedFiles,
		fgCancelCh:       make(chan struct{}),
		detachCh:         make(chan struct{}),
	}
	m.mu.Lock()
	if stopReason := m.callStopReasonLocked(callID, scope.Turn); stopReason != "" {
		m.mu.Unlock()
		return nil, contract.Fail(stopReason)
	}
	if m.turnCounts[scope.Turn] >= contract.MaxExecSessionsPerTurn {
		m.mu.Unlock()
		return nil, contract.Fail("exec_session_limit")
	}
	m.turnCounts[scope.Turn]++
	m.sessions[sess.id] = sess
	m.fgByCall[callID] = sess
	m.mu.Unlock()
	return sess, nil
}

func (m *Manager) admitSessionResume(callID, turn string, sess *session, resume func() error) error {
	closed, cancelReason := m.host.CallAdmissionClosed(callID)
	if closed {
		if cancelReason == "" {
			cancelReason = "cancelled"
		}
		return sandbox.NewError(cancelReason)
	}
	m.mu.Lock()
	stopReason := m.callStopReasonLocked(callID, turn)
	if stopReason == "" && sess.stopReason != "" {
		stopReason = sess.stopReason
	}
	if stopReason != "" {
		m.mu.Unlock()
		return sandbox.NewError(stopReason)
	}
	err := resume()
	if err == nil {
		sess.resumed = true
	}
	m.mu.Unlock()
	return err
}

func (m *Manager) attachLaunchedProc(callID, turn string, sess *session, proc sandbox.SessionProcess) (bool, string) {
	m.mu.Lock()
	sess.proc = proc
	stopReason := m.callStopReasonLocked(callID, turn)
	if stopReason == "" && sess.stopReason != "" {
		stopReason = sess.stopReason
	}
	stopped := stopReason != ""
	if stopped {
		sess.stopReason = stopReason
		delete(m.fgByCall, callID)
	}
	m.mu.Unlock()
	return stopped, stopReason
}

func (m *Manager) clearFgCall(callID string) {
	m.mu.Lock()
	delete(m.fgByCall, callID)
	m.mu.Unlock()
}

func (m *Manager) rollbackSpawningSession(callID string, sess *session) {
	m.mu.Lock()
	if m.fgByCall[callID] == sess {
		delete(m.fgByCall, callID)
	}
	delete(m.sessions, sess.id)
	sess.exited = true
	sess.inFgWait = false
	m.releaseTurnSlotLocked(sess)
	close(sess.detachCh)
	m.broadcastSettledLocked()
	m.mu.Unlock()
	sess.closeLockedFiles()
}

func (m *Manager) callStopReasonLocked(callID, turn string) string {
	if r := m.turnStopped[turn]; r != "" {
		return r
	}
	if r := m.canceledCalls[callID]; r != "" {
		return r
	}
	return ""
}

func (m *Manager) checkCallCancelled(callID, turn string) error {
	m.mu.Lock()
	reason := m.callStopReasonLocked(callID, turn)
	m.mu.Unlock()
	if reason != "" {
		return contract.Fail(reason)
	}
	closed, cancelReason := m.host.CallAdmissionClosed(callID)
	if closed {
		if cancelReason == "" {
			cancelReason = "cancelled"
		}
		return contract.Fail(cancelReason)
	}
	return nil
}

func (m *Manager) CancelForegroundCall(callID, reason string) {
	if m == nil || callID == "" {
		return
	}
	if reason == "" {
		reason = "cancelled"
	}
	m.mu.Lock()
	if prev := m.canceledCalls[callID]; prev == "" || reason == "runtime_stopped" {
		m.canceledCalls[callID] = reason
	}
	sess := m.fgByCall[callID]
	var proc sandbox.SessionProcess
	var cancelLaunch context.CancelFunc
	if sess != nil {
		if sess.stopReason == "" {
			sess.stopReason = reason
		}
		proc = sess.proc
		cancelLaunch = sess.cancelLaunch
	}
	tk := m.fgApprovalsByCall[callID]
	wakeSched := false
	if tk != nil {
		wakeSched = m.cancelApprovalTicketLocked(tk, reason)
	} else {
		for _, rtk := range m.resolvedApprovals {
			if rtk.callID == callID && !rtk.settled && rtk.cancelReason == "" {
				rtk.cancelReason = reason
			}
		}
	}
	m.mu.Unlock()
	if cancelLaunch != nil {
		cancelLaunch()
	}
	if wakeSched && m.host != nil {
		m.host.WakeScheduler()
	}
	if sess != nil {
		sess.fgCancelOnce.Do(func() { close(sess.fgCancelCh) })
		if proc != nil {
			proc.Terminate(reason)
		}
	}
}

func (m *Manager) CleanupCallApproval(callID, reason string) {
	if m == nil || callID == "" {
		return
	}
	if reason == "" {
		reason = "cancelled"
	}
	m.mu.Lock()
	if prev := m.canceledCalls[callID]; prev == "" || reason == "runtime_stopped" {
		m.canceledCalls[callID] = reason
	}
	tk := m.fgApprovalsByCall[callID]
	wakeSched := false
	if tk != nil {
		wakeSched = m.cancelApprovalTicketLocked(tk, reason)
		delete(m.fgApprovalsByCall, callID)
		delete(m.approvals, tk.id)
		m.resolvedApprovals[tk.id] = tk
	} else {
		for _, rtk := range m.resolvedApprovals {
			if rtk.callID == callID && !rtk.settled && rtk.cancelReason == "" {
				rtk.cancelReason = reason
			}
		}
	}
	m.mu.Unlock()
	if wakeSched && m.host != nil {
		m.host.WakeScheduler()
	}
}

func (m *Manager) PurgeResolvedCallApproval(callID string) {
	if m == nil || callID == "" {
		return
	}
	m.mu.Lock()
	for id, tk := range m.resolvedApprovals {
		if tk.callID == callID && tk.settled {
			delete(m.resolvedApprovals, id)
		}
	}
	delete(m.canceledCalls, callID)
	m.mu.Unlock()
}
