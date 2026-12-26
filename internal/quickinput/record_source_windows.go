//go:build windows

package quickinput

import (
	"os"
	"path/filepath"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"golang.org/x/sys/windows"
)

// The recorder keeps a read handle from finalization until the preview closes.
// The node opens a second handle for a confirmed send. Neither permits another
// writer or replacement while the user is deciding where to send this take.
func openRecordingSource(home, take, format string) (*os.File, int64, error) {
	if !hostipc.ValidRecordingTake(take) || (format != "mp4" && format != "gif") || !filepath.IsAbs(home) {
		return nil, 0, os.ErrInvalid
	}
	root, err := os.Open(home)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	parent := windows.Handle(root.Fd())
	for _, name := range []string{recordingCache, take} {
		dir, _, err := openRecordingChild(parent, name, true)
		if err != nil {
			return nil, 0, err
		}
		defer windows.CloseHandle(dir)
		parent = dir
	}
	name := "recording." + format
	handle, info, err := openRecordingChild(parent, name, false)
	if err != nil {
		return nil, 0, err
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	if info.NumberOfLinks != 1 || size <= 0 {
		windows.CloseHandle(handle)
		return nil, 0, os.ErrInvalid
	}
	return os.NewFile(uintptr(handle), filepath.Join(home, recordingCache, take, name)), size, nil
}

// Look up each component relative to its pinned parent. Reject junctions and
// symlinks on the handle itself, without a second absolute path lookup.
func openRecordingChild(parent windows.Handle, name string, directory bool) (windows.Handle, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	part, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, info, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: part, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	access, share, kind := uint32(windows.GENERIC_READ), uint32(windows.FILE_SHARE_READ), uint32(windows.FILE_NON_DIRECTORY_FILE)
	if directory {
		access = windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES
		share |= windows.FILE_SHARE_WRITE
		kind = windows.FILE_DIRECTORY_FILE
	}
	options := kind | windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	if err := windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE, &oa, &status, nil, windows.FILE_ATTRIBUTE_NORMAL, share, windows.FILE_OPEN, options, 0, 0); err != nil {
		return 0, info, err
	}
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		windows.CloseHandle(handle)
		if err == nil {
			err = os.ErrInvalid
		}
		return 0, info, err
	}
	return handle, info, nil
}
