//go:build !windows

package executor

import "os"

func isReparsePoint(os.FileInfo) bool { return false }
