package workers

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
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
			return "", "", automation.Fail("invalid_parameters", "read_only workers do not allow escalation approvals")
		default:
			return "", "", automation.Fail("invalid_parameters", "approval_mode must be auto, ask_human, or strict_deny")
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
		return "", "", automation.Fail("invalid_parameters", "approval_mode must be auto, ask_human, or strict_deny")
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
			return "", automation.Fail("invalid_parameters", "memory_mode must be default or disabled")
		}
		return MemoryModeDefault, nil
	case MemoryModeDefault:
		return MemoryModeDefault, nil
	case MemoryModeDisabled:
		return MemoryModeDisabled, nil
	default:
		return "", automation.Fail("invalid_parameters", "memory_mode must be default or disabled")
	}
}

var (
	reDestructiveOS = regexp.MustCompile(`(?i)\b(format(\.com|\.exe)?\s+[a-z]:|diskpart\b|bcdedit\b|shutdown(\.exe)?\b|restart-computer\b|stop-computer\b|reg(\.exe)?\s+(delete|add)\s+[^\n]*(hklm|hkey_local_machine)|sc(\.exe)?\s+(delete|config|stop)\b|net(\.exe)?\s+(user|localgroup)\b|takeown(\.exe)?\b|mkfs(\.[a-z0-9]+)?\b|dd\s+if=)`)
	reRootOrHomeDel = regexp.MustCompile(`(?i)(rm\s+-[a-z]*r[a-z]*f|rm\s+-[a-z]*f[a-z]*r|remove-item\b[^\n]*-recurse|rd\s+/s|rmdir\s+/s|del\s+/s)[^\n]*([a-z]:[\\/]\s*$|[a-z]:[\\/](windows|program files|users|programdata)|\s+/\s*$|\s+~([\\/]|\s|$)|\$env:userprofile|%userprofile%)`)
	reWinPathToken  = regexp.MustCompile(`(?i)[a-z]:[\\/][^\s"'` + "`" + `|;&><()]+`)
	reHomeToken     = regexp.MustCompile(`(?i)(~|\$env:userprofile|%userprofile%|\$home)[\\/][^\s"'` + "`" + `|;&><()]+`)
	reUnixSysToken  = regexp.MustCompile(`(?i)(^|\s)(/(etc|usr|bin|sbin|var|boot|dev|proc|sys)(/[^\s"'|;&><()]*)?)`)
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

	relBase, wdErrPath := resolveCommandBaseDir(canonWS, req.Workdir)
	var pathCands []string
	pathCands = append(pathCands, req.Paths...)
	if wdErrPath != "" {
		pathCands = append(pathCands, wdErrPath)
	}
	pathCands = append(pathCands, extractCommandPaths(cmd)...)

	var trackedCands []trackedCommandCandidate
	if cmd != "" {
		trackedCands = extractTrackedCommandPaths(cmd, relBase, canonWS, false)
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
		raw = strings.TrimSpace(strings.Trim(raw, `"'`+"`"))
		if raw == "" {
			return
		}
		resolved, rawAbs := expandCandidatePathWithRaw(raw, base)
		evalResolved(resolved, rawAbs)
	}

	for _, raw := range pathCands {
		evalCandidate(raw, canonWS)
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

func asciiLowerString(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func hasSensitiveCredentialRef(cmd, canonWS string) bool {
	slashCmd := strings.ReplaceAll(cmd, `\`, `/`)
	lower := asciiLowerString(slashCmd)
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
	harnessDirMarkers := []string{"/.gemini/", "/.codex/", "/.claude/", "/.dsh/"}
	for _, m := range harnessDirMarkers {
		if markerRefsOutsideAllowedWorkspace(slashCmd, lower, m, wsNorm) {
			return true
		}
		trimmed := strings.TrimRight(m, "/")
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
			for _, rel := range []string{".gemini", ".codex", ".claude", ".dsh"} {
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
	for _, seg := range strings.Split(expanded, "/") {
		if seg == ".." {
			return false
		}
	}
	norm := strings.TrimRight(expanded, "/")
	if runtime.GOOS == "windows" {
		norm = strings.ToLower(norm)
	}
	return norm == wsNorm || strings.HasPrefix(norm, wsNorm+"/")
}

func isPolicyTokenDelim(s string, i int) bool {
	b := s[i]
	switch b {
	case ' ', '\t', '\r', '\n', '"', '\'', '`', ';', '|', '=', '(', ')':
		return true
	case '&':
		// Treat "&&" or standalone whitespace-delimited "&" as shell operators,
		// while preserving single "&" inside folder names such as "R&D".
		prevSpace := i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == '&'
		nextSpace := i+1 >= len(s) || s[i+1] == ' ' || s[i+1] == '\t' || s[i+1] == '&'
		return prevSpace || nextSpace
	default:
		return false
	}
}

func isShellStmtSeparatorAt(s string, i int) bool {
	b := s[i]
	switch b {
	case '\r', '\n', ';', '|':
		return true
	case '&':
		prevOp := i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == '&'
		nextOp := i+1 >= len(s) || s[i+1] == ' ' || s[i+1] == '\t' || s[i+1] == '&'
		return prevOp || nextOp
	default:
		return false
	}
}

func extractSlashPathSpanAt(slashCmd, lower string, absPos int) string {
	// Determine whether absPos sits inside a single- or double-quoted segment
	// within the current line/statement so earlier closed quotes are never paired.
	var quote byte
	qStart := -1
	stmtStart := 0
	for i := 0; i < absPos && i < len(lower); i++ {
		ch := lower[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				qStart = -1
			}
			continue
		}
		if isShellStmtSeparatorAt(lower, i) {
			stmtStart = i + 1
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			qStart = i + 1
		}
	}
	var span string
	if quote != 0 && qStart >= 0 {
		qEnd := absPos
		for qEnd < len(lower) && lower[qEnd] != quote && lower[qEnd] != '\r' && lower[qEnd] != '\n' {
			qEnd++
		}
		span = slashCmd[qStart:qEnd]
	} else {
		uStart := absPos
		for uStart > stmtStart && !isPolicyTokenDelim(lower, uStart-1) {
			uStart--
		}
		uEnd := absPos
		for uEnd < len(lower) && !isPolicyTokenDelim(lower, uEnd) {
			uEnd++
		}
		span = slashCmd[uStart:uEnd]
	}
	lSpan := asciiLowerString(span)
	if strings.HasPrefix(lSpan, "file:///") {
		span = span[len("file:///"):]
	} else if strings.HasPrefix(lSpan, "file://") {
		span = span[len("file://"):]
	}
	return span
}

func expandSlashHomePrefix(span string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return span
	}
	if cu, err := harnesses.CanonicalPath(home); err == nil && cu != "" {
		home = cu
	}
	homeSlash := strings.TrimRight(strings.ReplaceAll(home, `\`, `/`), "/")
	lSpan := asciiLowerString(span)
	for _, prefix := range []string{"~/", "$env:userprofile/", "%userprofile%/", "$home/"} {
		if strings.HasPrefix(lSpan, prefix) {
			return homeSlash + "/" + span[len(prefix):]
		}
	}
	return span
}

func looksLikePathStart(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if lower == "" {
		return false
	}
	if len(lower) >= 3 && lower[0] >= 'a' && lower[0] <= 'z' && lower[1] == ':' && (lower[2] == '\\' || lower[2] == '/') {
		return true
	}
	for _, p := range []string{"~/", `~\`, "%userprofile%/", `%userprofile%\`, "$env:userprofile/", `$env:userprofile\`, "$home/", `$home\`, "/"} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

func hasDotDotSegment(s string) bool {
	norm := strings.ReplaceAll(strings.TrimSpace(s), `\`, `/`)
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func looksLikeRelativeNavPath(s string) bool {
	trimmed := strings.TrimSpace(s)
	return strings.HasPrefix(trimmed, "./") || strings.HasPrefix(trimmed, `.\`) || strings.HasPrefix(trimmed, "~")
}

func extractArgPathCandidate(tok string) string {
	clean := strings.TrimSpace(strings.Trim(tok, `"'`+"`"))
	if clean == "" {
		return ""
	}
	if strings.HasPrefix(clean, "-") {
		if eq := strings.IndexByte(clean, '='); eq > 1 && eq+1 < len(clean) {
			return strings.TrimSpace(strings.Trim(clean[eq+1:], `"'`+"`"))
		}
		return ""
	}
	return clean
}

type trackedCommandCandidate struct {
	raw  string
	base string
}

type trackedCmdToken struct {
	val string
	sep bool
}

type subshellCWDState struct {
	curDirs      []string
	trackingLost bool
	pushStack    [][]string
	hadCD        bool
	hasCond      bool
}

func uniqueNonEmptyDirs(dirs []string) []string {
	var out []string
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		dup := false
		for _, ex := range out {
			if harnesses.SamePath(ex, d) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, d)
			if len(out) >= 4 {
				break
			}
		}
	}
	return out
}

func copyStringMatrix(m [][]string) [][]string {
	out := make([][]string, len(m))
	for i := range m {
		out[i] = append([]string(nil), m[i]...)
	}
	return out
}

func looksLikePowerShellCommand(cmd string) bool {
	low := asciiLowerString(cmd)
	for _, marker := range []string{"set-location", "push-location", "pop-location", "get-content", "set-content", "add-content", "get-childitem", "select-string", "remove-item", "-literalpath", "-erroraction", "$env:"} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func resolveCommandBaseDir(canonWS, workdir string) (string, string) {
	relBase := canonWS
	wd := strings.TrimSpace(workdir)
	if wd == "" {
		return relBase, ""
	}
	canonWD, rawWD := expandCandidatePathWithRaw(wd, canonWS)
	if canonWD == "" {
		return relBase, ""
	}
	if canonWS == "" || harnesses.WithinRoot(canonWS, canonWD) {
		if !isHardRedlineTarget(canonWD, rawWD, "", canonWS) {
			return canonWD, ""
		}
	}
	return relBase, wd
}

func splitTrackedCommandTokens(cmd string) []trackedCmdToken {
	var out []trackedCmdToken
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, trackedCmdToken{val: cur.String()})
			cur.Reset()
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		switch c {
		case ' ', '\t':
			flush()
		case '\r', '\n', ';':
			flush()
			out = append(out, trackedCmdToken{val: ";", sep: true})
		case '|', '&':
			flush()
			sepVal := string(c)
			if i+1 < len(cmd) && cmd[i+1] == c {
				sepVal = string([]byte{c, c})
				i++
			}
			out = append(out, trackedCmdToken{val: sepVal, sep: true})
		case '(', ')':
			flush()
			out = append(out, trackedCmdToken{val: string(c), sep: true})
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

func isDynamicShellTarget(val string) bool {
	if val == "" || val == "-" {
		return true
	}
	low := asciiLowerString(val)
	for _, pfx := range []string{"$env:userprofile\\", "$env:userprofile/", "%userprofile%\\", "%userprofile%/", "$home\\", "$home/"} {
		if strings.HasPrefix(low, pfx) {
			rest := val[len(pfx):]
			return strings.ContainsAny(rest, "$%`*")
		}
	}
	return strings.ContainsAny(val, "$%`*")
}

func extractTrackedCommandPaths(cmd, baseDir, canonWS string, includePlainRelativePaths bool) []trackedCommandCandidate {
	var out []trackedCommandCandidate
	curDirs := uniqueNonEmptyDirs([]string{firstNonEmptyStr(baseDir, canonWS)})
	isPWSH := looksLikePowerShellCommand(cmd)
	var pushStack [][]string
	var subshellStack []subshellCWDState
	var lastCDPreDirs []string
	lastWasCD := false
	stmtStart := true
	expectCDTarget := false
	isPushd := false
	trackingLost := false

	for _, tok := range splitTrackedCommandTokens(cmd) {
		if tok.sep {
			if expectCDTarget {
				trackingLost = true
				expectCDTarget = false
				isPushd = false
				lastWasCD = false
			}
			switch tok.val {
			case "(":
				subshellStack = append(subshellStack, subshellCWDState{
					curDirs:      append([]string(nil), curDirs...),
					trackingLost: trackingLost,
					pushStack:    copyStringMatrix(pushStack),
				})
				lastWasCD = false
			case ")":
				if n := len(subshellStack); n > 0 {
					st := subshellStack[n-1]
					subshellStack = subshellStack[:n-1]
					if isPWSH || (st.hadCD && runtime.GOOS == "windows" && !st.hasCond) {
						if !isPWSH {
							curDirs = uniqueNonEmptyDirs(append(curDirs, st.curDirs...))
							trackingLost = trackingLost || st.trackingLost
						}
					} else {
						curDirs = st.curDirs
						trackingLost = st.trackingLost
						pushStack = st.pushStack
					}
				}
				lastWasCD = false
			default:
				if len(subshellStack) > 0 && (tok.val == "&&" || tok.val == "||") {
					subshellStack[len(subshellStack)-1].hasCond = true
				}
				if lastWasCD {
					switch tok.val {
					case "||":
						curDirs = append([]string(nil), lastCDPreDirs...)
					case "&&":
						// "&&" continues only when cd succeeded.
					default:
						allExist := len(curDirs) > 0
						for _, d := range curDirs {
							if info, err := os.Stat(d); err != nil || !info.IsDir() {
								allExist = false
								break
							}
						}
						if !allExist {
							curDirs = uniqueNonEmptyDirs(append(curDirs, lastCDPreDirs...))
						}
					}
					lastWasCD = false
				}
			}
			stmtStart = tok.val != ")"
			continue
		}

		low := asciiLowerString(strings.TrimSpace(tok.val))
		if low == "" {
			continue
		}
		if expectCDTarget {
			if low == "/d" || (strings.HasPrefix(low, "-") && !strings.Contains(low, "=")) {
				continue
			}
			expectCDTarget = false
			pushMode := isPushd
			isPushd = false
			val := extractArgPathCandidate(tok.val)
			if val == "" {
				trackingLost = true
				lastWasCD = false
				continue
			}
			if looksLikePathStart(val) {
				out = append(out, trackedCommandCandidate{raw: val, base: canonWS})
			} else if !trackingLost {
				for _, d := range curDirs {
					out = append(out, trackedCommandCandidate{raw: val, base: d})
				}
			}
			if trackingLost || isDynamicShellTarget(val) {
				trackingLost = true
				lastWasCD = false
				continue
			}
			lastCDPreDirs = append([]string(nil), curDirs...)
			lastWasCD = true
			if pushMode {
				pushStack = append(pushStack, append([]string(nil), curDirs...))
			}
			if len(subshellStack) > 0 {
				subshellStack[len(subshellStack)-1].hadCD = true
			}
			var nextDirs []string
			for _, d := range curDirs {
				if nextDir, _ := expandCandidatePathWithRaw(val, d); nextDir != "" {
					nextDirs = append(nextDirs, nextDir)
				}
			}
			nextDirs = uniqueNonEmptyDirs(nextDirs)
			if len(nextDirs) == 0 {
				trackingLost = true
				lastWasCD = false
			} else {
				curDirs = nextDirs
			}
			continue
		}

		if stmtStart {
			stmtStart = false
			lastWasCD = false
			switch low {
			case "cd", "chdir", "set-location", "sl":
				expectCDTarget = true
				isPushd = false
				continue
			case "pushd":
				expectCDTarget = true
				isPushd = true
				continue
			case "popd":
				if !trackingLost && len(pushStack) > 0 {
					curDirs = pushStack[len(pushStack)-1]
					pushStack = pushStack[:len(pushStack)-1]
				} else {
					trackingLost = true
				}
				continue
			}
		}
		lastWasCD = false

		val := extractArgPathCandidate(tok.val)
		if val == "" {
			continue
		}
		if looksLikePathStart(val) {
			out = append(out, trackedCommandCandidate{raw: val, base: canonWS})
			continue
		}
		if !trackingLost && (hasDotDotSegment(val) || looksLikeRelativeNavPath(val) || (includePlainRelativePaths && strings.ContainsAny(val, `/\:`))) {
			for _, d := range curDirs {
				out = append(out, trackedCommandCandidate{raw: val, base: d})
			}
		}
	}
	return out
}

func isShellExecutableName(tok string) bool {
	base := asciiLowerString(filepath.Base(strings.TrimSpace(tok)))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "pwsh", "powershell", "cmd", "sh", "bash", "zsh", "dash", "ksh", "fish":
		return true
	}
	return false
}

func isShellCommandScriptFlag(stmtCmd, tok string) bool {
	if !isShellExecutableName(stmtCmd) {
		return false
	}
	raw := strings.TrimSuffix(strings.TrimSpace(tok), "=")
	low := asciiLowerString(raw)
	switch low {
	case "-c", "/c", "/k", "-lc", "-ic", "-xc", "-e", "--eval", "--command", "-encodedcommand", "-enc":
		return true
	}
	return len(low) >= 3 && strings.HasPrefix("-command", low)
}

func hasDriveRootAfterSpace(lower string) bool {
	for i := 0; i+3 < len(lower); i++ {
		if lower[i] == ' ' && lower[i+1] >= 'a' && lower[i+1] <= 'z' && lower[i+2] == ':' && (lower[i+3] == '\\' || lower[i+3] == '/') {
			return true
		}
	}
	return false
}

func looksLikeSingleQuotedPath(seg string) bool {
	if seg == "" || !looksLikePathStart(seg) {
		return false
	}
	if strings.ContainsAny(seg, ";|\r\n\"'`") || strings.Contains(seg, "&&") {
		return false
	}
	if idx := strings.Index(seg, " & "); idx >= 0 {
		after := asciiLowerString(seg[idx+3:])
		if strings.Contains(after, " ~/") || strings.Contains(after, ` ~\`) ||
			strings.Contains(after, " $env:") || strings.Contains(after, " $home") ||
			strings.Contains(after, " %userprofile%") ||
			hasDriveRootAfterSpace(after) {
			return false
		}
	}
	// If the quoted string contains spaces followed by CLI options or executable
	// boundaries (e.g. "C:\Program Files\PowerShell\7\pwsh.exe -Command ..."),
	// treat it as an embedded command unless the whole string exists on disk.
	low := asciiLowerString(seg)
	if strings.Contains(seg, " -") || strings.Contains(seg, " /") ||
		strings.Contains(low, ".exe ") ||
		strings.Contains(low, ".cmd ") ||
		strings.Contains(low, ".bat ") ||
		strings.Contains(low, ".ps1 ") {
		if _, err := os.Lstat(seg); err != nil {
			return false
		}
	}
	return true
}

func extractCommandPaths(cmd string) []string {
	if cmd == "" {
		return nil
	}
	var out []string
	var restBuilder strings.Builder
	var curTok strings.Builder
	stmtCmd := ""
	prevTok := ""
	var quote byte
	qStart := -1
	scriptQuoted := false
	flushUnquotedTok := func() {
		if curTok.Len() > 0 {
			tok := curTok.String()
			if stmtCmd == "" {
				stmtCmd = tok
			}
			prevTok = tok
			curTok.Reset()
		}
	}
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if quote != 0 {
			if ch == quote {
				seg := cmd[qStart:i]
				if stmtCmd == "" && curTok.Len() == 0 && prevTok == "" {
					stmtCmd = seg
				}
				if !scriptQuoted && looksLikeSingleQuotedPath(seg) {
					out = append(out, seg)
				} else {
					// Preserve non-path / embedded command quoted strings so regex
					// scanning continues to inspect all inner paths.
					restBuilder.WriteByte(' ')
					restBuilder.WriteString(seg)
					restBuilder.WriteByte(' ')
				}
				quote = 0
				qStart = -1
				scriptQuoted = false
				restBuilder.WriteByte(' ')
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			flushUnquotedTok()
			scriptQuoted = isShellCommandScriptFlag(stmtCmd, prevTok)
			quote = ch
			qStart = i + 1
			restBuilder.WriteByte(' ')
			continue
		}
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == ';' || ch == '&' || ch == '|' || ch == '(' || ch == ')' {
			flushUnquotedTok()
			if ch != ' ' && ch != '\t' {
				prevTok = ""
				stmtCmd = ""
			}
		} else {
			curTok.WriteByte(ch)
		}
		restBuilder.WriteByte(ch)
	}
	if quote != 0 && qStart >= 0 && qStart < len(cmd) {
		restBuilder.WriteString(cmd[qStart:])
	}
	rest := restBuilder.String()
	out = append(out, reWinPathToken.FindAllString(rest, -1)...)
	out = append(out, reHomeToken.FindAllString(rest, -1)...)
	for _, m := range reUnixSysToken.FindAllStringSubmatch(rest, -1) {
		if len(m) >= 3 && m[2] != "" {
			out = append(out, m[2])
		}
	}
	return out
}

func expandCandidatePathWithRaw(raw, workspaceRoot string) (string, string) {
	lower := strings.ToLower(raw)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		switch {
		case strings.HasPrefix(lower, "~/") || strings.HasPrefix(lower, `~\`):
			raw = filepath.Join(home, raw[2:])
		case strings.HasPrefix(lower, "$env:userprofile\\") || strings.HasPrefix(lower, "$env:userprofile/"):
			raw = filepath.Join(home, raw[len("$env:userprofile/"):])
		case strings.HasPrefix(lower, "%userprofile%\\") || strings.HasPrefix(lower, "%userprofile%/"):
			raw = filepath.Join(home, raw[len("%userprofile%/"):])
		case strings.HasPrefix(lower, "$home\\") || strings.HasPrefix(lower, "$home/"):
			raw = filepath.Join(home, raw[len("$home/"):])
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
	if filepath.Dir(canon) == canon || harnesses.MatchesSensitiveRootPath(nodeHome, rawAbs, canon) {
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
		for _, rel := range []string{".ssh", ".aws", ".gnupg", ".kube", ".azure", filepath.Join(".config", "gcloud"), ".claude.json"} {
			if (rawUser != "" && harnesses.MatchesSensitiveRootPath(filepath.Join(rawUser, rel), rawAbs, canon)) ||
				(cu != "" && harnesses.MatchesSensitiveRootPath(filepath.Join(cu, rel), rawAbs, canon)) {
				return true
			}
		}
		for _, rel := range []string{".gemini", ".codex", ".claude", ".dsh"} {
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
			if (hitCanon || hitRaw) && !(canonWS != "" && harnesses.WithinRoot(canonWS, canon) && harnesses.IsAllowedHarnessWorktreePath(canonWS) && (!hitRaw || harnesses.WithinRoot(canonWS, rawAbs))) {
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
