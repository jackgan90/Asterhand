//go:build windows

package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	hostReadShare    = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	hostOfflineAttrs = 0x1000 | 0x400000 // OFFLINE | RECALL_ON_DATA_ACCESS
)

func localHostAbsolute(name string) bool { return hasLocalDrive(name) }

func (b hostReadBoundary) open(abs, expectedKey, subtreeRootKey string, mode hostOpenMode) (*os.File, os.FileInfo, error) {
	if !localHostAbsolute(abs) || b.isProtected(abs) {
		return nil, nil, fail("sensitive_path_denied")
	}
	name, err := windows.UTF16PtrFromString(extendedPath(filepath.Clean(abs)))
	if err != nil {
		return nil, nil, fail("invalid_path")
	}
	access := uint32(windows.GENERIC_READ)
	if mode == hostReadStat {
		access = windows.FILE_READ_ATTRIBUTES
	}
	h, err := windows.CreateFile(name, access, hostReadShare, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, fail("not_found")
		}
		return nil, nil, err
	}
	final, err := finalHandlePath(h)
	if err == nil {
		err = b.checkFinal(strings.TrimPrefix(final, "\\\\?\\"), expectedKey, subtreeRootKey)
	}
	if err != nil {
		windows.CloseHandle(h)
		return nil, nil, err
	}
	f := os.NewFile(uintptr(h), abs)
	info, err := f.Stat()
	if err == nil {
		info = normalizeHostCloudInfo(h, info)
		switch {
		case mode == hostReadDir && !info.IsDir():
			err = fail("invalid_directory")
		case !info.Mode().IsRegular() && (mode == hostReadFile || !info.IsDir()):
			err = fail("not_file")
		}
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

func hostOffline(info os.FileInfo) bool {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && data.FileAttributes&hostOfflineAttrs != 0
}

// Windows Cloud Files tags are reparse points without name substitution.
func hostCloudTag(tag uint32) bool { return tag&0xffff0fff == 0x9000001a }

func hostCloudEntry(abs string) bool {
	name, err := windows.UTF16PtrFromString(extendedPath(filepath.Clean(abs)))
	if err != nil {
		return false
	}
	var data windows.Win32finddata
	h, err := windows.FindFirstFile(name, &data)
	if err != nil {
		return false
	}
	windows.FindClose(h)
	return hostCloudTag(data.Reserved0)
}

type hostCloudInfo struct{ os.FileInfo }

func (info hostCloudInfo) Mode() os.FileMode { return info.FileInfo.Mode() &^ os.ModeIrregular }

func normalizeHostCloudInfo(h windows.Handle, info os.FileInfo) os.FileInfo {
	if info.Mode()&os.ModeIrregular != 0 {
		var attributes struct{ flags, tag uint32 }
		if err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&attributes)), uint32(unsafe.Sizeof(attributes))); err == nil && hostCloudTag(attributes.tag) {
			return hostCloudInfo{info}
		}
	}
	return info
}
