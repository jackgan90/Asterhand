package workers

import (
	"os"
	"runtime"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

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

type cmdCWDTracker struct {
	canonWS        string
	isPWSH         bool
	curDirs        []string
	pushStack      [][]string
	subshellStack  []subshellCWDState
	lastCDPreDirs  []string
	lastWasCD      bool
	stmtStart      bool
	expectCDTarget bool
	isPushd        bool
	trackingLost   bool
	out            []trackedCommandCandidate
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

func resolveCommandBaseDir(canonWS, workdir, nodeHome string) (string, string) {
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
		if !isHardRedlineTarget(canonWD, rawWD, nodeHome, canonWS) {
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
	if rest, ok := stripHomePrefixWithLower(val, asciiLowerString(val)); ok {
		return strings.ContainsAny(rest, "$%`*")
	}
	return strings.ContainsAny(val, "$%`*")
}

func (tr *cmdCWDTracker) handleSeparator(val string) {
	if tr.expectCDTarget {
		tr.trackingLost = true
		tr.expectCDTarget = false
		tr.isPushd = false
		tr.lastWasCD = false
	}
	switch val {
	case "(":
		tr.subshellStack = append(tr.subshellStack, subshellCWDState{
			curDirs:      append([]string(nil), tr.curDirs...),
			trackingLost: tr.trackingLost,
			pushStack:    copyStringMatrix(tr.pushStack),
		})
		tr.lastWasCD = false
	case ")":
		if n := len(tr.subshellStack); n > 0 {
			st := tr.subshellStack[n-1]
			tr.subshellStack = tr.subshellStack[:n-1]
			if tr.isPWSH || (st.hadCD && runtime.GOOS == "windows" && !st.hasCond) {
				if !tr.isPWSH {
					tr.curDirs = uniqueNonEmptyDirs(append(tr.curDirs, st.curDirs...))
					tr.trackingLost = tr.trackingLost || st.trackingLost
				}
			} else {
				tr.curDirs = st.curDirs
				tr.trackingLost = st.trackingLost
				tr.pushStack = st.pushStack
			}
		}
		tr.lastWasCD = false
	default:
		if len(tr.subshellStack) > 0 && (val == "&&" || val == "||") {
			tr.subshellStack[len(tr.subshellStack)-1].hasCond = true
		}
		if tr.lastWasCD {
			tr.reconcileAfterCD(val)
			tr.lastWasCD = false
		}
	}
	tr.stmtStart = val != ")"
}

func (tr *cmdCWDTracker) reconcileAfterCD(sep string) {
	switch sep {
	case "||":
		tr.curDirs = append([]string(nil), tr.lastCDPreDirs...)
	case "&&":
		// "&&" continues only when cd succeeded.
	default:
		allExist := len(tr.curDirs) > 0
		for _, d := range tr.curDirs {
			if info, err := os.Stat(d); err != nil || !info.IsDir() {
				allExist = false
				break
			}
		}
		if !allExist {
			tr.curDirs = uniqueNonEmptyDirs(append(tr.curDirs, tr.lastCDPreDirs...))
		}
	}
}

func (tr *cmdCWDTracker) handleCDTarget(rawTok, low string) {
	if low == "/d" || (strings.HasPrefix(low, "-") && !strings.Contains(low, "=")) {
		return
	}
	tr.expectCDTarget = false
	pushMode := tr.isPushd
	tr.isPushd = false
	val := extractArgPathCandidate(rawTok)
	if val == "" {
		tr.trackingLost = true
		tr.lastWasCD = false
		return
	}
	if looksLikePathStart(val) {
		tr.out = append(tr.out, trackedCommandCandidate{raw: val, base: tr.canonWS})
	} else if !tr.trackingLost {
		for _, d := range tr.curDirs {
			tr.out = append(tr.out, trackedCommandCandidate{raw: val, base: d})
		}
	}
	if tr.trackingLost || isDynamicShellTarget(val) {
		tr.trackingLost = true
		tr.lastWasCD = false
		return
	}
	tr.lastCDPreDirs = append([]string(nil), tr.curDirs...)
	tr.lastWasCD = true
	if pushMode {
		tr.pushStack = append(tr.pushStack, append([]string(nil), tr.curDirs...))
	}
	if len(tr.subshellStack) > 0 {
		tr.subshellStack[len(tr.subshellStack)-1].hadCD = true
	}
	var nextDirs []string
	for _, d := range tr.curDirs {
		if nextDir, _ := expandCandidatePathWithRaw(val, d); nextDir != "" {
			nextDirs = append(nextDirs, nextDir)
		}
	}
	nextDirs = uniqueNonEmptyDirs(nextDirs)
	if len(nextDirs) == 0 {
		tr.trackingLost = true
		tr.lastWasCD = false
	} else {
		tr.curDirs = nextDirs
	}
}

func (tr *cmdCWDTracker) handleStatementHead(low string) bool {
	tr.stmtStart = false
	tr.lastWasCD = false
	switch low {
	case "cd", "chdir", "set-location", "sl":
		tr.expectCDTarget = true
		tr.isPushd = false
		return true
	case "pushd":
		tr.expectCDTarget = true
		tr.isPushd = true
		return true
	case "popd":
		if !tr.trackingLost && len(tr.pushStack) > 0 {
			tr.curDirs = tr.pushStack[len(tr.pushStack)-1]
			tr.pushStack = tr.pushStack[:len(tr.pushStack)-1]
		} else {
			tr.trackingLost = true
		}
		return true
	default:
		return false
	}
}

func (tr *cmdCWDTracker) recordArgPath(rawTok string) {
	val := extractArgPathCandidate(rawTok)
	if val == "" {
		return
	}
	if looksLikePathStart(val) {
		tr.out = append(tr.out, trackedCommandCandidate{raw: val, base: tr.canonWS})
		return
	}
	if !tr.trackingLost && (hasDotDotSegment(val) || looksLikeRelativeNavPath(val) || strings.ContainsAny(val, `/\:`)) {
		for _, d := range tr.curDirs {
			tr.out = append(tr.out, trackedCommandCandidate{raw: val, base: d})
		}
	}
}

func extractTrackedCommandPaths(cmd, baseDir, canonWS string) []trackedCommandCandidate {
	tr := cmdCWDTracker{
		canonWS:   canonWS,
		isPWSH:    looksLikePowerShellCommand(cmd),
		curDirs:   uniqueNonEmptyDirs([]string{firstNonEmptyStr(baseDir, canonWS)}),
		stmtStart: true,
	}
	for _, tok := range splitTrackedCommandTokens(cmd) {
		if tok.sep {
			tr.handleSeparator(tok.val)
			continue
		}
		low := asciiLowerString(strings.TrimSpace(tok.val))
		if low == "" {
			continue
		}
		if tr.expectCDTarget {
			tr.handleCDTarget(tok.val, low)
			continue
		}
		if tr.stmtStart && tr.handleStatementHead(low) {
			continue
		}
		tr.lastWasCD = false
		tr.recordArgPath(tok.val)
	}
	return tr.out
}
