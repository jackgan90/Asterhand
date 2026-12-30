package workers

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/platform/commandtext"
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
		relBase = resolved
	}
	for _, p := range paths {
		clean := commandtext.TrimShellQuotes(p)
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
		relBase = resolved
	}
	for _, raw := range extractCommandPaths(cmd) {
		clean := commandtext.TrimShellQuotes(raw)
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
	// Bare directory names (including junctions) are valid path arguments
	// even without a slash. Only resolve names that actually exist in the cwd.
	for _, tok := range commandtext.SplitShellTokens(cmd) {
		if tok.Separator {
			continue
		}
		name := commandtext.TrimShellQuotes(commandtext.ExtractFlagArgValue(tok.Value))
		if name == "." || name == "./" || name == `.\` {
			if canonWS != "" && isHardRedlineTarget(canonWS, "", nodeHome, canonWS) {
				return true
			}
			continue
		}
		if relBase == "" || !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\:") {
			continue
		}
		if _, err := os.Lstat(filepath.Join(relBase, name)); err == nil {
			resolved, rawAbs := expandCandidatePathWithRaw(name, relBase)
			if isHardRedlineTarget(resolved, rawAbs, nodeHome, canonWS) {
				return true
			}
		}
	}
	return false
}

// isClaudeAlignedReadOnlyGitCommand matches Claude Code's ask_human auto-allow
// set: Bash(git status*), Bash(git diff*), Bash(git log*) without shell chaining
// or file-writing flags such as --output.
func isClaudeAlignedReadOnlyGitCommand(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || strings.ContainsAny(cmd, "|&;><$`\r\n") {
		return false
	}
	fields := commandtext.SplitQuotedArgs(cmd)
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

// isAgyReadOnlyMCPSchemaPath narrowly exempts Antigravity CLI's own static lazy
// schema cache for the single read-only command tool (~/.gemini/antigravity-cli/mcp/asterhand_ro/readonly_exec.json).
func isAgyReadOnlyMCPSchemaPath(raw string) bool {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false
	}
	clean := commandtext.TrimShellQuotes(raw)
	if clean == "" || !filepath.IsAbs(clean) || commandtext.HasDotDotSegment(clean) {
		return false
	}
	want := filepath.Join(home, ".gemini", "antigravity-cli", "mcp", ReadOnlyMCPServerName, ReadOnlyMCPToolName+".json")
	return harnesses.SamePath(clean, want)
}

type agyReadScope struct {
	root, workdir, nodeHome string
}

func (scope agyReadScope) checkReadOnlyPaths(paths []string) error {
	filtered := make([]string, 0, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) == "" || isAgyReadOnlyMCPSchemaPath(p) {
			continue
		}
		filtered = append(filtered, p)
	}
	if len(filtered) > 0 && pathsTouchHardRedlineInDir(filtered, scope.root, scope.workdir, scope.nodeHome) {
		return i18n.Err("err.worker.readonly_path")
	}
	return nil
}

func (scope agyReadScope) checkReadOnlyExecArgs(cmd, workdir string) error {
	if strings.TrimSpace(cmd) == "" {
		return i18n.Err("err.worker.readonly_tool")
	}
	if workdir != "" && pathsTouchHardRedlineInDir([]string{workdir}, scope.root, "", scope.nodeHome) {
		return i18n.Err("err.worker.readonly_path")
	}
	if commandTouchesHardRedlineInDir(cmd, scope.root, workdir, scope.nodeHome) {
		return i18n.Err("err.worker.readonly_path")
	}
	return nil
}
