package workers

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/platform/commandtext"
	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

type RiskAssessment struct {
	RiskLevel        string
	HardRedline      bool
	HardDeny         bool
	OutsideWorkspace bool
	Reasons          []string
}

func NormalizeApprovalMode(accessMode, requested string, caps harnesses.Capabilities) (string, string, error) {
	req := strings.TrimSpace(strings.ToLower(requested))
	if accessMode == harnesses.AccessReadOnly {
		switch req {
		case "", ApprovalModeAuto, ApprovalModeDenyEscalation, ApprovalModeStrictDeny:
			return ApprovalModeDenyEscalation, ApprovalModeDenyEscalation, nil
		case ApprovalModeAskHuman:
			return "", "", core.Fail("invalid_parameters", "read_only workers do not allow escalation approvals")
		default:
			return "", "", core.Fail("invalid_parameters", "approval_mode must be auto, ask_human, or strict_deny")
		}
	}
	if req == "" {
		req = ApprovalModeAuto
	}
	switch req {
	case ApprovalModeAuto:
		if caps.SupportsAutoApproval {
			return ApprovalModeAuto, ApprovalModeAuto, nil
		}
		return ApprovalModeAuto, ApprovalModeAskHuman, nil
	case ApprovalModeAskHuman:
		return ApprovalModeAskHuman, ApprovalModeAskHuman, nil
	case ApprovalModeStrictDeny:
		return ApprovalModeStrictDeny, ApprovalModeStrictDeny, nil
	default:
		return "", "", core.Fail("invalid_parameters", "approval_mode must be auto, ask_human, or strict_deny")
	}
}

// NormalizeMemoryMode validates and normalizes the worker cross-session memory policy.
// An omitted value ("" when explicit is false) defaults to MemoryModeDefault; any
// explicit value (including "" when explicit is true) must match the exact enum.
func NormalizeMemoryMode(requested string, explicit ...bool) (string, error) {
	isExplicit := len(explicit) > 0 && explicit[0]
	switch requested {
	case "":
		if isExplicit {
			return "", core.Fail("invalid_parameters", "memory_mode must be default or disabled")
		}
		return MemoryModeDefault, nil
	case MemoryModeDefault:
		return MemoryModeDefault, nil
	case MemoryModeDisabled:
		return MemoryModeDisabled, nil
	default:
		return "", core.Fail("invalid_parameters", "memory_mode must be default or disabled")
	}
}

var (
	reDestructiveOS = regexp.MustCompile(`(?i)\b(format(\.com|\.exe)?\s+[a-z]:|diskpart\b|bcdedit\b|shutdown(\.exe)?\b|restart-computer\b|stop-computer\b|reg(\.exe)?\s+(delete|add)\s+[^\n]*(hklm|hkey_local_machine)|sc(\.exe)?\s+(delete|config|stop)\b|net(\.exe)?\s+(user|localgroup)\b|takeown(\.exe)?\b|mkfs(\.[a-z0-9]+)?\b|dd\s+if=)`)
	reRootOrHomeDel = regexp.MustCompile(`(?i)(rm\s+-[a-z]*r[a-z]*f|rm\s+-[a-z]*f[a-z]*r|remove-item\b[^\n]*-recurse|rd\s+/s|rmdir\s+/s|del\s+/s)[^\n]*([a-z]:[\\/]\s*$|[a-z]:[\\/](windows|program files|users|programdata)|\s+/\s*$|\s+~([\\/]|\s|$)|\$env:userprofile|%userprofile%)`)
)

func EvaluateInteractionRisk(nodeHome, workspaceRoot, accessMode string, req InteractionRequest) RiskAssessment {
	out := RiskAssessment{RiskLevel: "medium"}
	if req.Kind == InteractionInput {
		out.RiskLevel = "low"
		return out
	}
	if accessMode == harnesses.AccessReadOnly {
		out.RiskLevel = "critical"
		out.HardRedline = true
		out.HardDeny = true
		out.Reasons = append(out.Reasons, "read_only worker cannot escalate permissions")
		return out
	}

	canonWS, _ := harnesses.CanonicalPath(workspaceRoot)
	cmd := strings.TrimSpace(req.Command)

	if cmd != "" {
		if reDestructiveOS.MatchString(cmd) {
			out.RiskLevel = "critical"
			out.HardRedline = true
			out.Reasons = append(out.Reasons, "Destructive OS-level or system administration command")
		}
		if reRootOrHomeDel.MatchString(cmd) {
			out.RiskLevel = "critical"
			out.HardRedline = true
			out.Reasons = append(out.Reasons, "Recursive deletion targeting root, system, or user home path")
		}
		if hasSensitiveCredentialRef(cmd, canonWS) {
			out.RiskLevel = "critical"
			out.HardRedline = true
			out.Reasons = append(out.Reasons, "Command references sensitive credential or harness configuration directory")
		}
	}

	relBase, wdErrPath := resolveCommandBaseDir(canonWS, req.Workdir, nodeHome)
	var pathCands []string
	pathCands = append(pathCands, req.Paths...)
	if wdErrPath != "" {
		pathCands = append(pathCands, wdErrPath)
	}
	pathCands = append(pathCands, extractCommandPaths(cmd)...)

	var trackedCands []trackedCommandCandidate
	if cmd != "" {
		trackedCands = extractTrackedCommandPaths(cmd, relBase, canonWS)
	}

	evalResolved := func(resolved, rawAbs string) {
		if resolved == "" {
			return
		}
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			out.RiskLevel = "critical"
			out.HardRedline = true
			out.OutsideWorkspace = true
			out.Reasons = appendUniqueReason(out.Reasons, "Targets protected system, node data, or credential path")
			return
		}
		if canonWS != "" && !harnesses.WithinRoot(canonWS, resolved) {
			out.OutsideWorkspace = true
			if out.RiskLevel != "critical" {
				out.RiskLevel = "high"
			}
			out.Reasons = appendUniqueReason(out.Reasons, "Targets path outside worker workspace")
			if isRecursiveDeleteCommand(cmd) {
				out.RiskLevel = "critical"
				out.HardRedline = true
				out.Reasons = appendUniqueReason(out.Reasons, "Recursive deletion outside worker workspace")
			}
		}
	}

	evalCandidate := func(raw, base string) {
		raw = commandtext.TrimShellQuotes(raw)
		if raw == "" {
			return
		}
		resolved, rawAbs := expandCandidatePathWithRaw(raw, base)
		evalResolved(resolved, rawAbs)
	}

	for _, raw := range pathCands {
		evalCandidate(raw, relBase)
	}
	for _, item := range trackedCands {
		evalCandidate(item.raw, item.base)
	}

	// Escalation keywords (e.g. danger-full-access) elevate risk to high when not already critical.
	combined := strings.ToLower(req.ToolName + " " + req.Summary + " " + req.Reason)
	if strings.Contains(combined, "danger-full-access") || strings.Contains(combined, "full-access") || strings.Contains(combined, "escalat") {
		if out.RiskLevel == "low" || out.RiskLevel == "medium" {
			out.RiskLevel = "high"
		}
	}
	return out
}

func isRecursiveDeleteCommand(cmd string) bool {
	lower := strings.ToLower(cmd)
	return strings.Contains(lower, "rm -rf") ||
		strings.Contains(lower, "rm -fr") ||
		(strings.Contains(lower, "remove-item") && strings.Contains(lower, "-recurse")) ||
		strings.Contains(lower, "rd /s") ||
		strings.Contains(lower, "rmdir /s") ||
		strings.Contains(lower, "del /s")
}

func hasSensitiveCredentialRef(cmd, canonWS string) bool {
	slashCmd := strings.ReplaceAll(cmd, `\`, `/`)
	lower := commandtext.ASCIILower(slashCmd)
	alwaysBlockedMarkers := []string{
		"/.ssh/", "/.ssh\"", "/.ssh'", "/.ssh ",
		"/.aws/", "/.gnupg/", "/.kube/", "/.azure/",
		"/.config/gcloud",
		"/.claude.json",
	}
	for _, m := range alwaysBlockedMarkers {
		if strings.Contains(lower, m) || strings.HasSuffix(lower, strings.TrimRight(m, "/ ")) {
			return true
		}
	}
	wsNorm := allowedHarnessMarkerWorkspaceNorm(canonWS)
	for _, name := range privatedirs.HarnessHomes() {
		trimmed := "/" + commandtext.ASCIILower(name)
		marker := trimmed + "/"
		if markerRefsOutsideAllowedWorkspace(slashCmd, lower, marker, wsNorm) {
			return true
		}
		if strings.HasSuffix(lower, trimmed) {
			pos := len(lower) - len(trimmed)
			if !isExemptHarnessMarkerAt(slashCmd, lower, pos, wsNorm) {
				return true
			}
		}
	}
	return false
}

func allowedHarnessMarkerWorkspaceNorm(canonWS string) string {
	if canonWS == "" || !canExemptHarnessMarkerForWorkspace(canonWS) {
		return ""
	}
	return normalizeSlashForCompare(canonWS)
}

func canExemptHarnessMarkerForWorkspace(canonWS string) bool {
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		if cu, err := harnesses.CanonicalPath(homeDir); err == nil {
			for _, rel := range privatedirs.HarnessHomes() {
				if harnesses.WithinRoot(filepath.Join(cu, rel), canonWS) {
					return harnesses.IsAllowedHarnessWorktreePath(canonWS)
				}
			}
		}
	}
	return harnesses.IsRepoHarnessWorktreePath(canonWS) && !isHardRedlinePath(canonWS, "", "")
}

func normalizeSlashForCompare(p string) string {
	s := strings.TrimRight(strings.ReplaceAll(filepath.Clean(p), `\`, `/`), "/")
	if runtime.GOOS == "windows" {
		s = strings.ToLower(s)
	}
	return s
}

func markerRefsOutsideAllowedWorkspace(slashCmd, lower, marker, wsNorm string) bool {
	idx := 0
	for {
		pos := strings.Index(lower[idx:], marker)
		if pos < 0 {
			return false
		}
		absPos := idx + pos
		if !isExemptHarnessMarkerAt(slashCmd, lower, absPos, wsNorm) {
			return true
		}
		idx = absPos + 1
	}
}

func isExemptHarnessMarkerAt(slashCmd, lower string, absPos int, wsNorm string) bool {
	if wsNorm == "" {
		return false
	}
	span := extractSlashPathSpanAt(slashCmd, lower, absPos)
	if span == "" {
		return false
	}
	expanded := expandSlashHomePrefix(span)
	if commandtext.HasDotDotSegment(expanded) {
		return false
	}
	norm := strings.TrimRight(expanded, "/")
	if runtime.GOOS == "windows" {
		norm = strings.ToLower(filepath.ToSlash(winfs.ExpandShortPath(norm)))
	}
	return norm == wsNorm || strings.HasPrefix(norm, wsNorm+"/")
}

func expandCandidatePathWithRaw(raw, workspaceRoot string) (string, string) {
	if rest, ok := commandtext.StripHomePrefix(raw); ok {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			raw = filepath.Join(home, rest)
		}
	}
	if !filepath.IsAbs(raw) && workspaceRoot != "" {
		raw = filepath.Join(workspaceRoot, raw)
	}
	rawAbs, err := harnesses.AbsCleanPath(raw)
	if err != nil {
		rawAbs = filepath.Clean(raw)
	}
	canon, err := harnesses.CanonicalPath(raw)
	if err != nil {
		return rawAbs, rawAbs
	}
	return canon, rawAbs
}

func expandCandidatePath(raw, workspaceRoot string) string {
	canon, _ := expandCandidatePathWithRaw(raw, workspaceRoot)
	return canon
}

func isHardRedlinePath(canon, nodeHome, canonWS string) bool {
	return isHardRedlineTarget(canon, "", nodeHome, canonWS)
}

func isHardRedlineTarget(canon, rawAbs, nodeHome, canonWS string) bool {
	if canon == "" {
		return false
	}
	if filepath.Dir(canon) == canon || harnesses.MatchesPrivateDataPath(nodeHome, rawAbs, canon) {
		return true
	}
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		rawUser, _ := harnesses.AbsCleanPath(homeDir)
		cu, _ := harnesses.CanonicalPath(homeDir)
		for _, u := range []string{rawUser, cu} {
			if u != "" && (harnesses.SamePath(u, canon) || (rawAbs != "" && harnesses.SamePath(u, rawAbs))) {
				return true
			}
		}
		for _, rel := range privatedirs.HarnessHomes() {
			rawSens := ""
			if rawUser != "" {
				rawSens = filepath.Join(rawUser, rel)
			}
			canonSens := ""
			if cu != "" {
				canonSens = filepath.Join(cu, rel)
			}
			hitCanon := (rawSens != "" && harnesses.WithinRoot(rawSens, canon)) || harnesses.MatchesSensitiveRootPath(canonSens, "", canon)
			hitRaw := rawAbs != "" && ((rawSens != "" && harnesses.WithinRoot(rawSens, rawAbs)) || harnesses.MatchesSensitiveRootPath(canonSens, rawAbs, ""))
			if (hitCanon || hitRaw) && !(canonWS != "" && harnesses.WithinRoot(canonWS, canon) && harnesses.IsAllowedHarnessWorktreePath(canonWS) && (!hitRaw || harnesses.WithinRoot(canonWS, winfs.ExpandShortPath(rawAbs)))) {
				return true
			}
		}
	}
	if runtime.GOOS == "windows" {
		for _, env := range []string{"SystemRoot", "WINDIR", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
			if v := os.Getenv(env); v != "" && harnesses.MatchesSensitiveRootPath(v, rawAbs, canon) {
				return true
			}
		}
	} else {
		for _, sysDir := range []string{"/etc", "/usr", "/bin", "/sbin", "/boot", "/dev", "/proc", "/sys"} {
			if harnesses.MatchesSensitiveRootPath(sysDir, rawAbs, canon) {
				return true
			}
		}
	}
	return false
}

func appendUniqueReason(list []string, item string) []string {
	for _, existing := range list {
		if existing == item {
			return list
		}
	}
	return append(list, item)
}
