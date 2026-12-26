package exec

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func filterTrustRules(rules []config.TrustRule, action string) []config.TrustRule {
	var out []config.TrustRule
	for _, r := range rules {
		if r.Action == action {
			out = append(out, r)
		}
	}
	return out
}

func trustRuleExists(rules []config.TrustRule, target config.TrustRule) bool {
	for _, r := range rules {
		if r.Kind == target.Kind && r.Action == target.Action && strings.EqualFold(r.Pattern, target.Pattern) {
			return true
		}
	}
	return false
}

func ruleInvalidated(sr config.TrustRule, removedAllows, restrictive []config.TrustRule) bool {
	for _, rem := range removedAllows {
		if sr.Kind == rem.Kind && trustPatternsOverlap(sr.Kind, sr.Pattern, rem.Pattern) {
			return true
		}
	}
	for _, res := range restrictive {
		if sr.Kind == res.Kind && trustPatternsOverlap(sr.Kind, sr.Pattern, res.Pattern) {
			return true
		}
	}
	return false
}

func trustPatternsOverlap(kind, a, b string) bool {
	if kind == "folder" {
		return sandbox.PathWithin(a, b) || sandbox.PathWithin(b, a)
	}
	if strings.EqualFold(a, b) {
		return true
	}
	return commandToolStem(a) != "" && strings.EqualFold(commandToolStem(a), commandToolStem(b))
}

func commandToolStem(raw string) string {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(raw)))
	for _, ext := range []string{".exe", ".com", ".cmd", ".bat", ".ps1"} {
		base = strings.TrimSuffix(base, ext)
	}
	return base
}

func checkBroadDirectories(dirs []string, req contract.ExecStartRequest, wsRoot, mode string) error {
	if wd := strings.TrimSpace(req.Workdir); wd != "" && req.Escalated {
		if isBroadDirectoryScope(sandbox.ResolveRealishPath(wd)) && !sandbox.PathWithin(sandbox.ResolveRealishPath(wd), sandbox.ResolveRealishPath(wsRoot)) {
			return contract.Fail("broad_scope_denied")
		}
	}
	for _, dir := range dirs {
		if !isBroadDirectoryScope(dir) {
			continue
		}
		if mode == config.ExecutionModeTurbo && !isSystemCriticalOrRoot(dir) {
			continue
		}
		return contract.Fail("broad_scope_denied")
	}
	return nil
}

func isSystemCriticalOrRoot(dir string) bool {
	clean := filepath.Clean(sandbox.ResolveRealishPath(dir))
	if filepath.Dir(clean) == clean {
		return true
	}
	if runtime.GOOS != "windows" {
		for _, sys := range []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/root", "/sbin", "/sys", "/usr"} {
			if strings.EqualFold(clean, sys) || sandbox.PathWithin(clean, sys) {
				return true
			}
		}
		return false
	}
	for _, envName := range []string{"SystemRoot", "WINDIR", "ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "ProgramData"} {
		if val := strings.TrimSpace(os.Getenv(envName)); val != "" {
			if sandbox.PathWithin(clean, sandbox.ResolveRealishPath(val)) {
				return true
			}
		}
	}
	return false
}

func isBroadDirectoryScope(dir string) bool {
	if isSystemCriticalOrRoot(dir) {
		return true
	}
	clean := filepath.Clean(sandbox.ResolveRealishPath(dir))
	for _, envName := range []string{"USERPROFILE", "APPDATA", "LOCALAPPDATA", "HOME"} {
		if val := strings.TrimSpace(os.Getenv(envName)); val != "" {
			if strings.EqualFold(clean, filepath.Clean(sandbox.ResolveRealishPath(val))) {
				return true
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if strings.EqualFold(clean, filepath.Clean(sandbox.ResolveRealishPath(home))) {
			return true
		}
	}
	return false
}

func requiresExplicitCommandAllow(inv commandInvocation, combinedAllows []config.TrustRule) bool {
	if inv.compound || inv.genericHost || inv.insideWS || inv.fromPathSearch || inv.resolvedExe == "" {
		return false
	}
	exeDir := filepath.Dir(inv.resolvedExe)
	if isSystemCriticalOrRoot(exeDir) {
		return false
	}
	return !matchesCommandAllow(combinedAllows, inv) && !allDirsCoveredBy([]string{exeDir}, combinedAllows)
}

func deriveScopeMetadata(dirs []string, inv commandInvocation, combinedAllows []config.TrustRule) (kind, target string, targets []string, canSession, canAlways bool) {
	if len(dirs) > 0 && !(allDirsCoveredBy(dirs, combinedAllows) && requiresExplicitCommandAllow(inv, combinedAllows)) {
		anyBroad := false
		for _, d := range dirs {
			if isBroadDirectoryScope(d) {
				anyBroad = true
				break
			}
		}
		copied := append([]string(nil), dirs...)
		return "folder", strings.Join(copied, ", "), copied, true, !anyBroad
	}
	if !inv.compound && !inv.genericHost && inv.toolName != "" && inv.resolvedExe != "" && !inv.insideWS {
		target = inv.resolvedExe
		if inv.fromPathSearch {
			target = inv.toolName
		}
		return "command", target, []string{inv.resolvedExe}, true, true
	}
	if inv.rawTarget != "" && !inv.insideWS && inv.resolvedExe == "" {
		return "workspace_escalated", "", nil, false, false
	}
	return "workspace_escalated", "", nil, true, false
}

func matchesRestrictiveRules(rules []config.TrustRule, action string, dirs []string, inv commandInvocation) bool {
	for _, r := range rules {
		if r.Action != action {
			continue
		}
		if r.Kind == "folder" {
			for _, dir := range dirs {
				if sandbox.PathWithin(dir, r.Pattern) || sandbox.PathWithin(r.Pattern, dir) {
					return true
				}
			}
		}
		if r.Kind == "command" && matchesRestrictiveCommandRule(r.Pattern, inv) {
			return true
		}
	}
	return false
}

func matchesCommandAllow(rules []config.TrustRule, inv commandInvocation) bool {
	if inv.compound || inv.genericHost || inv.toolName == "" || inv.resolvedExe == "" {
		return false
	}
	for _, r := range rules {
		if r.Action == "allow" && r.Kind == "command" && pathsEqualOS(r.Pattern, inv.resolvedExe) {
			return true
		}
	}
	return false
}

func matchesRestrictiveCommandRule(pattern string, inv commandInvocation) bool {
	if inv.resolvedExe != "" && pathsEqualOS(pattern, inv.resolvedExe) {
		return true
	}
	return inv.toolName != "" && strings.EqualFold(strings.TrimSpace(pattern), inv.toolName)
}

func allDirsCoveredBy(dirs []string, rules []config.TrustRule) bool {
	if len(dirs) == 0 {
		return false
	}
	for _, dir := range dirs {
		covered := false
		for _, r := range rules {
			if r.Action == "allow" && r.Kind == "folder" && sandbox.PathWithin(dir, r.Pattern) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

func scopeCoveredBy(scopeKind string, dirs []string, inv commandInvocation, rules []config.TrustRule) bool {
	if len(dirs) > 0 {
		return allDirsCoveredBy(dirs, rules) && !requiresExplicitCommandAllow(inv, rules)
	}
	if scopeKind == "command" {
		return matchesCommandAllow(rules, inv)
	}
	return false
}

func scopeSatisfiedByAllow(dirs []string, inv commandInvocation, wsEscalated bool, persistent, session []config.TrustRule) bool {
	combined := append(append([]config.TrustRule(nil), persistent...), session...)
	if len(dirs) > 0 {
		return allDirsCoveredBy(dirs, combined) && !requiresExplicitCommandAllow(inv, combined)
	}
	if !inv.compound && !inv.genericHost && inv.toolName != "" && inv.resolvedExe != "" && !inv.insideWS {
		return matchesCommandAllow(combined, inv)
	}
	if inv.rawTarget != "" && !inv.insideWS && inv.resolvedExe == "" {
		return false
	}
	return wsEscalated
}

func SanitizeApprovalReason(rawReason, summary, command, scopeKind, scopeTarget string) string {
	_ = scopeKind
	clean := collapseControlWhitespace(rawReason)
	if clean == "" {
		clean = collapseControlWhitespace(summary)
	}
	if clean == "" {
		clean = collapseControlWhitespace(contract.RedactCommandSummary(command))
	}
	if clean == "" {
		clean = collapseControlWhitespace(scopeTarget)
	}
	return truncateUTF8Bytes(clean, contract.MaxApprovalReasonBytes)
}

func collapseControlWhitespace(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), contract.MaxApprovalReasonBytes+8))
	needSpace := false
	for _, r := range s {
		if !utf8.ValidRune(r) {
			continue
		}
		if r == '\r' || r == '\n' || r == '\t' || r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			if b.Len() > 0 {
				needSpace = true
			}
			continue
		}
		if needSpace {
			b.WriteByte(' ')
			needSpace = false
		}
		b.WriteRune(r)
		if b.Len() >= contract.MaxApprovalReasonBytes+8 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	return strings.TrimSpace(s[:cut])
}

func ensureNonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return append([]string(nil), in...)
}
