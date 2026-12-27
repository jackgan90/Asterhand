//go:build windows

package winfs

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RelativeOpenSpec configures a single NtCreateFile open relative to a pinned
// parent directory handle. OpenRelative always enforces OBJ_CASE_INSENSITIVE
// and FILE_OPEN_REPARSE_POINT so symlinks and junctions are never followed.
type RelativeOpenSpec struct {
	Access         uint32
	Share          uint32
	Disposition    uint32
	Options        uint32
	Attributes     uint32                       // Defaults to FILE_ATTRIBUTE_NORMAL when zero.
	CreateSecurity *windows.SECURITY_DESCRIPTOR // Applied only if NtCreateFile creates a new object.
}

// FileIdentity captures NTFS handle identity, size, link count, attributes,
// and last-write timestamp read directly from an open handle.
type FileIdentity struct {
	VolumeSerial   uint32
	FileIndexHigh  uint32
	FileIndexLow   uint32
	Size           int64
	NumberOfLinks  uint32
	Attributes     uint32
	LastWriteNanos int64
}

// SameFile reports whether id and other refer to the same NTFS file object.
func (id FileIdentity) SameFile(other FileIdentity) bool {
	return id.VolumeSerial == other.VolumeSerial &&
		id.FileIndexHigh == other.FileIndexHigh &&
		id.FileIndexLow == other.FileIndexLow
}

// IsReparsePoint reports whether the handle carries FILE_ATTRIBUTE_REPARSE_POINT.
func (id FileIdentity) IsReparsePoint() bool {
	return id.Attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// IsDir reports whether the handle carries FILE_ATTRIBUTE_DIRECTORY.
func (id FileIdentity) IsDir() bool {
	return id.Attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
}

// OpenRelative opens or creates a single path component directly beneath parent
// via NtCreateFile without traversing reparse points. NTStatus errors are
// converted to their corresponding Win32 errno.
func OpenRelative(parent windows.Handle, name string, spec RelativeOpenSpec) (windows.Handle, error) {
	un, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{
		RootDirectory:      parent,
		ObjectName:         un,
		Attributes:         windows.OBJ_CASE_INSENSITIVE,
		SecurityDescriptor: spec.CreateSecurity,
	}
	oa.Length = uint32(unsafe.Sizeof(oa))
	attrs := spec.Attributes
	if attrs == 0 {
		attrs = windows.FILE_ATTRIBUTE_NORMAL
	}
	options := spec.Options | windows.FILE_OPEN_REPARSE_POINT
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	if err := windows.NtCreateFile(&handle, spec.Access, &oa, &status, nil, attrs, spec.Share, spec.Disposition, options, 0, 0); err != nil {
		if st, ok := err.(windows.NTStatus); ok {
			return 0, st.Errno()
		}
		return 0, err
	}
	return handle, nil
}

// InspectHandle reads ByHandleFileInformation from an open handle.
func InspectHandle(h windows.Handle) (FileIdentity, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return FileIdentity{}, err
	}
	return FileIdentity{
		VolumeSerial:   info.VolumeSerialNumber,
		FileIndexHigh:  info.FileIndexHigh,
		FileIndexLow:   info.FileIndexLow,
		Size:           (int64(info.FileSizeHigh) << 32) | int64(info.FileSizeLow),
		NumberOfLinks:  info.NumberOfLinks,
		Attributes:     info.FileAttributes,
		LastWriteNanos: info.LastWriteTime.Nanoseconds(),
	}, nil
}

// SplitDrivePath validates that fullPath sits on a local drive volume (e.g. C:\)
// without parent traversal segments, returning the drive root (e.g. C:\) and
// its clean relative path components.
func SplitDrivePath(fullPath string) (string, []string, error) {
	clean := filepath.Clean(fullPath)
	vol := filepath.VolumeName(clean)
	if len(vol) != 2 || vol[1] != ':' {
		return "", nil, ErrUnsupportedVolume
	}
	root := vol + `\`
	rel := strings.TrimPrefix(clean, root)
	var parts []string
	if rel != "" && rel != "." {
		for _, seg := range strings.Split(rel, string(filepath.Separator)) {
			if seg == "" || seg == "." {
				continue
			}
			if seg == ".." {
				return "", nil, ErrParentTraversal
			}
			parts = append(parts, seg)
		}
	}
	return root, parts, nil
}

// OpenRootDir opens a local drive root (such as C:\) without following reparse
// points and confirms it is a non-reparse directory.
func OpenRootDir(root string, access, share uint32) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(`\\?\` + StripExtendedPrefix(root))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		access|windows.FILE_READ_ATTRIBUTES,
		share,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return nil, err
	}
	id, err := InspectHandle(h)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	if id.IsReparsePoint() {
		_ = windows.CloseHandle(h)
		return nil, ErrReparsePoint
	}
	if !id.IsDir() {
		_ = windows.CloseHandle(h)
		return nil, ErrNotDirectory
	}
	return os.NewFile(uintptr(h), root), nil
}

// PinDirChain opens every directory component from the local drive root through
// fullDir without following reparse points, returning the pinned handle chain
// from root to leaf. On failure all opened handles are closed.
func PinDirChain(fullDir string, access, share uint32) ([]*os.File, error) {
	root, parts, err := SplitDrivePath(fullDir)
	if err != nil {
		return nil, err
	}
	rootFile, err := OpenRootDir(root, access, share)
	if err != nil {
		return nil, err
	}
	parents := make([]*os.File, 0, len(parts)+1)
	parents = append(parents, rootFile)
	childSpec := RelativeOpenSpec{
		Access:      access | windows.SYNCHRONIZE,
		Share:       share,
		Disposition: windows.FILE_OPEN,
		Options:     windows.FILE_DIRECTORY_FILE | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_OPEN_FOR_BACKUP_INTENT,
	}
	for _, seg := range parts {
		parent := parents[len(parents)-1]
		h, err := OpenRelative(windows.Handle(parent.Fd()), seg, childSpec)
		if err != nil {
			CloseFiles(parents)
			return nil, err
		}
		id, err := InspectHandle(h)
		if err != nil {
			_ = windows.CloseHandle(h)
			CloseFiles(parents)
			return nil, err
		}
		if id.IsReparsePoint() {
			_ = windows.CloseHandle(h)
			CloseFiles(parents)
			return nil, ErrReparsePoint
		}
		if !id.IsDir() {
			_ = windows.CloseHandle(h)
			CloseFiles(parents)
			return nil, ErrNotDirectory
		}
		parents = append(parents, os.NewFile(uintptr(h), filepath.Join(parent.Name(), seg)))
	}
	return parents, nil
}

// CloseFiles closes a pinned handle slice in reverse order (leaf to root).
func CloseFiles(files []*os.File) {
	for i := len(files) - 1; i >= 0; i-- {
		if files[i] != nil {
			_ = files[i].Close()
		}
	}
}

// MarkDeleteByHandle marks an open handle for deletion upon handle close using
// FileDispositionInfo. The handle must have been opened with DELETE access.
func MarkDeleteByHandle(h windows.Handle) error {
	flag := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &flag, 1)
}
