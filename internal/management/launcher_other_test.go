//go:build !windows

package management

import (
	"errors"
	"testing"

	"github.com/jackgan90/Asterhand/internal/activation"
)

func TestDesktopUnavailable(t *testing.T) {
	m := New(Options{Home: t.TempDir()})
	defer m.Close()
	if err := m.Open(activation.Target{}); !errors.Is(err, ErrDesktopUnavailable) || m.State() != Stopped {
		t.Fatalf("Open returned %v in state %v", err, m.State())
	}
}
