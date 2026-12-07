//go:build !windows

package workspace

import (
	"os"
	"path/filepath"
	"strings"
)

func localHostAbsolute(name string) bool {
	return filepath.IsAbs(name) && !strings.HasPrefix(name, "//")
}

func (hostReadBoundary) open(string, string, string, hostOpenMode) (*os.File, os.FileInfo, error) {
	return nil, nil, fail("unsupported_platform")
}

func hostOffline(os.FileInfo) bool { return false }
func hostCloudEntry(string) bool   { return false }
