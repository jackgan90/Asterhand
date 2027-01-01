//go:build !windows

package activation

import "io"

// A native Unix launcher can implement the same API over a per-user 0600
// domain socket. No listener is created on unsupported desktop platforms.
func Listen(home string, handle func(Target) error) (io.Closer, error) {
	return nil, ErrUnsupported
}

func Activate(home string, target Target) error {
	return ErrUnsupported
}
