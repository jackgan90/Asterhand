//go:build !windows

// Package winacl provides low-level Windows DACL inspection and modification
// primitives. On non-Windows platforms this package compiles as a stub.
package winacl

// Supported reports whether Windows ACL operations are available on this host.
func Supported() bool { return false }
