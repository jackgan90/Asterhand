//go:build windows

package executor

import (
	"os"
	"syscall"
)

func isReparsePoint(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	sys, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok || sys == nil {
		return false
	}
	return sys.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
