//go:build !windows

package activation

import "testing"

func TestDesktopUnsupported(t *testing.T) {
	if l, err := Listen(t.TempDir(), func(Target) error { return nil }); err != ErrUnsupported || l != nil {
		t.Fatalf("Listen returned %v, %v", l, err)
	}
	if err := Activate(t.TempDir(), Target{}); err != ErrUnsupported {
		t.Fatalf("Activate returned %v", err)
	}
}
