//go:build windows

package exec

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

func hasReparseAttribute(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	if sys, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return sys.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	}
	return false
}
