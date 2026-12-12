package workspace

import (
	"context"
	"crypto/rand"
	"io"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
)

type execApprovalMeta struct {
	approvalMode     string
	userApproved     bool
	approvalDecision string
	approvalWaitMs   int64
}

type execSession struct {
	id               string
	scope            Scope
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

func (sess *execSession) closeLockedFiles() {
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

type execManager struct {
	svc                       *Service
	backend                   sandbox.Backend
	tempRoot                  string
	cleanMu                   sync.RWMutex
	mu                        sync.Mutex
	sessions                  map[string]*execSession
	fgByCall                  map[string]*execSession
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

func newExecManager(svc *Service, backend sandbox.Backend, tempRoot string) *execManager {
	return &execManager{
		svc:                       svc,
		backend:                   backend,
		tempRoot:                  tempRoot,
		sessions:                  map[string]*execSession{},
		fgByCall:                  map[string]*execSession{},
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

func (m *execManager) Supported() bool {
	return m != nil && m.backend != nil && m.backend.Supported()
}

func (m *execManager) broadcastSettledLocked() {
	close(m.settledNotify)
	m.settledNotify = make(chan struct{})
}

func (m *execManager) decrementTurnCountLocked(turn string) {
	if cur := m.turnCounts[turn]; cur > 1 {
		m.turnCounts[turn] = cur - 1
	} else {
		delete(m.turnCounts, turn)
	}
}

func (m *execManager) releaseTurnSlotLocked(sess *execSession) {
	if sess == nil || !sess.slotHeld {
		return
	}
	sess.slotHeld = false
	m.decrementTurnCountLocked(sess.turn)
}

func (m *execManager) clearTurnForStart(turn string) {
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

func (m *execManager) preRegisterSpawningSession(callID string, scope Scope, summary, command string, escalated bool, meta execApprovalMeta, lockedFiles []io.Closer, cancelLaunch context.CancelFunc) (*execSession, error) {
	if summary == "" {
		if clean, err := sanitizeSummary(redactCommandSummary(command)); err == nil {
			summary = clean
		}
	}
	wsRoot := ""
	if m.svc != nil {
		wsRoot = m.svc.root
	}
	sess := &execSession{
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
		return nil, fail(stopReason)
	}
	if m.turnCounts[scope.Turn] >= MaxExecSessionsPerTurn {
		m.mu.Unlock()
		return nil, fail("exec_session_limit")
	}
	m.turnCounts[scope.Turn]++
	m.sessions[sess.id] = sess
	m.fgByCall[callID] = sess
	m.mu.Unlock()
	return sess, nil
}

func (s *Service) admitSessionResume(callID, turn string, sess *execSession, resume func() error) error {
	s.sched.mu.Lock()
	e := s.sched.entries[callID]
	closed := e == nil || e.admissionClosed
	cancelReason := ""
	if e != nil {
		cancelReason = e.cancelReason
	}
	s.sched.mu.Unlock()
	if closed {
		if cancelReason == "" {
			cancelReason = "cancelled"
		}
		return sandbox.NewError(cancelReason)
	}
	m := s.exec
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

func (m *execManager) attachLaunchedProc(callID, turn string, sess *execSession, proc sandbox.SessionProcess) (bool, string) {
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

func (m *execManager) clearFgCall(callID string) {
	m.mu.Lock()
	delete(m.fgByCall, callID)
	m.mu.Unlock()
}

func (m *execManager) rollbackSpawningSession(callID string, sess *execSession) {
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

func (m *execManager) callStopReasonLocked(callID, turn string) string {
	if r := m.turnStopped[turn]; r != "" {
		return r
	}
	if r := m.canceledCalls[callID]; r != "" {
		return r
	}
	return ""
}

func (s *Service) checkCallCancelled(callID, turn string) error {
	if s.exec != nil {
		s.exec.mu.Lock()
		reason := s.exec.callStopReasonLocked(callID, turn)
		s.exec.mu.Unlock()
		if reason != "" {
			return fail(reason)
		}
	}
	s.sched.mu.Lock()
	e := s.sched.entries[callID]
	closed := e == nil || e.admissionClosed
	cancelReason := ""
	if e != nil {
		cancelReason = e.cancelReason
	}
	s.sched.mu.Unlock()
	if closed {
		if cancelReason == "" {
			cancelReason = "cancelled"
		}
		return fail(cancelReason)
	}
	return nil
}

func (m *execManager) CancelForegroundCall(callID, reason string) {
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
	if wakeSched {
		m.svc.sched.wake()
	}
	if sess != nil {
		sess.fgCancelOnce.Do(func() { close(sess.fgCancelCh) })
		if proc != nil {
			proc.Terminate(reason)
		}
	}
}

func (m *execManager) CleanupCallApproval(callID, reason string) {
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
	if wakeSched {
		m.svc.sched.wake()
	}
}

func (m *execManager) PurgeResolvedCallApproval(callID string) {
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
