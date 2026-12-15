package workers

import (
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func pathsTouchHardRedline(paths []string, workspaceRoot, nodeHome string) bool {
	return pathsTouchHardRedlineInDir(paths, workspaceRoot, "", nodeHome)
}

func pathsTouchHardRedlineInDir(paths []string, workspaceRoot, workdir, nodeHome string) bool {
	canonWS, _ := harnesses.CanonicalPath(workspaceRoot)
	relBase, wdErrPath := resolveCommandBaseDir(canonWS, workdir, nodeHome)
	if wdErrPath != "" {
		resolved, rawAbs := expandCandidatePathWithRaw(wdErrPath, canonWS)
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			return true
		}
	}
	for _, p := range paths {
		clean := strings.TrimSpace(strings.Trim(p, `"'`+"`"))
		if clean == "" {
			continue
		}
		if canonWS == "" && (clean == "." || clean == "./" || clean == `.\`) {
			continue
		}
		resolved, rawAbs := expandCandidatePathWithRaw(clean, relBase)
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			return true
		}
	}
	return false
}

func commandTouchesHardRedline(cmd, workspaceRoot, nodeHome string) bool {
	return commandTouchesHardRedlineInDir(cmd, workspaceRoot, "", nodeHome)
}

func commandTouchesHardRedlineInDir(cmd, workspaceRoot, workdir, nodeHome string) bool {
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	canonWS, _ := harnesses.CanonicalPath(workspaceRoot)
	if hasSensitiveCredentialRef(cmd, canonWS) {
		return true
	}
	relBase, wdErrPath := resolveCommandBaseDir(canonWS, workdir, nodeHome)
	if wdErrPath != "" {
		resolved, rawAbs := expandCandidatePathWithRaw(wdErrPath, canonWS)
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			return true
		}
	}
	for _, raw := range extractCommandPaths(cmd) {
		clean := strings.TrimSpace(strings.Trim(raw, `"'`+"`"))
		if clean == "" {
			continue
		}
		resolved, rawAbs := expandCandidatePathWithRaw(clean, canonWS)
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			return true
		}
	}
	for _, item := range extractTrackedCommandPaths(cmd, relBase, canonWS) {
		resolved, rawAbs := expandCandidatePathWithRaw(item.raw, item.base)
		if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
			return true
		}
	}
	for _, tok := range splitAgyCommandArgs(cmd) {
		clean := strings.TrimSpace(strings.Trim(tok, `"'`+"`"))
		if clean == "" || strings.HasPrefix(clean, "-") {
			continue
		}
		if clean == "." || clean == "./" || clean == `.\` {
			if canonWS == "" {
				continue
			}
			if isHardRedlineTarget(canonWS, "", nodeHome, canonWS) {
				return true
			}
			continue
		}
	}
	return false
}

// splitAgyCommandArgs splits a command string into tokens while preserving
// quoted paths containing spaces (single or double quotes).
func splitAgyCommandArgs(cmd string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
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
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			flush()
			continue
		}
		cur.WriteByte(c)
	}
	flush()
	return out
}

// isClaudeAlignedReadOnlyGitCommand matches Claude Code's ask_human auto-allow
// set: Bash(git status*), Bash(git diff*), Bash(git log*) without shell chaining
// or file-writing flags such as --output.
func isClaudeAlignedReadOnlyGitCommand(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || strings.ContainsAny(cmd, "|&;><$`\r\n") {
		return false
	}
	fields := splitAgyCommandArgs(cmd)
	if len(fields) < 2 || !strings.EqualFold(fields[0], "git") {
		return false
	}
	sub := strings.ToLower(fields[1])
	if sub != "status" && sub != "diff" && sub != "log" {
		return false
	}
	return !hasGitWriteFlag(fields[2:])
}

func hasGitWriteFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		la := strings.ToLower(a)
		if la == "--output" || strings.HasPrefix(la, "--output=") {
			return true
		}
	}
	return false
}

// isSafeReadOnlyAgyCommand permits common inspection commands (git read-only,
// rg, Select-String, Get-ChildItem, ls, dir, Get-Content, findstr, etc.) in
// read_only workers while blocking redirections, chaining, subshells, and writes.
func isSafeReadOnlyAgyCommand(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || strings.ContainsAny(cmd, ";><`\r\n") || strings.Contains(cmd, "&&") || strings.Contains(cmd, "||") || strings.Contains(cmd, "$(") {
		return false
	}
	segments := strings.Split(cmd, "|")
	for i, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			return false
		}
		fields := splitAgyCommandArgs(seg)
		if len(fields) == 0 {
			return false
		}
		head := strings.ToLower(strings.TrimSuffix(fields[0], ".exe"))
		if i > 0 && isSafeReadOnlyPipeFilter(head) {
			continue
		}
		if !isSafeReadOnlySegment(head, fields[1:]) {
			return false
		}
	}
	return true
}

func isSafeReadOnlyPipeFilter(head string) bool {
	switch head {
	case "select-object", "select", "sort-object", "sort", "where-object", "where", "?",
		"measure-object", "measure", "format-table", "ft", "format-list", "fl",
		"findstr", "rg", "grep", "select-string", "sls", "head", "tail", "wc", "uniq":
		return true
	}
	return false
}

func isSafeReadOnlySegment(head string, args []string) bool {
	switch head {
	case "rg", "grep", "select-string", "sls", "findstr", "get-childitem", "gci", "dir", "ls",
		"get-content", "gc", "cat", "type", "head", "tail", "wc", "tree", "pwd", "get-location", "which", "where.exe", "where":
		return true
	case "git":
		return isSafeReadOnlyGitArgs(args)
	case "go":
		if len(args) == 0 {
			return false
		}
		switch strings.ToLower(args[0]) {
		case "list", "version", "doc":
			return true
		case "env":
			for _, a := range args[1:] {
				la := strings.ToLower(a)
				if la == "-w" || la == "-u" || strings.HasPrefix(la, "-w=") || strings.HasPrefix(la, "-u=") {
					return false
				}
			}
			return true
		}
		return false
	case "node", "python", "python3":
		return len(args) == 1 && (args[0] == "-v" || args[0] == "--version")
	default:
		return false
	}
}

func isSafeReadOnlyGitArgs(args []string) bool {
	// Skip harmless global read flags like --no-pager.
	i := 0
	for i < len(args) {
		a := strings.ToLower(args[i])
		if a == "--no-pager" {
			i++
			continue
		}
		if a == "-c" || a == "--git-dir" || a == "--work-tree" || strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree=") {
			return false
		}
		break
	}
	if i >= len(args) {
		return false
	}
	sub := strings.ToLower(args[i])
	rest := args[i+1:]
	switch sub {
	case "diff", "log", "show":
		return !hasGitWriteFlag(rest)
	case "status", "rev-parse", "ls-files", "grep", "describe", "blame", "shortlog":
		return true
	case "branch", "tag":
		return isSafeReadOnlyGitBranchOrTag(sub, rest)
	default:
		return false
	}
}

func isSafeReadOnlyGitBranchOrTag(sub string, rest []string) bool {
	if len(rest) == 0 {
		return true
	}
	listMode, expectRequired, allowOptional := false, false, false
	for _, raw := range rest {
		if expectRequired {
			expectRequired = false
			continue
		}
		la := strings.ToLower(raw)
		if !strings.HasPrefix(la, "-") {
			if allowOptional {
				allowOptional = false
				continue
			}
			if !listMode {
				return false
			}
			continue
		}
		allowOptional = false
		switch la {
		case "-l", "--list":
			listMode = true
		case "--contains", "--no-contains", "--merged", "--no-merged", "--points-at":
			allowOptional = true
		case "--sort", "--format":
			expectRequired = true
		case "-i", "--ignore-case", "--color", "--no-color", "--column", "--no-column":
		default:
			if !isSafeReadOnlyGitListFlag(sub, la) {
				return false
			}
		}
	}
	return !expectRequired
}

func isSafeReadOnlyGitListFlag(sub, la string) bool {
	if sub == "branch" {
		switch la {
		case "-a", "--all", "-r", "--remotes", "-v", "-vv", "--verbose", "--show-current", "--abbrev", "--no-abbrev":
			return true
		}
	} else if la == "-n" || strings.HasPrefix(la, "-n") {
		return true
	}
	for _, pfx := range []string{"--contains=", "--no-contains=", "--merged=", "--no-merged=", "--points-at=", "--sort=", "--format=", "--color=", "--abbrev="} {
		if strings.HasPrefix(la, pfx) {
			return true
		}
	}
	return false
}
