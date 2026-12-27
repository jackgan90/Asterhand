package exec

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

type policyDecisionKind int

const (
	decisionTier1 policyDecisionKind = iota
	decisionAllowTier2
	decisionAsk
	decisionDeny
)

type policyDecision struct {
	kind                 policyDecisionKind
	code                 string
	approvalMode         string
	scopeKind            string // "folder" | "command" | "workspace_escalated"
	scopeTarget          string
	scopeTargets         []string
	reason               string
	allFolders           []string
	externalDirs         []string
	allowAnyNonProtected bool
	canSession           bool
	canAlways            bool
	inv                  commandInvocation
}

func (m *Manager) SetTrustCallbacks(persistFn func([]config.TrustRule) error, onApprovalPending func()) {
	if m == nil {
		return
	}
	m.policyMu.Lock()
	m.persistTrustFn = persistFn
	m.onApprovalPending = onApprovalPending
	m.policyMu.Unlock()
}

func (m *Manager) ConfigureTrust(mode, trustRev string, rules []config.TrustRule) {
	if m == nil {
		return
	}
	if mode != config.ExecutionModeTurbo {
		mode = config.ExecutionModeStandard
	}
	cloned := append([]config.TrustRule(nil), rules...)
	// The planner compares resolved directory names. Expand the folder aliases
	// once, before the lock, for deny, ask and allow alike. Command rules stay
	// bound to the exact executable recorded at approval.
	for i := range cloned {
		if cloned[i].Kind == "folder" {
			cloned[i].Pattern = winfs.ExpandShortPath(cloned[i].Pattern)
		}
	}
	m.policyMu.Lock()
	prevMode := m.execMode
	prevAllows := filterTrustRules(m.trustRules, "allow")
	m.execMode = mode
	m.trustRev = trustRev
	m.trustRules = cloned
	m.pruneInvalidatedSessionTrustLocked(prevMode, mode, prevAllows, cloned)
	m.policyMu.Unlock()
}

func (m *Manager) pruneInvalidatedSessionTrustLocked(prevMode, nextMode string, prevAllows, nextRules []config.TrustRule) {
	if prevMode == config.ExecutionModeTurbo && nextMode == config.ExecutionModeStandard {
		m.sessionRules = map[string][]config.TrustRule{}
		m.sessionWorkspaceEscalated = map[string]bool{}
		return
	}
	nextAllows := filterTrustRules(nextRules, "allow")
	removedAllows := make([]config.TrustRule, 0)
	for _, oldRule := range prevAllows {
		if !trustRuleExists(nextAllows, oldRule) {
			removedAllows = append(removedAllows, oldRule)
		}
	}
	restrictive := make([]config.TrustRule, 0)
	for _, r := range nextRules {
		if r.Action == "deny" || r.Action == "ask" {
			restrictive = append(restrictive, r)
		}
	}
	if len(removedAllows) == 0 && len(restrictive) == 0 {
		return
	}
	for conv, list := range m.sessionRules {
		kept := list[:0]
		for _, sr := range list {
			if ruleInvalidated(sr, removedAllows, restrictive) {
				continue
			}
			kept = append(kept, sr)
		}
		if len(kept) == 0 {
			delete(m.sessionRules, conv)
		} else {
			m.sessionRules[conv] = kept
		}
	}
	for _, r := range restrictive {
		if r.Kind == "command" && (r.Pattern == "*" || genericShellOrHostSet[strings.ToLower(r.Pattern)]) {
			m.sessionWorkspaceEscalated = map[string]bool{}
			break
		}
	}
}

func (m *Manager) TrustSnapshot() (string, string, int, []contract.TrustItemView) {
	if m == nil {
		return config.ExecutionModeStandard, "", 0, nil
	}
	m.policyMu.RLock()
	defer m.policyMu.RUnlock()
	mode := m.execMode
	if mode == "" {
		mode = config.ExecutionModeStandard
	}
	var allowed []contract.TrustItemView
	for _, r := range m.trustRules {
		if r.Action != "allow" {
			continue
		}
		label := strings.TrimSpace(r.Label)
		if label == "" {
			label = r.Pattern
		}
		allowed = append(allowed, contract.TrustItemView{ID: r.ID, Kind: r.Kind, Label: label})
	}
	return mode, m.trustRev, len(m.trustRules), allowed
}

func (m *Manager) evaluatePolicy(convID, summary string, req contract.ExecStartRequest, homeRoot, nodeDir string) (policyDecision, error) {
	wsRoot := m.host.WorkspaceRoot()
	protected := m.host.ProtectedDirs(homeRoot)
	if sandbox.CheckElevationVerbs(req.Command) {
		return policyDecision{}, contract.Fail("elevation_verb_denied")
	}
	if _, bad := sandbox.CheckSensitiveReferencesAt(req.Command, wsRoot, m.tempRoot, req.Workdir, protected); bad {
		return policyDecision{}, contract.Fail("sensitive_path_denied")
	}
	if err := checkEnvProtectedPaths(req.Env, wsRoot, m.tempRoot, req.Workdir, protected); err != nil {
		return policyDecision{}, err
	}
	if err := inspectReferencedScripts(wsRoot, m.tempRoot, req.Workdir, req.Command, protected); err != nil {
		return policyDecision{}, err
	}

	inv := parseCommandInvocation(req.Command, req.Workdir, wsRoot, nodeDir)

	m.policyMu.RLock()
	mode := m.execMode
	if mode == "" {
		mode = config.ExecutionModeStandard
	}
	rules := append([]config.TrustRule(nil), m.trustRules...)
	sessionList := append([]config.TrustRule(nil), m.sessionRules[convID]...)
	wsEscalated := m.sessionWorkspaceEscalated[convID]
	m.policyMu.RUnlock()

	extWorkdir, err := validateRequestedWorkdir(wsRoot, m.tempRoot, req, mode, protected)
	if err != nil {
		return policyDecision{}, err
	}
	dirs, err := deriveExternalDirectories(wsRoot, m.tempRoot, req, inv, protected)
	if err != nil {
		return policyDecision{}, err
	}
	if len(dirs) > contract.MaxExternalPaths {
		return policyDecision{}, contract.Fail("broad_scope_denied")
	}
	checkDirs := dirs
	if extWorkdir != "" && !allDirsWithin([]string{extWorkdir}, dirs) {
		checkDirs = append(append([]string(nil), dirs...), extWorkdir)
	}

	if matchesRestrictiveRules(rules, "deny", checkDirs, inv) {
		return policyDecision{kind: decisionDeny, code: "policy_denied"}, nil
	}

	forcedAsk := matchesRestrictiveRules(rules, "ask", checkDirs, inv)
	combinedAllows := append(append([]config.TrustRule(nil), rules...), sessionList...)
	allAllowed := scopeSatisfiedByAllow(dirs, inv, wsEscalated, rules, sessionList)
	scopeKind, scopeTarget, scopeTargets, canSession, canAlways := deriveScopeMetadata(dirs, inv, combinedAllows)

	if mode == config.ExecutionModeStandard && !req.Escalated && !forcedAsk && len(req.ExternalPaths) == 0 && !(len(dirs) > 0 && allAllowed) {
		return policyDecision{kind: decisionTier1, externalDirs: []string{}}, nil
	}
	if err := checkBroadDirectories(checkDirs, req, wsRoot, mode); err != nil {
		return policyDecision{}, err
	}
	if req.Escalated && strings.TrimSpace(req.EscalationReason) == "" && (mode == config.ExecutionModeStandard && !allAllowed || forcedAsk) {
		return policyDecision{}, contract.Fail("escalation_reason_required")
	}
	if forcedAsk || (mode == config.ExecutionModeStandard && !allAllowed) {
		return policyDecision{
			kind:         decisionAsk,
			scopeKind:    scopeKind,
			scopeTarget:  scopeTarget,
			scopeTargets: scopeTargets,
			reason:       SanitizeApprovalReason(req.EscalationReason, summary, req.Command, scopeKind, scopeTarget),
			allFolders:   append([]string(nil), dirs...),
			externalDirs: ensureNonNilStrings(dirs),
			canSession:   canSession,
			canAlways:    canAlways,
			inv:          inv,
		}, nil
	}
	return buildAllowDecision(mode, scopeKind, scopeTarget, dirs, inv, rules, sessionList), nil
}

func validateRequestedWorkdir(wsRoot, tempRoot string, req contract.ExecStartRequest, mode string, protected []sandbox.ProtectedDir) (string, error) {
	wd := strings.TrimSpace(req.Workdir)
	if wd == "" || wd == "." {
		return "", nil
	}
	wsReal := sandbox.ResolveRealishPath(wsRoot)
	if !req.Escalated && mode == config.ExecutionModeStandard && len(req.ExternalPaths) == 0 {
		return "", nil
	}
	wdReal, err := sandbox.ResolveEscalatedWorkdir(wsRoot, wd, nil, true, protected)
	if err != nil {
		return "", err
	}
	if sandbox.PathWithin(wdReal, wsReal) {
		return "", nil
	}
	if mode == config.ExecutionModeStandard && (req.Escalated || len(req.ExternalPaths) > 0) {
		declared, err := deriveDeclaredExternalPaths(wsRoot, tempRoot, req.Workdir, req.ExternalPaths, protected)
		if err != nil {
			return "", err
		}
		if !allDirsWithin([]string{wdReal}, declared) {
			return "", contract.Fail("undeclared_external_workdir")
		}
	}
	return wdReal, nil
}

func buildAllowDecision(mode, scopeKind, scopeTarget string, dirs []string, inv commandInvocation, rules, sessionList []config.TrustRule) policyDecision {
	approvalMode := "session_allow"
	extSpec := ensureNonNilStrings(dirs)
	allowAny := false
	if mode == config.ExecutionModeTurbo {
		approvalMode = "turbo_auto"
		if len(dirs) == 0 {
			extSpec = nil
			allowAny = true
		}
	} else if !scopeCoveredBy(scopeKind, dirs, inv, sessionList) {
		if scopeCoveredBy(scopeKind, dirs, inv, rules) {
			approvalMode = "rule_allow"
		}
	}
	return policyDecision{
		kind:                 decisionAllowTier2,
		approvalMode:         approvalMode,
		scopeKind:            scopeKind,
		scopeTarget:          scopeTarget,
		allFolders:           append([]string(nil), dirs...),
		externalDirs:         extSpec,
		allowAnyNonProtected: allowAny,
		inv:                  inv,
	}
}

func checkEnvProtectedPaths(env map[string]string, wsRoot, tempRoot, workdir string, protected []sandbox.ProtectedDir) error {
	for _, val := range env {
		if val == "" {
			continue
		}
		if _, bad := sandbox.PathTargetsProtected(val, wsRoot, tempRoot, protected); bad {
			return contract.Fail("sensitive_path_denied")
		}
		if _, bad := sandbox.CheckSensitiveReferencesAt(val, wsRoot, tempRoot, workdir, protected); bad {
			return contract.Fail("sensitive_path_denied")
		}
	}
	return nil
}

func normalizeExternalCandidateDir(wsRoot, tempRoot, workdir, raw string, treatAsDir bool, protected []sandbox.ProtectedDir) (string, bool, error) {
	wsReal := sandbox.ResolveRealishPath(wsRoot)
	tmpReal := ""
	if tempRoot != "" {
		tmpReal = sandbox.ResolveRealishPath(tempRoot)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "." {
		return "", false, nil
	}
	if strings.ContainsAny(trimmed, "\x00\r\n\t") || strings.HasPrefix(trimmed, `\\?\`) || strings.HasPrefix(trimmed, `\\.\`) || strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "~") {
		return "", false, contract.Fail("sensitive_path_denied")
	}
	candidate := trimmed
	if !filepath.IsAbs(candidate) {
		if strings.HasPrefix(candidate, "/") || strings.HasPrefix(candidate, `\`) {
			return "", false, contract.Fail("sensitive_path_denied")
		}
		base := wsReal
		if !treatAsDir && workdir != "" && filepath.IsAbs(workdir) {
			base = workdir
		}
		candidate = filepath.Join(base, candidate)
	}
	resolved := sandbox.ResolveRealishPath(candidate)
	if sandbox.PathWithin(resolved, wsReal) || (tmpReal != "" && sandbox.PathWithin(resolved, tmpReal)) {
		return "", false, nil
	}
	if _, bad := sandbox.PathTargetsProtected(resolved, wsRoot, tempRoot, protected); bad {
		return "", false, contract.Fail("sensitive_path_denied")
	}
	dir := nearestExternalDir(resolved, trimmed, treatAsDir)
	if _, bad := sandbox.PathTargetsProtected(dir, wsRoot, tempRoot, protected); bad {
		return "", false, contract.Fail("sensitive_path_denied")
	}
	return dir, true, nil
}

func deriveDeclaredExternalPaths(wsRoot, tempRoot, workdir string, externalPaths []string, protected []sandbox.ProtectedDir) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, p := range externalPaths {
		dir, ok, err := normalizeExternalCandidateDir(wsRoot, tempRoot, workdir, p, false, protected)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		key := strings.ToLower(filepath.ToSlash(dir))
		if !seen[key] {
			seen[key] = true
			out = append(out, dir)
		}
	}
	sort.Strings(out)
	return out, nil
}

func shouldSkipExeCandidate(inv commandInvocation) bool {
	if inv.resolvedExe == "" {
		return false
	}
	if inv.fromPathSearch || isSystemCriticalOrRoot(filepath.Dir(inv.resolvedExe)) {
		return true
	}
	return !inv.compound && !inv.genericHost
}

func deriveExternalDirectories(wsRoot, tempRoot string, req contract.ExecStartRequest, inv commandInvocation, protected []sandbox.ProtectedDir) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	addPath := func(raw string, treatAsDir bool) error {
		dir, ok, err := normalizeExternalCandidateDir(wsRoot, tempRoot, req.Workdir, raw, treatAsDir, protected)
		if err != nil || !ok {
			return err
		}
		key := strings.ToLower(filepath.ToSlash(dir))
		if !seen[key] {
			seen[key] = true
			out = append(out, dir)
		}
		return nil
	}

	declared, err := deriveDeclaredExternalPaths(wsRoot, tempRoot, req.Workdir, req.ExternalPaths, protected)
	if err != nil {
		return nil, err
	}
	for _, dir := range declared {
		key := strings.ToLower(filepath.ToSlash(dir))
		seen[key] = true
		out = append(out, dir)
	}
	if wd := strings.TrimSpace(req.Workdir); wd != "" && wd != "." {
		wdDir, ok, err := normalizeExternalCandidateDir(wsRoot, tempRoot, req.Workdir, wd, true, protected)
		if err != nil {
			return nil, err
		}
		if ok && !allDirsWithin([]string{wdDir}, out) {
			key := strings.ToLower(filepath.ToSlash(wdDir))
			if !seen[key] {
				seen[key] = true
				out = append(out, wdDir)
			}
		}
	}
	if inv.rawTarget != "" && !inv.insideWS && (inv.resolvedExe == "" || !shouldSkipExeCandidate(inv)) {
		if err := addPath(inv.rawTarget, false); err != nil {
			return nil, err
		}
	}
	for _, cand := range sandbox.ExtractExternalPathCandidates(req.Command, wsRoot, tempRoot) {
		if shouldSkipExeCandidate(inv) && pathsEqualOS(cand, inv.resolvedExe) {
			continue
		}
		if err := addPath(cand, false); err != nil {
			return nil, err
		}
	}
	sort.Strings(out)
	return out, nil
}

func nearestExternalDir(resolved, raw string, treatAsDir bool) string {
	info, err := os.Lstat(resolved)
	if err == nil {
		if info.IsDir() {
			return resolved
		}
		return filepath.Dir(resolved)
	}
	trailingSep := strings.HasSuffix(raw, "/") || strings.HasSuffix(raw, `\`)
	if treatAsDir || trailingSep || filepath.Ext(filepath.Base(resolved)) == "" {
		return resolved
	}
	return filepath.Dir(resolved)
}
