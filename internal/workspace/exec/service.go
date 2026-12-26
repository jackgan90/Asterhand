package exec

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func (m *Manager) StartExec(ctx context.Context, req contract.ExecStartRequest) (contract.ExecResult, error) {
	if strings.TrimSpace(req.Command) == "" || len(req.Command) > contract.MaxExecCommandBytes ||
		len(req.EscalationReason) > contract.MaxEscalationReasonInputBytes || len(req.ExternalPaths) > contract.MaxExternalPaths {
		return contract.ExecResult{}, contract.Fail("invalid_request")
	}
	if !m.Supported() {
		return contract.ExecResult{}, contract.Fail("unsupported_platform")
	}
	h, err := m.host.EnterExecCall(req.CallID, "exec_command", false)
	if err != nil {
		return contract.ExecResult{}, err
	}
	defer h.Leave("write")
	scope := h.Scope()
	if scope.Turn == "" {
		return contract.ExecResult{}, contract.Fail("invalid_call")
	}
	decision, err := m.evaluatePolicy(scope.Conversation, h.Summary(), req, h.HomeRoot(), h.NodeDir())
	if err != nil {
		return contract.ExecResult{}, err
	}
	switch decision.kind {
	case decisionDeny:
		m.host.UpdateCallApprovalRecord(h.CallID(), "", "", "denied", decision.code, nil)
		return contract.ExecResult{Status: decision.code, EscalationDenied: true}, nil
	case decisionAsk:
		if ctx.Err() != nil {
			return contract.ExecResult{}, contract.Fail("cancelled")
		}
		yieldDur, timeoutDur := clampExecDurations(req.YieldMs, req.TimeoutSec)
		return m.startApprovalTicket(h, scope, req, decision, h.HomeRoot(), h.NodeDir(), yieldDur, timeoutDur)
	}
	if decision.approvalMode != "" {
		m.host.UpdateCallApprovalRecord(h.CallID(), "", "", decision.approvalMode, "", nil)
	}
	if err := m.host.EnsureExecQuotaAndActivity(); err != nil {
		return contract.ExecResult{}, err
	}
	reservedActivity := true
	defer func() {
		if reservedActivity {
			m.host.RefundExecActivity()
		}
	}()

	if ctx.Err() != nil {
		return contract.ExecResult{}, contract.Fail("cancelled")
	}
	yieldDur, timeoutDur := clampExecDurations(req.YieldMs, req.TimeoutSec)
	escalated := decision.kind == decisionAllowTier2
	meta := approvalMeta{approvalMode: decision.approvalMode}
	sess, err := m.spawnExecSession(h.CallID(), scope, h.Summary(), req, decision.externalDirs, escalated, decision.inv.resolvedExe, nil, true, h.HomeRoot(), h.NodeDir(), timeoutDur, meta)
	if err != nil {
		if !escalated && contract.Code(err) == "sensitive_path_denied" && isOutsideWorkspaceWorkdirCandidate(req.Workdir, m.host.WorkspaceRoot(), m.tempRoot, m.host.ProtectedDirs(h.HomeRoot())) {
			return contract.ExecResult{Status: "failed", Reason: "outside_workspace", EscalationAvailable: true}, nil
		}
		return contract.ExecResult{}, err
	}
	res, keepActivity, err := m.runForegroundExecWait(ctx, h, sess, yieldDur)
	if keepActivity {
		reservedActivity = false
	}
	return res, err
}

func isOutsideWorkspaceWorkdirCandidate(rawWorkdir, wsRoot, tempRoot string, protected []sandbox.ProtectedDir) bool {
	trimmed := strings.TrimSpace(rawWorkdir)
	if trimmed == "" || trimmed == "." {
		return false
	}
	if _, bad := sandbox.PathTargetsProtected(trimmed, wsRoot, tempRoot, protected); bad {
		return false
	}
	wsReal := sandbox.ResolveRealishPath(wsRoot)
	candReal := sandbox.ResolveRealishPath(trimmed)
	return candReal != "" && !sandbox.PathWithin(candReal, wsReal)
}

func clampExecDurations(yieldMsPtr *int, timeoutSec int) (yieldDur, timeoutDur time.Duration) {
	yieldMs := contract.DefaultExecYieldMs
	if yieldMsPtr != nil {
		yieldMs = *yieldMsPtr
	}
	if yieldMs < 0 {
		yieldMs = 0
	}
	if yieldMs > contract.MaxExecYieldMs {
		yieldMs = contract.MaxExecYieldMs
	}
	if timeoutSec <= 0 {
		timeoutSec = contract.DefaultExecTimeoutSec
	}
	if timeoutSec > contract.MaxExecTimeoutSec {
		timeoutSec = contract.MaxExecTimeoutSec
	}
	return time.Duration(yieldMs) * time.Millisecond, time.Duration(timeoutSec) * time.Second
}

func (m *Manager) spawnExecSession(callID string, scope contract.Scope, summary string, req contract.ExecStartRequest, externalDirs []string, escalated bool, expectedExe string, tk *approvalTicket, skipStaticCmdScan bool, homeRoot, nodeDir string, timeout time.Duration, meta approvalMeta) (*session, error) {
	if err := m.host.CheckExecGrant(scope); err != nil {
		return nil, err
	}
	if err := m.checkCallCancelled(callID, scope.Turn); err != nil {
		return nil, err
	}
	verifiedInv, lockedFiles, err := m.verifyAndLockPreSpawn(req, externalDirs, escalated, expectedExe, tk, skipStaticCmdScan, homeRoot, nodeDir)
	if err != nil {
		return nil, err
	}
	launchCtx, cancelLaunch := context.WithCancel(context.Background())
	sess, err := m.preRegisterSpawningSession(callID, scope, summary, req.Command, escalated, meta, lockedFiles, cancelLaunch)
	if err != nil {
		cancelLaunch()
		closeLockedHandles(lockedFiles)
		return nil, err
	}
	if err := m.checkCallCancelled(callID, scope.Turn); err != nil {
		cancelLaunch()
		m.rollbackSpawningSession(callID, sess)
		return nil, err
	}
	spec := buildExecSpawnSpec(m.host.WorkspaceRoot(), m.tempRoot, homeRoot, nodeDir, sess.id, req, externalDirs, escalated, timeout, verifiedInv, m.host.ProtectedDirs(homeRoot))
	spec.AdmitResume = func(resume func() error) error {
		if err := m.host.CheckExecGrant(scope); err != nil {
			return sandbox.NewError("not_authorized")
		}
		return m.admitSessionResume(callID, scope.Turn, sess, resume)
	}
	m.cleanMu.RLock()
	proc, err := m.backend.Start(launchCtx, spec)
	if err != nil {
		cancelLaunch()
		m.cleanMu.RUnlock()
		m.rollbackSpawningSession(callID, sess)
		var se *sandbox.Error
		if errors.As(err, &se) && se.Code != "" {
			return nil, contract.Fail(se.Code)
		}
		return nil, err
	}
	stopped, stopReason := m.attachLaunchedProc(callID, scope.Turn, sess, proc)
	m.cleanMu.RUnlock()
	if !stopped {
		if cerr := m.checkCallCancelled(callID, scope.Turn); cerr != nil {
			stopped, stopReason = true, contract.Code(cerr)
			m.clearFgCall(callID)
		}
	}
	if stopped {
		abortStoppedSpawn(m, sess)
		return nil, contract.Fail(stopReason)
	}
	m.ensureWatchdog(scope.Turn)
	go m.waitDetachedSession(sess)
	return sess, nil
}

func abortStoppedSpawn(m *Manager, sess *session) {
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
