//go:build windows

package devtool

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	"golang.org/x/sys/windows"
)

const (
	winFileListDirectory   = 0x0001
	winFileReadAttributes  = 0x0080
	winFileWriteAttributes = 0x0100
	winDeleteAccess        = 0x00010000
	winSynchronize         = 0x00100000
	winFileShareAll        = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
)

type fileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	_              uint32
}

func toAlwaysExtended(path string) string {
	clean := winfs.StripExtendedPrefix(path)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = filepath.Clean(abs)
	} else {
		clean = filepath.Clean(clean)
	}
	if strings.HasPrefix(clean, `\\?\`) {
		return clean
	}
	if strings.HasPrefix(clean, `\\`) && len(clean) > 2 && clean[2] != '\\' {
		return `\\?\UNC\` + clean[2:]
	}
	if len(clean) >= 3 && clean[1] == ':' && clean[2] == '\\' {
		return `\\?\` + clean
	}
	return clean
}

// CanonicalPath resolves an existing or partially non-existent Windows path through
// junctions, symlinks, and 8.3 names using winfs.ResolveExistingPath.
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
		if parent != "" && parent != full && name != "" && name != "." && name != `\` {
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
	p, err := windows.UTF16PtrFromString(toAlwaysExtended(path))
	if err != nil {
		return entryMeta{}, err
	}
	var data windows.Win32FileAttributeData
	if err := windows.GetFileAttributesEx(p, windows.GetFileExInfoStandard, (*byte)(unsafe.Pointer(&data))); err != nil {
		return entryMeta{}, err
	}
	size := (int64(data.FileSizeHigh) << 32) | int64(data.FileSizeLow)
	return entryMeta{
		isDir:     data.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
		isReparse: data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0,
		size:      size,
	}, nil
}

// IsReparsePoint reports whether path exists and carries FILE_ATTRIBUTE_REPARSE_POINT.
func IsReparsePoint(path string) (bool, error) {
	meta, err := lstatNoFollow(path)
	if err != nil {
		return false, err
	}
	return meta.isReparse, nil
}

// AssertNoReparseSegments walks every existing path component from the volume root
// and fails if any component is a reparse point or any ancestor is not a directory.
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

// DeleteTreeNoFollow recursively deletes targetPath using handle-pinned no-follow
// Win32 calls, refusing reparse points and paths escaping allowedParent.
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
	access := uint32(winFileListDirectory | winFileReadAttributes | winFileWriteAttributes | winDeleteAccess | winSynchronize)
	flags := uint32(windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT)
	ptr, err := windows.UTF16PtrFromString(toAlwaysExtended(entryPath))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(ptr, access, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		if winfs.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(h)

	id, err := winfs.InspectHandle(h)
	if err != nil {
		return err
	}
	if id.IsReparsePoint() {
		return fmt.Errorf("Refusing to traverse or remove reparse point: %s", entryPath)
	}
	finalPath, err := winfs.FinalPathByHandle(h)
	if err != nil {
		return err
	}
	finalPath = TrimPathEnd(finalPath)
	if allowedParentCanon != "" && !isStrictlyInsideWindows(finalPath, allowedParentCanon) {
		return fmt.Errorf("Refusing to remove path outside allowed parent: %s", finalPath)
	}
	if id.IsDir() {
		if beforeChildren != nil {
			beforeChildren(finalPath)
		}
		names, err := readDirNamesWindows(finalPath)
		if err != nil {
			return err
		}
		for _, name := range names {
			childPath := filepath.Join(finalPath, name)
			if err := deleteEntryNoFollow(childPath, allowedParentCanon, nil); err != nil {
				return err
			}
		}
	}
	return clearReadOnlyAndDelete(h, id.Attributes)
}

func readDirNamesWindows(dir string) ([]string, error) {
	pattern := toAlwaysExtended(dir)
	if !strings.HasSuffix(pattern, `\`) {
		pattern += `\`
	}
	pattern += "*"
	ptr, err := windows.UTF16PtrFromString(pattern)
	if err != nil {
		return nil, err
	}
	var data windows.Win32finddata
	h, err := windows.FindFirstFile(ptr, &data)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			return nil, nil
		}
		return nil, err
	}
	defer windows.FindClose(h)
	var names []string
	for {
		name := windows.UTF16ToString(data.FileName[:])
		if name != "." && name != ".." {
			names = append(names, name)
		}
		if err := windows.FindNextFile(h, &data); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return nil, err
		}
	}
	return names, nil
}

func isStrictlyInsideWindows(child, parent string) bool {
	prefix := strings.TrimRight(parent, `\`) + `\`
	return len(child) > len(prefix) && strings.EqualFold(child[:len(prefix)], prefix)
}

func clearReadOnlyAndDelete(h windows.Handle, attributes uint32) error {
	if attributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		newAttrs := attributes &^ windows.FILE_ATTRIBUTE_READONLY
		if newAttrs == 0 {
			newAttrs = windows.FILE_ATTRIBUTE_NORMAL
		}
		basic := fileBasicInfo{FileAttributes: newAttrs}
		if err := windows.SetFileInformationByHandle(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
			return err
		}
	}
	return winfs.MarkDeleteByHandle(h)
}

func moveDirRaw(src, dst string) error {
	srcPtr, err := windows.UTF16PtrFromString(toAlwaysExtended(src))
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(toAlwaysExtended(dst))
	if err != nil {
		return err
	}
	return windows.MoveFile(srcPtr, dstPtr)
}

func isRetryableMoveErr(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func copyFilePreserveAttrs(src, dst string) error {
	srcPtr, err := windows.UTF16PtrFromString(toAlwaysExtended(src))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(
		srcPtr,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return err
	}
	srcFile := os.NewFile(uintptr(h), src)
	defer srcFile.Close()

	id, err := winfs.InspectHandle(h)
	if err != nil {
		return err
	}
	if id.IsReparsePoint() {
		return fmt.Errorf("Copy source contains a reparse point: %s", src)
	}
	if id.IsDir() {
		return fmt.Errorf("Expected regular file copy source: %s", src)
	}

	dstFile, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dstFile, srcFile)
	closeErr := dstFile.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	if id.Attributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		dstPtr, err := windows.UTF16PtrFromString(toAlwaysExtended(dst))
		if err != nil {
			return err
		}
		curAttrs, err := windows.GetFileAttributes(dstPtr)
		if err != nil {
			return err
		}
		if err := windows.SetFileAttributes(dstPtr, curAttrs|windows.FILE_ATTRIBUTE_READONLY); err != nil {
			return err
		}
	}
	return nil
}

func openExclusiveLock(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(toAlwaysExtended(path))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}
