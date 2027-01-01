//go:build windows

package activation

import (
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func TestActivationIsolatedByHome(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	targets := make(chan Target, 2)
	first, err := Listen(a, func(target Target) error {
		targets <- target
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { first.Close() })
	second, err := Listen(b, func(Target) error { return ErrUnavailable })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close() })
	if duplicate, err := Listen(a, func(Target) error { return nil }); err == nil {
		duplicate.Close()
		t.Fatal("duplicate activation listener")
	}
	for _, target := range []Target{{View: "settings", CommandID: "abcdef_123456789"}, {}} {
		if err := Activate(filepath.Join(a, "."), target); err != nil {
			t.Fatal(err)
		}
		if got := <-targets; got != target {
			t.Fatalf("got %v want %v", got, target)
		}
	}
	if err := Activate(b, Target{}); err != ErrUnavailable {
		t.Fatalf("activation error for second home = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Listen(a, func(Target) error { return nil })
	if err != nil {
		t.Fatalf("home pipe not released: %v", err)
	}
	reopened.Close()
}

func TestPipeRejectsNonNavigationTraffic(t *testing.T) {
	home := t.TempDir()
	var calls atomic.Int32
	server, err := Listen(home, func(Target) error {
		calls.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	name, err := pipeName(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"view":"settings","op":"node.stop"}`, `{"view":"commands","command_id":"../x"}`, "null", "{}{}"} {
		t.Run(raw, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			conn, err := winio.DialPipeContext(ctx, name)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			deadline, _ := ctx.Deadline()
			if err := conn.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(conn, raw+"\n"); err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(conn)
			if err != nil || len(b) != 0 || calls.Load() != 0 {
				t.Fatalf("invalid activation reached callback or received response: %d %x %v", calls.Load(), b, err)
			}
		})
	}
}

func TestActivationPipeGrantsOnlyCurrentUser(t *testing.T) {
	home := t.TempDir()
	server, err := Listen(home, func(Target) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	name, err := pipeName(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := winio.DialPipeContext(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	handle := windows.Handle(conn.(interface{ Fd() uintptr }).Fd())
	sd, err := windows.GetSecurityInfo(handle, windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		t.Fatalf("expected one explicit grant: %v", err)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !user.User.Sid.Equals((*windows.SID)(unsafe.Pointer(&ace.SidStart))) {
		t.Fatal("activation pipe grants another identity")
	}
}

func TestActivationAcrossHomeJunction(t *testing.T) {
	home, alias := t.TempDir(), filepath.Join(t.TempDir(), "alias")
	if output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", alias, home).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, output)
	}
	for _, pair := range [][2]string{{home, alias}, {alias, home}} {
		var calls atomic.Int32
		server, err := Listen(pair[0], func(Target) error {
			calls.Add(1)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		err = Activate(pair[1], Target{})
		if closeErr := server.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || calls.Load() != 1 {
			t.Fatalf("junction activation count=%d: %v", calls.Load(), err)
		}
	}
}
