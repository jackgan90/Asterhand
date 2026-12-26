//go:build !windows

package exec

import "os"

func hasReparseAttribute(os.FileInfo) bool { return false }
