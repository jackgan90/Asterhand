//go:build windows

package workers

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/platform/winacl"
	"golang.org/x/sys/windows"
)

// A node may run elevated while workers run under an ordinary or write-restricted
// token. Walk upward from the assigned local workspace to its enclosing normal
// Git repository root, verifying every traversed directory and Git metadata path.
// Never follow .git files into linked worktrees, links, redline roots, or paths
// owned by another account.
func trustedReadOnlyGitRoot(root, nodeHome string) string {
	if !filepath.IsAbs(root) || !literalGitDir(root) {
		return ""
	}
	canon, err := harnesses.ValidateWorkspacePath(root, nodeHome)
	if err != nil || !harnesses.SamePath(root, canon) || isHardRedlinePath(canon, nodeHome, canon) {
		return ""
	}
	user, err := winacl.CurrentUserSID()
	if err != nil {
		return ""
	}

	const maxWalkDepth = 64
	dir := canon
	for depth := 0; depth < maxWalkDepth; depth++ {
		if !literalGitDir(dir) || isHardRedlinePath(dir, nodeHome, dir) {
			return ""
		}
		dirInfo, err := os.Lstat(dir)
		if err != nil || !isTrustedNormalDir(dir, dirInfo, user) {
			return ""
		}
		gitPath := filepath.Join(dir, ".git")
		gitInfo, err := os.Lstat(gitPath)
		if err == nil {
			if !isTrustedNormalDir(gitPath, gitInfo, user) {
				return "" // Stop at linked worktree .git files or untrusted/reparse .git entries.
			}
			repoCanon, err := harnesses.ValidateWorkspacePath(dir, nodeHome)
			if err != nil || !harnesses.SamePath(dir, repoCanon) {
				return ""
			}
			for _, rel := range []string{".git/config", ".git/HEAD"} {
				p := filepath.Join(dir, rel)
				info, statErr := os.Lstat(p)
				if statErr != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 ||
					!info.Mode().IsRegular() || !trustedReadOnlyGitOwner(p, user) {
					return ""
				}
			}
			return dir
		}
		if !os.IsNotExist(err) {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
	return ""
}

func isTrustedNormalDir(path string, info os.FileInfo, user *windows.SID) bool {
	return info != nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 &&
		info.IsDir() && trustedReadOnlyGitOwner(path, user)
}

func trustedReadOnlyGitOwner(path string, user *windows.SID) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil || sd == nil {
		return false
	}
	defer runtime.KeepAlive(sd)
	owner, _, err := sd.Owner()
	return err == nil && owner != nil && (owner.Equals(user) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid))
}
