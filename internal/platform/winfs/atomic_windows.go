//go:build windows

package winfs

import (
	"os"

	"golang.org/x/sys/windows"
)

func replaceFile(from, to string, mode ReplaceMode) error {
	if mode != ReplaceWriteThrough {
		return os.Rename(from, to)
	}
	source, err := windows.UTF16PtrFromString(ToExtendedPath(from))
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(ToExtendedPath(to))
	if err != nil {
		return err
	}
	return windows.MoveFileEx(source, target, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
