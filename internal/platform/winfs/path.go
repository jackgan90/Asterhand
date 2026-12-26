// Package winfs provides small, composable Windows filesystem primitives:
// extended-length path normalization, canonical handle path resolution,
// non-reparse NtCreateFile relative opening, directory chain pinning,
// handle-based file identity inspection, and atomic file replacement.
package winfs

import (
	"errors"
	"strings"
)

// LongPathThreshold is the Windows path length threshold at which standard
// Win32 file and directory APIs require an extended-length prefix (\\?\ or \\?\UNC\).
const LongPathThreshold = 248

var (
	// ErrPathTooLong indicates that a resolved kernel path exceeded the Win32 UTF-16 limit.
	ErrPathTooLong = errors.New("winfs: path too long")
	// ErrReparsePoint indicates that a handle resolved to a symlink, junction, or other reparse point.
	ErrReparsePoint = errors.New("winfs: reparse point rejected")
	// ErrNotDirectory indicates that an expected directory handle resolved to a non-directory entry.
	ErrNotDirectory = errors.New("winfs: expected directory")
	// ErrUnsupportedVolume indicates that a path lacks a local drive volume (e.g. C:\).
	ErrUnsupportedVolume = errors.New("winfs: unsupported path volume")
	// ErrParentTraversal indicates that a path contains a forbidden ".." traversal segment.
	ErrParentTraversal = errors.New("winfs: parent traversal is forbidden")
)

// StripExtendedPrefix removes Windows \\?\ and \\?\UNC\ extended-length
// prefixes, restoring UNC paths to standard \\server\share form.
func StripExtendedPrefix(path string) string {
	if strings.HasPrefix(path, `\\?\UNC\`) {
		return `\\` + strings.TrimPrefix(path, `\\?\UNC\`)
	}
	return strings.TrimPrefix(path, `\\?\`)
}

// ToExtendedPath prepends a Windows extended-length prefix (\\?\ or \\?\UNC\)
// when len(path) >= LongPathThreshold and path is an absolute local drive or
// UNC path without an existing device/extended prefix.
func ToExtendedPath(path string) string {
	if len(path) < LongPathThreshold {
		return path
	}
	if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) {
		return path
	}
	if len(path) >= 3 && isASCIIAlpha(path[0]) && path[1] == ':' && path[2] == '\\' {
		return `\\?\` + path
	}
	if strings.HasPrefix(path, `\\`) && len(path) > 2 && path[2] != '\\' {
		return `\\?\UNC\` + path[2:]
	}
	return path
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}
