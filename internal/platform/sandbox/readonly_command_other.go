//go:build !windows

package sandbox

import "context"

// RunReadOnlyCommand is currently implemented on Windows using WRITE_RESTRICTED
// tokens. Other platforms explicitly reject execution rather than running unsandboxed.
func RunReadOnlyCommand(_ context.Context, _ ReadOnlyCommandSpec) (ReadOnlyCommandResult, error) {
	return ReadOnlyCommandResult{}, fail("unsupported")
}
