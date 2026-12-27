package harnesses

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
)

// AbsCleanPath resolves raw to an absolute, cleaned path without resolving
// symlinks or Windows directory junctions.
func AbsCleanPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", errors.New("invalid path")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

// LegacyCanonicalPath resolves raw using filepath.EvalSymlinks only (without
// resolving Windows directory junctions), matching pre-junction workspace IDs.
func LegacyCanonicalPath(raw string) (string, error) {
	abs, err := AbsCleanPath(raw)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return filepath.Clean(resolved), nil
	}
	if errors.Is(err, os.ErrNotExist) {
		parent := filepath.Dir(abs)
		if parent != abs {
			if pRes, pErr := LegacyCanonicalPath(parent); pErr == nil {
				return filepath.Clean(filepath.Join(pRes, filepath.Base(abs))), nil
			}
		}
		return filepath.Clean(abs), nil
	}
	return "", err
}

// WorkspaceIDMatchesRoot reports whether expectedID matches storedID directly or,
// on Windows, via legacy pre-junction canonicalization of storedRoot.
func WorkspaceIDMatchesRoot(storedID, storedRoot, expectedID string) bool {
	if storedID == "" || expectedID == "" {
		return storedID == expectedID
	}
	if storedID == expectedID {
		return true
	}
	if storedRoot == "" || runtime.GOOS != "windows" {
		return false
	}
	legacyCanon, err := LegacyCanonicalPath(storedRoot)
	if err != nil || DeriveWorkspaceID(legacyCanon) != storedID {
		return false
	}
	canon, err := CanonicalPath(storedRoot)
	if err != nil {
		return false
	}
	return DeriveWorkspaceID(canon) == expectedID
}

// CanonicalPath resolves a path to an absolute, cleaned path with existing
// symlinks/junctions evaluated so Windows case/junction aliases match reliably.
func CanonicalPath(raw string) (string, error) {
	abs, err := AbsCleanPath(raw)
	if err != nil {
		return "", err
	}
	resolved, err := resolveExistingPath(abs)
	if err == nil {
		return filepath.Clean(resolved), nil
	}
	// If leaf doesn't exist yet, resolve existing parent chain to prevent junction escape.
	if errors.Is(err, os.ErrNotExist) {
		parent := filepath.Dir(abs)
		if parent != abs {
			if pRes, pErr := CanonicalPath(parent); pErr == nil {
				return filepath.Clean(filepath.Join(pRes, filepath.Base(abs))), nil
			}
		}
		return filepath.Clean(abs), nil
	}
	return "", err
}

func NormalizeKey(path string) string {
	clean := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func SamePath(a, b string) bool {
	return NormalizeKey(a) == NormalizeKey(b)
}

// WithinRoot reports whether target is equal to or strictly inside root.
func WithinRoot(root, target string) bool {
	rk := NormalizeKey(root)
	tk := NormalizeKey(target)
	if rk == tk {
		return true
	}
	if !strings.HasSuffix(rk, string(filepath.Separator)) {
		rk += string(filepath.Separator)
	}
	return strings.HasPrefix(tk, rk)
}

// WorktreeKey returns the canonical Git worktree root for dir if inside a Git
// repository (including linked worktrees with a .git file), or the canonical
// directory path itself for non-Git directories.
func WorktreeKey(dir string) (string, bool) {
	cur, err := CanonicalPath(dir)
	if err != nil {
		return NormalizeKey(dir), false
	}
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return NormalizeKey(cur), true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	canon, err := CanonicalPath(dir)
	if err != nil {
		return NormalizeKey(dir), false
	}
	return NormalizeKey(canon), false
}

// DeriveWorkspaceID deterministically maps a canonical project directory path
// to a stable workspace identifier so per-project worker aliases and turns stay
// isolated across restarts without manual workspace registration.
func DeriveWorkspaceID(canonicalRoot string) string {
	sum := sha256.Sum256([]byte(NormalizeKey(canonicalRoot)))
	return "ws_" + hex.EncodeToString(sum[:6])
}

// harnessWorktreeContainers returns the relative user-home directories where
// coding harnesses create isolated Git worktrees.
func harnessWorktreeContainers() []string {
	homes := privatedirs.HarnessHomes()
	out := make([]string, 0, len(homes)+1)
	out = append(out, filepath.Join(".gemini", "antigravity", "worktrees"))
	for _, home := range homes {
		out = append(out, filepath.Join(home, "worktrees"))
	}
	return out
}

// hasValidGitWorktreeMarker reports whether dir directly contains a non-symlink
// Git worktree marker (.git directory or regular .git file starting with "gitdir:").
func hasValidGitWorktreeMarker(dir string) bool {
	marker := filepath.Join(dir, ".git")
	info, err := os.Lstat(marker)
	if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return false
	}
	if info.IsDir() {
		return true
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 4096 {
		return false
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(string(data)), "gitdir:")
}

func isAllowedHarnessWorktreeCanon(canon, canonUser string) bool {
	if canon == "" || canonUser == "" {
		return false
	}
	for _, rel := range harnessWorktreeContainers() {
		expectedRoot := filepath.Join(canonUser, rel)
		wtRoot, err := CanonicalPath(expectedRoot)
		if err != nil {
			continue
		}
		// Reject symlinked/junctioned containers that redirect outside the
		// canonical container path (e.g. into ~/.gemini/config or ~/.ssh).
		if !SamePath(wtRoot, expectedRoot) {
			continue
		}
		if !WithinRoot(wtRoot, canon) || SamePath(wtRoot, canon) {
			continue
		}
		cur := canon
		for WithinRoot(wtRoot, cur) && !SamePath(wtRoot, cur) {
			if hasValidGitWorktreeMarker(cur) {
				return true
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	return false
}

func hasHarnessWorktreeAncestor(wtDir string) bool {
	// Support both <container>/<wt> (e.g. .claude/worktrees/feat) and
	// <container>/<group>/<wt> (e.g. .codex/worktrees/<id>/<repo>).
	parent := filepath.Dir(wtDir)
	for depth := 0; depth < 2; depth++ {
		if parent == "" || parent == filepath.Dir(parent) {
			break
		}
		if filepath.Base(parent) == "worktrees" {
			grand := filepath.Dir(parent)
			grandBase := filepath.Base(grand)
			if slices.Contains(privatedirs.HarnessHomes(), grandBase) {
				return true
			}
			if grandBase == "antigravity" && filepath.Base(filepath.Dir(grand)) == ".gemini" {
				return true
			}
		}
		parent = filepath.Dir(parent)
	}
	return false
}

// IsRepoHarnessWorktreePath reports whether rawPath resolves inside a real Git
// worktree nested under a repo-local harness worktree container (e.g.
// <repo>/.claude/worktrees/<name>) rather than a plain repository root.
func IsRepoHarnessWorktreePath(rawPath string) bool {
	canon, err := CanonicalPath(rawPath)
	if err != nil {
		return false
	}
	info, err := os.Stat(canon)
	if err != nil || !info.IsDir() {
		return false
	}
	cur := canon
	for {
		if hasValidGitWorktreeMarker(cur) && hasHarnessWorktreeAncestor(cur) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return false
}

// IsAllowedHarnessWorktreePath reports whether rawPath resolves to an existing
// directory inside a valid Git worktree under one of the whitelisted user-home
// coding harness worktree containers.
func IsAllowedHarnessWorktreePath(rawPath string) bool {
	canon, err := CanonicalPath(rawPath)
	if err != nil {
		return false
	}
	info, err := os.Stat(canon)
	if err != nil || !info.IsDir() {
		return false
	}
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		return false
	}
	canonUser, err := CanonicalPath(homeDir)
	if err != nil {
		return false
	}
	return isAllowedHarnessWorktreeCanon(canon, canonUser)
}

// MatchesSensitiveRootPath reports whether canon or rawAbs sits under rootRaw
// or rootRaw's canonicalized target.
func MatchesSensitiveRootPath(rootRaw, rawAbs, canon string) bool {
	if strings.TrimSpace(rootRaw) == "" {
		return false
	}
	if absRoot, err := AbsCleanPath(rootRaw); err == nil {
		if WithinRoot(absRoot, canon) || (rawAbs != "" && WithinRoot(absRoot, rawAbs)) {
			return true
		}
	}
	if canonRoot, err := CanonicalPath(rootRaw); err == nil {
		if WithinRoot(canonRoot, canon) || (rawAbs != "" && WithinRoot(canonRoot, rawAbs)) {
			return true
		}
	}
	return false
}

// SensitiveRoot captures both names of one protected directory for a single
// batch of path checks. Never retain it across requests or authorization steps.
type SensitiveRoot struct {
	abs, canon string
}

func ResolveSensitiveRoot(root string) SensitiveRoot {
	abs, _ := AbsCleanPath(root)
	canon, _ := CanonicalPath(root)
	return SensitiveRoot{abs: abs, canon: canon}
}

func (r SensitiveRoot) Contains(path string) bool {
	return path != "" && ((r.abs != "" && WithinRoot(r.abs, path)) ||
		(r.canon != "" && r.canon != r.abs && WithinRoot(r.canon, path)))
}

func privateDataRoots(nodeHome string) []privatedirs.Root {
	return privatedirs.Common(nodeHome, devnodes.ProtectedRoots()...)
}

func ResolvePrivateDataRoots(nodeHome string) []SensitiveRoot {
	roots := privateDataRoots(nodeHome)
	resolved := make([]SensitiveRoot, len(roots))
	for i, root := range roots {
		resolved[i] = ResolveSensitiveRoot(root.Path)
	}
	return resolved
}

func MatchesPrivateDataPath(nodeHome, rawAbs, canon string) bool {
	for _, root := range privateDataRoots(nodeHome) {
		if MatchesSensitiveRootPath(root.Path, rawAbs, canon) {
			return true
		}
	}
	return false
}

func isWithinFixedWorktreeContainer(rawAbs, userRoot string) bool {
	if rawAbs == "" || userRoot == "" {
		return false
	}
	for _, rel := range harnessWorktreeContainers() {
		if WithinRoot(filepath.Join(userRoot, rel), rawAbs) {
			return true
		}
	}
	return false
}

// ValidateWorkspacePath resolves rawPath to an existing canonical directory and
// rejects obviously sensitive OS, credential, and Asterhand node data paths.
func ValidateWorkspacePath(rawPath, nodeHome string) (string, error) {
	rawAbs, _ := AbsCleanPath(rawPath)
	canon, err := CanonicalPath(rawPath)
	if err != nil {
		return "", core.Fail("invalid_parameters", "Invalid workspace_root")
	}
	info, err := os.Stat(canon)
	if err != nil || !info.IsDir() {
		return "", core.Fail("invalid_parameters", "workspace_root must be an existing directory")
	}
	// Reject filesystem roots such as C:\ or /.
	if filepath.Dir(canon) == canon {
		return "", core.Fail("forbidden", "Filesystem root cannot be used as a worker workspace")
	}
	if MatchesPrivateDataPath(nodeHome, rawAbs, canon) {
		return "", core.Fail("forbidden", "Private data directory cannot be used as a worker workspace")
	}
	inTempSubdir := false
	rawInTemp := false
	if tempDir, err := CanonicalPath(os.TempDir()); err == nil {
		if SamePath(tempDir, canon) {
			return "", core.Fail("forbidden", "System temp root cannot be used directly as a worker workspace")
		}
		inTempSubdir = WithinRoot(tempDir, canon)
		rawTemp, _ := AbsCleanPath(os.TempDir())
		rawInTemp = rawAbs == "" || WithinRoot(tempDir, rawAbs) || (rawTemp != "" && WithinRoot(rawTemp, rawAbs))
	}
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		rawUser, _ := AbsCleanPath(homeDir)
		canonUser, canonUserErr := CanonicalPath(homeDir)
		if (rawUser != "" && SamePath(rawUser, canon)) || (canonUserErr == nil && SamePath(canonUser, canon)) ||
			(rawAbs != "" && ((rawUser != "" && SamePath(rawUser, rawAbs)) || (canonUserErr == nil && SamePath(canonUser, rawAbs)))) {
			return "", core.Fail("forbidden", "User home directory itself cannot be used as a worker workspace")
		}
		sensitiveUserDirs := append(privatedirs.HarnessHomes(), "AppData")
		for _, rel := range sensitiveUserDirs {
			rawSens := ""
			if rawUser != "" {
				rawSens = filepath.Join(rawUser, rel)
			}
			canonSensBase := ""
			if canonUserErr == nil {
				canonSensBase = filepath.Join(canonUser, rel)
			}
			hitCanon := (rawSens != "" && WithinRoot(rawSens, canon)) || MatchesSensitiveRootPath(canonSensBase, "", canon)
			hitRaw := rawAbs != "" && ((rawSens != "" && WithinRoot(rawSens, rawAbs)) || MatchesSensitiveRootPath(canonSensBase, rawAbs, ""))
			if rel == "AppData" && inTempSubdir && (rawInTemp || !hitRaw) {
				// Windows places %TEMP% under AppData\Local\Temp; allow dedicated temp subdirs
				// (directly or via an ordinary non-sensitive junction) unless rawPath entered AppData.
				continue
			}
			if hitCanon || hitRaw {
				if rel != "AppData" {
					if canonUserErr == nil && isAllowedHarnessWorktreeCanon(canon, canonUser) {
						// If the caller explicitly entered via a user harness dir, ensure that entry
						// itself is under a whitelisted worktree container (not e.g. ~/.gemini/config).
						if !hitRaw || isWithinFixedWorktreeContainer(rawAbs, rawUser) || isWithinFixedWorktreeContainer(rawAbs, canonUser) {
							continue
						}
					}
				}
				return "", core.Fail("forbidden", "Sensitive user or credential directory cannot be used as a worker workspace")
			}
		}
	}
	if runtime.GOOS == "windows" {
		localAppData := os.Getenv("LOCALAPPDATA")
		sysDirs := []string{
			os.Getenv("SystemRoot"),
			os.Getenv("WINDIR"),
			os.Getenv("ProgramFiles"),
			os.Getenv("ProgramFiles(x86)"),
			os.Getenv("ProgramData"),
			os.Getenv("APPDATA"),
			localAppData,
		}
		for _, dir := range sysDirs {
			if inTempSubdir && localAppData != "" && SamePath(dir, localAppData) {
				if rawInTemp || !MatchesSensitiveRootPath(dir, rawAbs, "") {
					continue
				}
			}
			if MatchesSensitiveRootPath(dir, rawAbs, canon) {
				return "", core.Fail("forbidden", "System or application data directory cannot be used as a worker workspace")
			}
		}
	}
	return canon, nil
}

// CheckArtifactPath verifies that rawArtifact resolves inside ws.RootPath.
func CheckArtifactPath(ws DelegatedWorkspace, rawArtifact string) (string, error) {
	trimmed := strings.TrimSpace(rawArtifact)
	if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", core.Fail("invalid_parameters", "Invalid artifact path")
	}
	target := trimmed
	if !filepath.IsAbs(target) {
		target = filepath.Join(ws.RootPath, target)
	}
	canon, err := CanonicalPath(target)
	if err != nil {
		return "", core.Fail("invalid_parameters", "Cannot resolve artifact path")
	}
	if !WithinRoot(ws.RootPath, canon) {
		return "", core.Fail("forbidden", "Artifact path escapes authorized workspace root")
	}
	return canon, nil
}
