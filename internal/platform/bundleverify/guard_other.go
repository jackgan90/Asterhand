//go:build !windows

package bundleverify

import "os"

func openGuard(path string) (*os.File, error) { return os.Open(path) }
