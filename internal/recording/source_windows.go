//go:build windows

package recording

import (
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"golang.org/x/sys/windows"
)

// OpenSource opens a finalized recording take strictly relative to home without
// traversing reparse points or allowing hard links/concurrent writers.
func OpenSource(home, take, format string) (*os.File, int64, error) {
	if !hostipc.ValidRecordingTake(take) || (format != "mp4" && format != "gif") || !filepath.IsAbs(home) {
		return nil, 0, os.ErrInvalid
	}
	root, err := os.Open(home)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	parent := windows.Handle(root.Fd())
	for _, name := range []string{CacheDir, take} {
		dir, _, err := openChild(parent, name, true)
		if err != nil {
			return nil, 0, err
		}
		defer windows.CloseHandle(dir)
		parent = dir
	}
	name := "recording." + format
	handle, id, err := openChild(parent, name, false)
	if err != nil {
		return nil, 0, err
	}
	if id.NumberOfLinks != 1 || id.Size <= 0 {
		windows.CloseHandle(handle)
		return nil, 0, os.ErrInvalid
	}
	return os.NewFile(uintptr(handle), filepath.Join(home, CacheDir, take, name)), id.Size, nil
}

// Look up each component relative to its pinned parent. Reject junctions and
// symlinks on the handle itself, without a second absolute path lookup.
func openChild(parent windows.Handle, name string, directory bool) (windows.Handle, winfs.FileIdentity, error) {
	access, share, kind := uint32(windows.GENERIC_READ), uint32(windows.FILE_SHARE_READ), uint32(windows.FILE_NON_DIRECTORY_FILE)
	if directory {
		access = windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES
		share |= windows.FILE_SHARE_WRITE
		kind = windows.FILE_DIRECTORY_FILE
	}
	handle, err := winfs.OpenRelative(parent, name, winfs.RelativeOpenSpec{
		Access:      access | windows.SYNCHRONIZE,
		Share:       share,
		Disposition: windows.FILE_OPEN,
		Options:     kind | windows.FILE_SYNCHRONOUS_IO_NONALERT,
	})
	if err != nil {
		return 0, winfs.FileIdentity{}, err
	}
	id, err := winfs.InspectHandle(handle)
	if err != nil || id.IsReparsePoint() {
		windows.CloseHandle(handle)
		if err == nil {
			err = os.ErrInvalid
		}
		return 0, winfs.FileIdentity{}, err
	}
	return handle, id, nil
}
