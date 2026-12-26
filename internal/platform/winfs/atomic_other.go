//go:build !windows

package winfs

import "os"

func replaceFile(from, to string, _ ReplaceMode) error {
	return os.Rename(from, to)
}
