package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

// CanonicalExistingPath resolves an existing path through symlinks, junctions, and short names.
func CanonicalExistingPath(p string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", err
	}
	realPath, err := evalRealPath(abs)
	if err != nil {
		return "", err
	}
	return stripExtendedPrefix(filepath.Clean(realPath)), nil
}

// ResolveRealishPath canonicalizes an existing or future path via its deepest existing ancestor.
func ResolveRealishPath(p string) string {
	return resolveRealishDepth(p, 0)
}

func resolveRealishDepth(p string, depth int) string {
	if p == "" {
		return ""
	}
	clean := stripExtendedPrefix(filepath.Clean(p))
	if depth > 16 {
		return clean
	}
	if realPath, err := evalRealPath(clean); err == nil {
		return stripExtendedPrefix(filepath.Clean(realPath))
	}
	// Walk upward to resolve existing ancestor (e.g. 8.3 short name, junction, or symlink + missing leaf).
	var suffix []string
	cur := clean
	for {
		if target, err := os.Readlink(cur); err == nil && target != "" {
			target = stripExtendedPrefix(target)
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(cur), target)
			}
			base := resolveRealishDepth(target, depth+1)
			parts := append([]string{base}, suffix...)
			return filepath.Join(parts...)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		suffix = append([]string{filepath.Base(cur)}, suffix...)
		if realParent, err := evalRealPath(parent); err == nil {
			parts := append([]string{stripExtendedPrefix(filepath.Clean(realParent))}, suffix...)
			return filepath.Join(parts...)
		}
		cur = parent
	}
	return clean
}

func normalizeForCompare(p string) string {
	if p == "" {
		return ""
	}
	slash := filepath.ToSlash(stripExtendedPrefix(filepath.Clean(p)))
	trimmed := strings.TrimRight(slash, "/")
	if trimmed == "" && strings.HasPrefix(slash, "/") {
		slash = "/"
	} else {
		slash = trimmed
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(slash)
	}
	return slash
}

func withinNormalized(candidate, base string) bool {
	if candidate == "" || base == "" {
		return false
	}
	if base == "/" {
		return candidate == "/" || (strings.HasPrefix(candidate, "/") && !strings.HasPrefix(candidate, "//"))
	}
	return candidate == base || strings.HasPrefix(candidate, base+"/")
}

// PathWithin reports whether child equals or lies strictly underneath parent.
func PathWithin(child, parent string) bool {
	return withinNormalized(normalizeForCompare(child), normalizeForCompare(parent))
}

func resolveExistingWorkdirCandidate(workspaceRoot, rawWorkdir string) (wsReal, realTarget, candidate string, isDefault, isRelative bool, err error) {
	wsReal, err = CanonicalExistingPath(workspaceRoot)
	if err != nil {
		return "", "", "", false, false, fail("invalid_path")
	}
	trimmed := strings.TrimSpace(rawWorkdir)
	if trimmed == "" || trimmed == "." {
		return wsReal, wsReal, "", true, false, nil
	}
	if strings.ContainsAny(trimmed, "\x00\r\n\t") || strings.HasPrefix(trimmed, `\\?\`) || strings.HasPrefix(trimmed, `\\.\`) || strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "~") {
		return "", "", "", false, false, fail("sensitive_path_denied")
	}
	candidate = trimmed
	isRelative = !filepath.IsAbs(candidate)
	if isRelative {
		if strings.HasPrefix(candidate, "/") || strings.HasPrefix(candidate, `\`) {
			return "", "", "", false, false, fail("sensitive_path_denied")
		}
		candidate = filepath.Join(wsReal, candidate)
	}
	info, err := os.Lstat(candidate)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", "", false, false, fail("not_found")
		}
		return "", "", "", false, false, fail("invalid_path")
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", "", "", false, false, fail("sensitive_path_denied")
	}
	realTarget, err = CanonicalExistingPath(candidate)
	if err != nil {
		return "", "", "", false, false, fail("sensitive_path_denied")
	}
	return wsReal, realTarget, candidate, false, isRelative, nil
}

// ResolveWorkdir validates and resolves a requested script working directory, ensuring
// it stays strictly inside workspaceRoot without traversing symlinks/junctions outside.
func ResolveWorkdir(workspaceRoot, rawWorkdir string) (string, error) {
	wsReal, realTarget, _, isDefault, _, err := resolveExistingWorkdirCandidate(workspaceRoot, rawWorkdir)
	if err != nil {
		return "", err
	}
	if isDefault {
		return wsReal, nil
	}
	if !PathWithin(realTarget, wsReal) {
		return "", fail("sensitive_path_denied")
	}
	return realTarget, nil
}

// ResolveEscalatedWorkdir resolves either a workspace-relative workdir or an existing
// non-protected external directory permitted by allowedExternalDirs (or any non-protected
// directory when allowAnyNonProtected is true).
func ResolveEscalatedWorkdir(workspaceRoot, rawWorkdir string, allowedExternalDirs []string, allowAnyNonProtected bool, protected []ProtectedDir) (string, error) {
	wsReal, realTarget, candidate, isDefault, isRelative, err := resolveExistingWorkdirCandidate(workspaceRoot, rawWorkdir)
	if err != nil {
		return "", err
	}
	if isDefault {
		return wsReal, nil
	}
	if _, bad := PathTargetsProtected(candidate, workspaceRoot, "", protected); bad {
		return "", fail("sensitive_path_denied")
	}
	if PathWithin(realTarget, wsReal) {
		return realTarget, nil
	}
	if isRelative {
		return "", fail("sensitive_path_denied")
	}
	if allowAnyNonProtected {
		return realTarget, nil
	}
	for _, allowed := range allowedExternalDirs {
		if PathWithin(realTarget, winfs.ExpandShortPath(allowed)) {
			return realTarget, nil
		}
	}
	return "", fail("sensitive_path_denied")
}
