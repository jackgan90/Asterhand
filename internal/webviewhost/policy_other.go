//go:build !windows

package webviewhost

// Surface is a minimal cross-platform placeholder so role interfaces compile
// on non-Windows targets.
type Surface struct{}

// ComRef is a cross-platform placeholder for COM interface pointers.
type ComRef struct{}

// CheckRuntimePolicy is a no-op on non-Windows targets.
func CheckRuntimePolicy() error { return nil }
