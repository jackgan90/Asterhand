package workers

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

var (
	reWinPathToken = regexp.MustCompile(`(?i)[a-z]:[\\/][^\s"'` + "`" + `|;&><()]+`)
	reHomeToken    = regexp.MustCompile(`(?i)(~|\$env:userprofile|%userprofile%|\$home)[\\/][^\s"'` + "`" + `|;&><()]+`)
	reUnixSysToken = regexp.MustCompile(`(?i)(^|\s)(/(etc|usr|bin|sbin|var|boot|dev|proc|sys)(/[^\s"'|;&><()]*)?)`)
)

var homePrefixTokens = []string{"~", "$env:userprofile", "%userprofile%", "$home"}

func asciiLowerString(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func stripHomePrefixWithLower(s, low string) (string, bool) {
	for _, p := range homePrefixTokens {
		if len(low) > len(p) && strings.HasPrefix(low, p) && (low[len(p)] == '/' || low[len(p)] == '\\') {
			return s[len(p)+1:], true
		}
	}
	return "", false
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
	rest, ok := stripHomePrefixWithLower(span, asciiLowerString(span))
	if !ok {
		return span
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return span
	}
	if cu, err := harnesses.CanonicalPath(home); err == nil && cu != "" {
		home = cu
	}
	homeSlash := strings.TrimRight(strings.ReplaceAll(home, `\`, `/`), "/")
	return homeSlash + "/" + rest
}

func looksLikePathStart(s string) bool {
	trimmed := strings.TrimSpace(s)
	lower := strings.ToLower(trimmed)
	if lower == "" {
		return false
	}
	if len(lower) >= 3 && lower[0] >= 'a' && lower[0] <= 'z' && lower[1] == ':' && (lower[2] == '\\' || lower[2] == '/') {
		return true
	}
	if _, ok := stripHomePrefixWithLower(trimmed, lower); ok {
		return true
	}
	return strings.HasPrefix(lower, "/")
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
