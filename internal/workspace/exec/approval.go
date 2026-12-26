package exec

import (
	"context"
	"crypto/rand"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

type approvalTicket struct {
	id              string
	callID          string
	scope           contract.Scope
	req             contract.ExecStartRequest
	homeRoot        string
	nodeDir         string
	timeoutDur      time.Duration
	yieldDur        time.Duration
	externalDirs    []string
	scopeKind       string
	scopeTarget     string
	allFolders      []string
	inv             commandInvocation
	view            contract.ApprovalView
	snapshot        ticketSnapshot
	createdAt       time.Time
	deadline        time.Time
	decidedAt       time.Time
	decideCh        chan struct{}
	decideOnce      sync.Once
	execDoneCh      chan struct{}
	execDoneOnce    sync.Once
	execRes         contract.ExecResult
	execErr         error
	decision        string
	cancelReason    string
	waiters         int
	claimed         bool
	barrierReleased bool
	settled         bool
}

func (tk *approvalTicket) finishExecution(res contract.ExecResult, err error) {
	tk.execRes = res
	tk.execErr = err
	tk.settled = true
	tk.execDoneOnce.Do(func() { close(tk.execDoneCh) })
}

func (m *Manager) cancelApprovalTicketLocked(tk *approvalTicket, reason string) bool {
	if tk == nil {
		return false
	}
	wakeSched := false
	if !tk.barrierReleased {
		tk.barrierReleased = true
		if m.host != nil {
			m.host.AddAwaitingApproval(-1)
		}
		wakeSched = true
	}
	if tk.decision == "" && tk.cancelReason == "" {
		if reason == "" {
			reason = "cancelled"
		}
		tk.cancelReason = reason
		tk.view.Status = "cancelled"
		tk.decideOnce.Do(func() { close(tk.decideCh) })
	}
	if !tk.claimed && tk.waiters == 0 && !tk.settled {
		tk.claimed = true
		tk.finishExecution(contract.ExecResult{}, contract.Fail(reason))
		m.broadcastSettledLocked()
	}
	return wakeSched
}

func (m *Manager) startApprovalTicket(h CallHandle, scope contract.Scope, req contract.ExecStartRequest, decision policyDecision, homeRoot, nodeDir string, yieldDur, timeoutDur time.Duration) (contract.ExecResult, error) {
	snap, err := captureTicketSnapshot(m.host.WorkspaceRoot(), req, decision.externalDirs, decision.inv)
	if err != nil {
		return contract.ExecResult{}, err
	}
	preview := contract.RedactCommandSummary(req.Command)
	if len(preview) > 280 {
		preview = preview[:280] + "..."
	}
	now := time.Now().UTC()
	tk := &approvalTicket{
		id:           "ap_" + rand.Text(),
		callID:       h.CallID(),
		scope:        scope,
		req:          req,
		homeRoot:     homeRoot,
		nodeDir:      nodeDir,
		timeoutDur:   timeoutDur,
		yieldDur:     yieldDur,
		externalDirs: append([]string(nil), decision.externalDirs...),
		scopeKind:    decision.scopeKind,
		scopeTarget:  decision.scopeTarget,
		allFolders:   append([]string(nil), decision.allFolders...),
		inv:          decision.inv,
		snapshot:     snap,
		createdAt:    now,
		deadline:     now.Add(contract.ApprovalWaitTimeout),
		decideCh:     make(chan struct{}),
		execDoneCh:   make(chan struct{}),
		view: contract.ApprovalView{
			Status:         "pending",
			Kind:           decision.scopeKind,
			Target:         decision.scopeTarget,
			Targets:        append([]string(nil), decision.scopeTargets...),
			Reason:         decision.reason,
			CommandPreview: preview,
			CanSession:     decision.canSession,
			CanAlways:      decision.canAlways,
		},
	}
	tk.view.ID = tk.id
	view := tk.view

	m.mu.Lock()
	if m.turnStopped[scope.Turn] != "" {
		m.mu.Unlock()
		return contract.ExecResult{}, contract.Fail("cancelled")
	}
	m.approvals[tk.id] = tk
	m.fgApprovalsByCall[tk.callID] = tk
	m.host.AddAwaitingApproval(1)
	m.mu.Unlock()

	h.SetPhase(contract.PhaseAwaitingApproval, "approval_pending")
	m.host.UpdateCallApprovalRecord(h.CallID(), contract.PhaseAwaitingApproval, "approval_pending", "pending", "", &view)
	if err := m.host.CheckExecGrant(scope); err != nil {
		m.host.InvalidatePeerApprovals(scope.Source, scope.Grant)
		return contract.ExecResult{}, err
	}

	m.policyMu.RLock()
	notifyFn := m.onApprovalPending
	m.policyMu.RUnlock()
	if notifyFn != nil {
		notifyFn()
	}

	return contract.ExecResult{Status: "approval_required", ApprovalID: tk.id}, nil
}

func (m *Manager) WaitApproval(ctx context.Context, req contract.ExecApprovalWaitRequest) (contract.ExecResult, error) {
	if strings.TrimSpace(req.ApprovalID) == "" {
		return contract.ExecResult{}, contract.Fail("invalid_request")
	}
	h, err := m.host.EnterExecCall(req.CallID, "exec_command", true)
	if err != nil {
		return contract.ExecResult{}, err
	}
	defer h.Leave("write")

	m.mu.Lock()
	tk := m.approvals[req.ApprovalID]
	if tk == nil {
		tk = m.resolvedApprovals[req.ApprovalID]
	}
	if tk == nil || tk.callID != h.CallID() {
		m.mu.Unlock()
		return contract.ExecResult{}, contract.Fail("not_found")
	}
	if tk.claimed {
		doneCh := tk.execDoneCh
		m.mu.Unlock()
		return waitClaimedTicketResult(ctx, tk, doneCh)
	}
	claim := m.waitAndClaimTicketLocked(ctx, tk, req.WaitMs)
	if !claim.claimed {
		return claim.res, claim.err
	}
	m.mu.Lock()
	afterClaimHook := m.onAfterClaimBeforeSpawn
	m.mu.Unlock()
	if afterClaimHook != nil {
		afterClaimHook(h.CallID())
	}

	var res contract.ExecResult
	var resErr error
	defer func() {
		m.mu.Lock()
		tk.finishExecution(res, resErr)
		m.broadcastSettledLocked()
		m.mu.Unlock()
	}()

	switch {
	case claim.expired:
		waitMs := approvalWaitDurationMs(tk.createdAt, tk.deadline)
		m.transitionApprovalToRunning(h, "timeout", "approval_timeout", &claim.viewCopy)
		res = contract.ExecResult{Status: "approval_timeout", ApprovalID: tk.id, Escalated: true, ApprovalMode: "timeout", ApprovalWaitMs: waitMs, EscalationDenied: true}
	case claim.cancelReason != "":
		m.transitionApprovalToRunning(h, "cancelled", "", &claim.viewCopy)
		resErr = contract.Fail(claim.cancelReason)
	case claim.decision == "deny":
		waitMs := approvalWaitDurationMs(tk.createdAt, claim.decidedAt)
		m.transitionApprovalToRunning(h, "denied", "denied_by_user", &claim.viewCopy)
		res = contract.ExecResult{Status: "denied_by_user", ApprovalID: tk.id, Escalated: true, ApprovalMode: "denied", ApprovalDecision: "deny", ApprovalWaitMs: waitMs, EscalationDenied: true}
	default:
		res, resErr = m.spawnApprovedTicket(ctx, h, tk, claim.viewCopy, claim.decidedAt)
	}
	return res, resErr
}

type ticketClaim struct {
	claimed      bool
	res          contract.ExecResult
	err          error
	viewCopy     contract.ApprovalView
	decision     string
	cancelReason string
	expired      bool
	decidedAt    time.Time
}

func (m *Manager) waitAndClaimTicketLocked(ctx context.Context, tk *approvalTicket, waitMs *int) ticketClaim {
	tk.waiters++
	decideCh := tk.decideCh
	deadline := tk.deadline
	m.mu.Unlock()

	if tkDecision, cancelReason := readTicketResolution(m, tk, deadline); tkDecision == "" && cancelReason == "" {
		waitDur := clampApprovalWait(waitMs, deadline)
		if waitDur > 0 {
			timer := time.NewTimer(waitDur)
			select {
			case <-decideCh:
				timer.Stop()
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
	}

	m.mu.Lock()
	if tk.waiters > 0 {
		tk.waiters--
	}
	if tk.claimed {
		doneCh := tk.execDoneCh
		m.mu.Unlock()
		res, err := waitClaimedTicketResult(ctx, tk, doneCh)
		return ticketClaim{res: res, err: err}
	}
	decision := tk.decision
	cancelReason := tk.cancelReason
	expired := decision == "" && cancelReason == "" && !time.Now().Before(tk.deadline)
	viewCopy := tk.view
	if decision == "" && cancelReason == "" && !expired {
		m.mu.Unlock()
		if ctx.Err() != nil {
			return ticketClaim{err: contract.Fail("cancelled")}
		}
		return ticketClaim{res: contract.ExecResult{Status: "approval_required", ApprovalID: tk.id}}
	}
	tk.claimed = true
	wakeSched := false
	if !tk.barrierReleased {
		tk.barrierReleased = true
		m.host.AddAwaitingApproval(-1)
		wakeSched = true
	}
	if expired && tk.view.Status == "pending" {
		tk.view.Status = "expired"
		viewCopy = tk.view
	}
	delete(m.approvals, tk.id)
	delete(m.fgApprovalsByCall, tk.callID)
	m.resolvedApprovals[tk.id] = tk
	m.mu.Unlock()
	if wakeSched {
		m.host.WakeScheduler()
	}
	return ticketClaim{
		claimed: true, viewCopy: viewCopy, decision: decision,
		cancelReason: cancelReason, expired: expired, decidedAt: tk.decidedAt,
	}
}

func waitClaimedTicketResult(ctx context.Context, tk *approvalTicket, doneCh <-chan struct{}) (contract.ExecResult, error) {
	select {
	case <-doneCh:
		return tk.execRes, tk.execErr
	case <-ctx.Done():
		return contract.ExecResult{}, contract.Fail("cancelled")
	}
}

func approvalWaitDurationMs(start, end time.Time) int64 {
	if start.IsZero() || end.IsZero() {
		return 0
	}
	return max(int64(0), end.Sub(start).Milliseconds())
}

func decisionToApprovalMode(decision string) string {
	switch decision {
	case "allow_session":
		return "session_allow"
	case "allow_always":
		return "rule_allow"
	default:
		return "once"
	}
}

func (m *Manager) spawnApprovedTicket(ctx context.Context, h CallHandle, tk *approvalTicket, viewCopy contract.ApprovalView, decidedAt time.Time) (contract.ExecResult, error) {
	if err := m.host.CheckExecGrant(tk.scope); err != nil {
		viewCopy.Status = "cancelled"
		m.transitionApprovalToRunning(h, "cancelled", "not_authorized", &viewCopy)
		return contract.ExecResult{}, err
	}
	if err := m.checkCallCancelled(h.CallID(), tk.scope.Turn); err != nil {
		viewCopy.Status = "cancelled"
		m.transitionApprovalToRunning(h, "cancelled", "", &viewCopy)
		return contract.ExecResult{}, err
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
		viewCopy.Status = "cancelled"
		m.transitionApprovalToRunning(h, "cancelled", "", &viewCopy)
		return contract.ExecResult{}, contract.Fail("cancelled")
	}
	extDirs := ensureNonNilStrings(tk.externalDirs)
	modeTag := decisionToApprovalMode(tk.decision)
	meta := approvalMeta{
		approvalMode:     modeTag,
		userApproved:     true,
		approvalDecision: tk.decision,
		approvalWaitMs:   approvalWaitDurationMs(tk.createdAt, decidedAt),
	}
	sess, err := m.spawnExecSession(h.CallID(), tk.scope, h.Summary(), tk.req, extDirs, true, tk.snapshot.exePath, tk, false, h.HomeRoot(), h.NodeDir(), tk.timeoutDur, meta)
	if err != nil {
		switch contract.Code(err) {
		case "approval_tampered":
			viewCopy.Status = "cancelled"
			m.transitionApprovalToRunning(h, "tampered", "approval_tampered", &viewCopy)
		case "cancelled", "runtime_stopped", "not_authorized":
			viewCopy.Status = "cancelled"
			m.transitionApprovalToRunning(h, "cancelled", "", &viewCopy)
		}
		return contract.ExecResult{}, err
	}
	if err := m.checkCallCancelled(h.CallID(), tk.scope.Turn); err != nil {
		_, _ = m.abortSyncExec(sess)
		viewCopy.Status = "cancelled"
		m.transitionApprovalToRunning(h, "cancelled", "", &viewCopy)
		return contract.ExecResult{}, err
	}
	var trustPersistErr error
	if tk.decision == "allow_session" || tk.decision == "allow_always" {
		rulesToAdd := buildApprovalTrustRules(tk, time.Now().UTC().Format(time.RFC3339))
		if trustPersistErr = m.host.CheckExecGrant(tk.scope); trustPersistErr == nil {
			trustPersistErr = m.applyApprovedTrust(tk.scope.Conversation, tk.scopeKind, tk.decision, rulesToAdd)
		}
	}
	if trustPersistErr != nil {
		modeTag = "once"
		m.mu.Lock()
		sess.approvalMode = "once"
		m.mu.Unlock()
	}
	viewCopy.Status = "approved"
	m.transitionApprovalToRunning(h, modeTag, "", &viewCopy)

	res, keepActivity, err := m.runForegroundExecWait(ctx, h, sess, tk.yieldDur)
	if keepActivity {
		reservedActivity = false
	}
	if trustPersistErr != nil {
		code := contract.Code(trustPersistErr)
		res.RulePersistError = code
		msg := "trust_persist_failed:" + code
		if res.Warning == "" {
			res.Warning = msg
		} else {
			res.Warning += ";" + msg
		}
	}
	return res, err
}

func (m *Manager) transitionApprovalToRunning(h CallHandle, approvalMode, detail string, view *contract.ApprovalView) {
	h.SetPhase(contract.PhaseRunning, "")
	m.host.UpdateCallApprovalRecord(h.CallID(), contract.PhaseRunning, "", approvalMode, detail, view)
}

func (m *Manager) expireApprovalTicketLocked(tk *approvalTicket) bool {
	tk.view.Status = "expired"
	wakeSched := false
	if !tk.barrierReleased {
		tk.barrierReleased = true
		m.host.AddAwaitingApproval(-1)
		wakeSched = true
	}
	if tk.waiters == 0 && !tk.claimed {
		tk.claimed = true
		tk.finishExecution(contract.ExecResult{
			Status: "approval_timeout", ApprovalID: tk.id, Escalated: true,
			ApprovalMode: "timeout", ApprovalWaitMs: approvalWaitDurationMs(tk.createdAt, tk.deadline), EscalationDenied: true,
		}, nil)
		m.broadcastSettledLocked()
	}
	tk.decideOnce.Do(func() { close(tk.decideCh) })
	return wakeSched
}

func (m *Manager) ApproveToolCallForTurn(conversationID, turnID, approvalID, decision string) (string, error) {
	if m == nil {
		return "", contract.Fail("unsupported_platform")
	}
	if decision != "allow_once" && decision != "allow_session" && decision != "allow_always" && decision != "deny" {
		return "", contract.Fail("invalid_request")
	}
	m.mu.Lock()
	tk := m.approvals[approvalID]
	if tk == nil || tk.scope.Conversation != conversationID || (turnID != "" && tk.scope.Turn != turnID) {
		m.mu.Unlock()
		return "", contract.Fail("not_found")
	}
	if tk.scope.Source != "" {
		scope := tk.scope
		m.mu.Unlock()
		if err := m.host.CheckExecGrant(scope); err != nil {
			m.host.InvalidatePeerApprovals(scope.Source, scope.Grant)
			return "", err
		}
		m.mu.Lock()
		if m.approvals[approvalID] != tk {
			m.mu.Unlock()
			return "", contract.Fail("already_resolved")
		}
	}
	if tk.decision != "" || tk.cancelReason != "" || tk.claimed || tk.settled {
		m.mu.Unlock()
		return "", contract.Fail("already_resolved")
	}
	if decision == "allow_session" && !tk.view.CanSession {
		m.mu.Unlock()
		return "", contract.Fail("invalid_request")
	}
	if decision == "allow_always" && !tk.view.CanAlways {
		m.mu.Unlock()
		return "", contract.Fail("broad_scope_denied")
	}
	if !time.Now().Before(tk.deadline) {
		wakeSched := m.expireApprovalTicketLocked(tk)
		m.mu.Unlock()
		if wakeSched {
			m.host.WakeScheduler()
		}
		return "", contract.Fail("approval_timeout")
	}
	tk.decision = decision
	tk.decidedAt = time.Now()
	approvalMode := "once"
	if decision == "deny" {
		tk.view.Status = "denied"
		approvalMode = "denied"
	} else {
		tk.view.Status = "approved"
		approvalMode = decisionToApprovalMode(decision)
	}
	wakeSched := false
	if !tk.barrierReleased {
		tk.barrierReleased = true
		m.host.AddAwaitingApproval(-1)
		wakeSched = true
	}
	viewCopy := tk.view
	callID := tk.callID
	tk.decideOnce.Do(func() { close(tk.decideCh) })
	m.mu.Unlock()

	if wakeSched {
		m.host.WakeScheduler()
	}
	m.host.UpdateCallApprovalRecord(callID, "", "", approvalMode, "", &viewCopy)
	return callID, nil
}

func (m *Manager) applyApprovedTrust(convID, scopeKind, decision string, rulesToAdd []config.TrustRule) error {
	switch decision {
	case "allow_session":
		m.policyMu.Lock()
		if scopeKind == "workspace_escalated" {
			m.sessionWorkspaceEscalated[convID] = true
		} else {
			existing := m.sessionRules[convID]
			for _, rule := range rulesToAdd {
				if !trustRuleExists(existing, rule) {
					existing = append(existing, rule)
				}
			}
			m.sessionRules[convID] = existing
		}
		m.policyMu.Unlock()
	case "allow_always":
		if len(rulesToAdd) == 0 {
			return nil
		}
		m.policyMu.RLock()
		persistFn := m.persistTrustFn
		m.policyMu.RUnlock()
		if persistFn != nil {
			return persistFn(rulesToAdd)
		}
		m.policyMu.Lock()
		for _, rule := range rulesToAdd {
			if !trustRuleExists(m.trustRules, rule) {
				m.trustRules = append(m.trustRules, rule)
			}
		}
		m.policyMu.Unlock()
	}
	return nil
}

func buildApprovalTrustRules(tk *approvalTicket, createdAt string) []config.TrustRule {
	if tk.scopeKind == "folder" && len(tk.allFolders) > 0 {
		rules := make([]config.TrustRule, 0, len(tk.allFolders))
		for _, folder := range tk.allFolders {
			rules = append(rules, config.TrustRule{
				ID:        "tr_" + rand.Text(),
				Kind:      "folder",
				Pattern:   folder,
				Action:    "allow",
				Label:     folder,
				CreatedAt: createdAt,
			})
		}
		return rules
	}
	if tk.scopeKind == "command" && tk.inv.resolvedExe != "" {
		label := filepath.Base(tk.inv.resolvedExe)
		if dir := filepath.Dir(tk.inv.resolvedExe); dir != "" && dir != "." {
			label = label + " (" + dir + ")"
		}
		return []config.TrustRule{{
			ID:        "tr_" + rand.Text(),
			Kind:      "command",
			Pattern:   tk.inv.resolvedExe,
			Action:    "allow",
			Label:     label,
			CreatedAt: createdAt,
		}}
	}
	return nil
}

func readTicketResolution(m *Manager, tk *approvalTicket, deadline time.Time) (string, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if tk.decision != "" || tk.cancelReason != "" {
		return tk.decision, tk.cancelReason
	}
	if !time.Now().Before(deadline) {
		return "timeout", ""
	}
	return "", ""
}

func clampApprovalWait(waitPtr *int, deadline time.Time) time.Duration {
	ms := contract.MaxExecHttpPollMs
	if waitPtr != nil {
		ms = *waitPtr
	}
	if ms < 0 {
		ms = 0
	}
	if ms > contract.MaxExecHttpPollMs {
		ms = contract.MaxExecHttpPollMs
	}
	dur := time.Duration(ms) * time.Millisecond
	rem := time.Until(deadline)
	if rem < 0 {
		return 0
	}
	if rem < dur {
		return rem
	}
	return dur
}
