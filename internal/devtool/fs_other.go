//go:build !windows

package devtool

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

// CanonicalPath resolves an existing or partially non-existent path through symlinks.
func CanonicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	full := TrimPathEnd(filepath.Clean(abs))
	resolved, err := winfs.ResolveExistingPath(full)
	if err == nil {
		return TrimPathEnd(resolved), nil
	}
	if winfs.IsNotExist(err) {
		parent := filepath.Dir(full)
		name := filepath.Base(full)
		if parent != "" && parent != full && name != "" && name != "." && name != "/" {
			canonParent, pErr := CanonicalPath(parent)
			if pErr != nil {
				return "", pErr
			}
			return TrimPathEnd(filepath.Join(canonParent, name)), nil
		}
	}
	return "", err
}

func lstatNoFollow(path string) (entryMeta, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return entryMeta{}, err
	}
	return entryMeta{
		isDir:     info.IsDir(),
		isReparse: info.Mode()&os.ModeSymlink != 0,
		size:      info.Size(),
	}, nil
}

// IsReparsePoint reports whether path exists and is a symbolic link.
func IsReparsePoint(path string) (bool, error) {
	meta, err := lstatNoFollow(path)
	if err != nil {
		return false, err
	}
	return meta.isReparse, nil
}

// AssertNoReparseSegments checks every existing path segment for symlinks or non-directory ancestors.
func AssertNoReparseSegments(fullPath string) error {
	abs, err := filepath.Abs(fullPath)
	if err != nil {
		return err
	}
	clean := TrimPathEnd(filepath.Clean(abs))
	root := PathRoot(clean)
	rest := strings.TrimPrefix(clean, root)
	parts := splitSlashOrBackslash(rest)
	current := root
	for i, part := range parts {
		current = filepath.Join(current, part)
		meta, err := lstatNoFollow(current)
		if err != nil {
			if winfs.IsNotExist(err) {
				break
			}
			return err
		}
		if meta.isReparse {
			return fmt.Errorf("Local build cache path contains a reparse point: %s", current)
		}
		if i < len(parts)-1 && !meta.isDir {
			return fmt.Errorf("Local build cache ancestor is not a directory: %s", current)
		}
	}
	return nil
}

// DeleteTreeNoFollow deletes targetPath without traversing symlinks and enforcing allowedParent.
func DeleteTreeNoFollow(targetPath, allowedParent string, beforeChildren func(string)) error {
	allowedCanon := ""
	if allowedParent != "" {
		var err error
		allowedCanon, err = CanonicalPath(allowedParent)
		if err != nil {
			return err
		}
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}
	return deleteEntryNoFollow(TrimPathEnd(filepath.Clean(absTarget)), allowedCanon, beforeChildren)
}

func deleteEntryNoFollow(entryPath, allowedParentCanon string, beforeChildren func(string)) error {
	meta, err := lstatNoFollow(entryPath)
	if err != nil {
		if winfs.IsNotExist(err) {
			return nil
		}
		return err
	}
	if meta.isReparse {
		return fmt.Errorf("Refusing to traverse or remove reparse point: %s", entryPath)
	}
	if allowedParentCanon != "" {
		canon, err := CanonicalPath(entryPath)
		if err != nil {
			return err
		}
		if canon == allowedParentCanon || !TestPathInsideUnix(canon, allowedParentCanon) {
			return fmt.Errorf("Refusing to remove path outside allowed parent: %s", canon)
		}
	}
	if meta.isDir {
		if beforeChildren != nil {
			beforeChildren(entryPath)
		}
		_ = os.Chmod(entryPath, 0o700)
		entries, err := os.ReadDir(entryPath)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := deleteEntryNoFollow(filepath.Join(entryPath, entry.Name()), allowedParentCanon, nil); err != nil {
				return err
			}
		}
	} else {
		_ = os.Chmod(entryPath, 0o600)
	}
	return os.Remove(entryPath)
}

func moveDirRaw(src, dst string) error {
	return os.Rename(src, dst)
}

func isRetryableMoveErr(error) bool {
	return false
}

func copyFilePreserveAttrs(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("Copy source contains a reparse point: %s", src)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	return os.Chmod(dst, info.Mode().Perm())
}

func openExclusiveLock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
}
