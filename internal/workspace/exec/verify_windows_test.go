//go:build windows

package exec

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"golang.org/x/sys/windows"
)

func TestPowerShellScriptLock(t *testing.T) {
	ws := t.TempDir()
	m := &Manager{tempRoot: t.TempDir()}
	script := filepath.Join(t.TempDir(), "external job.ps1")
	original := []byte("Write-Output 'verified-original'\r\n")
	for _, tc := range []struct{ flag, argument string }{
		{"-File", script},
		{"-Command", "& '" + strings.ReplaceAll(script, "'", "''") + "'"},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			if err := os.WriteFile(script, original, 0o600); err != nil {
				t.Fatal(err)
			}
			command := windows.ComposeCommandLine([]string{"powershell", tc.flag, tc.argument})
			hashes, _, locks, err := m.verifyAndLockCandidates(ws, command, ws, "", true, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { closeLockedHandles(locks) }()
			if len(locks) != 1 || len(hashes) != 1 {
				t.Fatalf("expected one locked and verified script, got %d locks and %d hashes", len(locks), len(hashes))
			}
			for path, hash := range hashes {
				if !pathsEqualOS(path, sandbox.ResolveRealishPath(script)) || hash != fmt.Sprintf("%x", sha256.Sum256(original)) {
					t.Fatalf("unexpected verified script %q with hash %s", path, hash)
				}
			}
			if err := os.WriteFile(script, []byte("changed"), 0o600); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				t.Fatalf("expected sharing violation while locked, got %v", err)
			}

			// Run the actual host once, with the same arguments the verifier saw.
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", tc.flag, tc.argument)
			cmd.Dir = ws
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
			out, err := cmd.CombinedOutput()
			if err != nil || strings.TrimSpace(string(out)) != "verified-original" {
				t.Fatalf("locked script execution: %v (context %v), output %q", err, ctx.Err(), out)
			}
			closeLockedHandles(locks)
			locks = nil
			if err := os.WriteFile(script, []byte("changed"), 0o600); err != nil {
				t.Fatalf("script still locked after exit: %v", err)
			}
		})
	}
}
