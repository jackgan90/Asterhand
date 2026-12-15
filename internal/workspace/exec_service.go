package workspace

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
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

func (s *Service) enterExecCall(id, expectedTool string, allowAwaiting bool) (*call, *schedEntry, Scope, string, string, string, error) {
	s.mu.Lock()
	if !s.enabled || !platformSupported() {
		s.mu.Unlock()
		return nil, nil, Scope{}, "", "", "", fail("not_authorized")
	}
	if s.blocked {
		s.mu.Unlock()
		return nil, nil, Scope{}, "", "", "", fail("reconciliation_required")
	}
	c := s.lookupActiveCallLocked(id)
	homeRoot := s.homeRoot
	nodeDir := s.bundledNodeDir
	s.mu.Unlock()
	if c == nil || c.entry == nil {
		return nil, nil, Scope{}, "", "", "", fail("invalid_call")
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
		return nil, nil, Scope{}, "", "", "", fail(reason)
	}
	e.inflight++
	s.sched.mu.Unlock()
	return c, e, c.op.Scope, c.op.Summary, homeRoot, nodeDir, nil
}

func (s *Service) StartExec(ctx context.Context, req ExecStartRequest) (ExecResult, error) {
	if strings.TrimSpace(req.Command) == "" || len(req.Command) > MaxExecCommandBytes || len(req.EscalationReason) > MaxEscalationReasonInputBytes || len(req.ExternalPaths) > MaxExternalPaths {
		return ExecResult{}, fail("invalid_request")
	}
	if !s.exec.Supported() {
		return ExecResult{}, fail("unsupported_platform")
	}
	c, e, scope, summary, homeRoot, nodeDir, err := s.enterExecCall(req.CallID, "exec_command", false)
	if err != nil {
		return ExecResult{}, err
	}
	defer s.leaveCallIO(e, EffectWrite, DefaultRoot, "")
	if scope.Turn == "" {
		return ExecResult{}, fail("invalid_call")
	}
	decision, err := s.evaluateExecPolicy(scope.Conversation, summary, req, homeRoot, nodeDir)
	if err != nil {
		return ExecResult{}, err
	}
	switch decision.kind {
	case decisionDeny:
		s.updateCallApprovalRecord(c.op.ID, "", "", "denied", decision.code, nil)
		return ExecResult{Status: decision.code, EscalationDenied: true}, nil
	case decisionAsk:
		if ctx.Err() != nil {
			return ExecResult{}, fail("cancelled")
		}
		yieldDur, timeoutDur := clampExecDurations(req.YieldMs, req.TimeoutSec)
		return s.startApprovalTicket(c, e, scope, req, decision, homeRoot, nodeDir, yieldDur, timeoutDur)
	}
	if decision.approvalMode != "" {
		s.updateCallApprovalRecord(c.op.ID, "", "", decision.approvalMode, "", nil)
	}
	if err := s.ensureExecQuotaAndActivity(); err != nil {
		return ExecResult{}, err
	}
	reservedActivity := true
	defer func() {
		if reservedActivity {
			s.refundExecActivity()
		}
	}()

	if ctx.Err() != nil {
		return ExecResult{}, fail("cancelled")
	}
	yieldDur, timeoutDur := clampExecDurations(req.YieldMs, req.TimeoutSec)
	escalated := decision.kind == decisionAllowTier2
	meta := execApprovalMeta{approvalMode: decision.approvalMode}
	sess, err := s.spawnExecSession(c.op.ID, scope, summary, req, decision.externalDirs, escalated, decision.inv.resolvedExe, nil, true, homeRoot, nodeDir, timeoutDur, meta)
	if err != nil {
		if !escalated && Code(err) == "sensitive_path_denied" && isOutsideWorkspaceWorkdirCandidate(req.Workdir, s.root, s.exec.tempRoot, homeRoot) {
			return ExecResult{Status: "failed", Reason: "outside_workspace", EscalationAvailable: true}, nil
		}
		return ExecResult{}, err
	}
	res, keepActivity, err := s.runForegroundExecWait(ctx, e, sess, yieldDur)
	if keepActivity {
		reservedActivity = false
	}
	return res, err
}

func isOutsideWorkspaceWorkdirCandidate(rawWorkdir, wsRoot, tempRoot, homeRoot string) bool {
	trimmed := strings.TrimSpace(rawWorkdir)
	if trimmed == "" || trimmed == "." {
		return false
	}
	if _, bad := sandbox.PathTargetsProtected(trimmed, wsRoot, tempRoot, sandbox.DefaultProtectedDirs(homeRoot)); bad {
		return false
	}
	wsReal := sandbox.ResolveRealishPath(wsRoot)
	candReal := sandbox.ResolveRealishPath(trimmed)
	return candReal != "" && !sandbox.PathWithin(candReal, wsReal)
}

func clampExecDurations(yieldMsPtr *int, timeoutSec int) (yieldDur, timeoutDur time.Duration) {
	yieldMs := DefaultExecYieldMs
	if yieldMsPtr != nil {
		yieldMs = *yieldMsPtr
	}
	if yieldMs < 0 {
		yieldMs = 0
	}
	if yieldMs > MaxExecYieldMs {
		yieldMs = MaxExecYieldMs
	}
	if timeoutSec <= 0 {
		timeoutSec = DefaultExecTimeoutSec
	}
	if timeoutSec > MaxExecTimeoutSec {
		timeoutSec = MaxExecTimeoutSec
	}
	return time.Duration(yieldMs) * time.Millisecond, time.Duration(timeoutSec) * time.Second
}

func (s *Service) spawnExecSession(callID string, scope Scope, summary string, req ExecStartRequest, externalDirs []string, escalated bool, expectedExe string, tk *approvalTicket, skipStaticCmdScan bool, homeRoot, nodeDir string, timeout time.Duration, approvalMeta execApprovalMeta) (*execSession, error) {
	if err := s.checkExecGrant(scope); err != nil {
		return nil, err
	}
	if err := s.checkCallCancelled(callID, scope.Turn); err != nil {
		return nil, err
	}
	verifiedInv, lockedFiles, err := s.verifyAndLockPreSpawn(req, externalDirs, escalated, expectedExe, tk, skipStaticCmdScan, homeRoot, nodeDir)
	if err != nil {
		return nil, err
	}
	m := s.exec
	launchCtx, cancelLaunch := context.WithCancel(context.Background())
	sess, err := m.preRegisterSpawningSession(callID, scope, summary, req.Command, escalated, approvalMeta, lockedFiles, cancelLaunch)
	if err != nil {
		cancelLaunch()
		closeLockedHandles(lockedFiles)
		return nil, err
	}
	if err := s.checkCallCancelled(callID, scope.Turn); err != nil {
		cancelLaunch()
		m.rollbackSpawningSession(callID, sess)
		return nil, err
	}
	spec := buildExecSpawnSpec(s.root, m.tempRoot, homeRoot, nodeDir, sess.id, req, externalDirs, escalated, timeout, verifiedInv)
	spec.AdmitResume = func(resume func() error) error {
		if err := s.checkExecGrant(scope); err != nil {
			return sandbox.NewError("not_authorized")
		}
		return s.admitSessionResume(callID, scope.Turn, sess, resume)
	}
	m.cleanMu.RLock()
	// Background-capable exec sessions outlive the originating HTTP request; foreground
	// cancellation is enforced via launchCtx, admitSessionResume, and runForegroundExecWait.
	proc, err := m.backend.Start(launchCtx, spec)
	if err != nil {
		cancelLaunch()
		m.cleanMu.RUnlock()
		m.rollbackSpawningSession(callID, sess)
		var se *sandbox.Error
		if errors.As(err, &se) && se.Code != "" {
			return nil, fail(se.Code)
		}
		return nil, err
	}
	stopped, stopReason := m.attachLaunchedProc(callID, scope.Turn, sess, proc)
	m.cleanMu.RUnlock()
	if !stopped {
		if cerr := s.checkCallCancelled(callID, scope.Turn); cerr != nil {
			stopped, stopReason = true, Code(cerr)
			m.clearFgCall(callID)
		}
	}
	if stopped {
		abortStoppedSpawn(m, sess)
		return nil, fail(stopReason)
	}
	m.ensureWatchdog(scope.Turn)
	go s.waitDetachedSession(sess)
	return sess, nil
}

func abortStoppedSpawn(m *execManager, sess *execSession) {
	m.mu.Lock()
	reason := sess.stopReason
	m.mu.Unlock()
	if reason == "" {
		reason = "cancelled"
	}
	sess.proc.Terminate(reason)
	select {
	case <-sess.proc.Done():
	case <-time.After(3 * time.Second):
	}
	waitSessionProcessesStopped(sess.proc, 1500*time.Millisecond)
	sess.closeLockedFiles()
	m.mu.Lock()
	sess.exited = true
	sess.inFgWait = false
	m.releaseTurnSlotLocked(sess)
	close(sess.detachCh)
	m.broadcastSettledLocked()
	m.mu.Unlock()
}
