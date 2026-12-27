//go:build windows

package launch

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

func TestInstallerLauncherMutexInterop(t *testing.T) {
	installer, err := filepath.Abs(filepath.Join("..", "..", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range []string{"powershell.exe", "pwsh.exe"} {
		t.Run(shell, func(t *testing.T) {
			program, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("PowerShell host unavailable: %s", shell)
			}
			helper := startInstallerMutexHelper(t, program, installer)
			cases := []struct {
				name     string
				junction bool
			}{
				{"ASCII-Data", false}, {"中文 空格-data", false},
				{"unicode-İ-data", false}, {"unicode-𐐀-data", false},
				{"junction-İ-data", true},
			}
			for _, test := range cases {
				t.Run(test.name, func(t *testing.T) {
					home := filepath.Join(t.TempDir(), test.name)
					if err := os.Mkdir(home, 0700); err != nil {
						t.Fatal(err)
					}
					home, err := canonicalPath(home)
					if err != nil {
						t.Fatal(err)
					}
					helper.acquire(t, home, test.junction)
					ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
					defer cancel()
					unlock, err := acquireLaunchLock(ctx, home)
					if err == nil {
						unlock()
						t.Error("launcher acquired lock while installer held the same data directory")
					} else if key, _, _ := i18n.ErrorDetails(err); key != "err.launch.mutex_busy" || ctx.Err() != context.DeadlineExceeded {
						t.Errorf("expected contention on installer lock, got %v (context: %v)", err, ctx.Err())
					}
					helper.send(t, "release")
					helper.expect(t, "released")
					ctx, cancel = context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					unlock, err = acquireLaunchLock(ctx, home)
					if err != nil {
						t.Fatal(err)
					}
					unlock()
				})
			}
		})
	}
}

// One host per PowerShell version. Only the parsed functions and native type
// are shared. Each request creates, owns and disposes its mutex on this thread.
const installerMutexScript = `param([string]$Installer)
$ErrorActionPreference = 'Stop'
[Console]::WriteLine('started')
$tokens = $null; $errors = $null
$ast = [Management.Automation.Language.Parser]::ParseFile($Installer, [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw 'Installer syntax is invalid' }
foreach ($name in @('Initialize-InstallNative', 'Get-InstallMutexName', 'Get-LaunchMutexName')) {
    $fn = $ast.Find({param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $name}, $true)
    if (-not $fn) { throw "Missing installer function: $name" }
    . ([scriptblock]::Create($fn.Extent.Text))
}
[Console]::WriteLine('parsed')
Initialize-InstallNative
[Console]::WriteLine('compiled')
while ($null -ne ($line = [Console]::In.ReadLine())) {
    if ($line -notmatch '^([01]) (.+)$') { throw 'Invalid mutex request' }
    $junction = $Matches[1] -eq '1'
    $data = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($Matches[2]))
    $alias = $null
    if ($junction) {
        $alias = Join-Path ([IO.Path]::GetDirectoryName($data)) 'install-alias'
        New-Item -ItemType Junction -Path $alias -Target $data | Out-Null
        $data = $alias
    }
    try {
        $mutex = New-Object Threading.Mutex($false, (Get-LaunchMutexName $data))
        try {
            if (-not $mutex.WaitOne(1000)) { throw 'Isolated installer mutex is already held' }
            try {
                [Console]::WriteLine('locked')
                if ([Console]::In.ReadLine() -ne 'release') { throw 'Expected release' }
            } finally { $mutex.ReleaseMutex() }
        } finally { $mutex.Dispose() }
    } finally {
        if ($alias) { Remove-Item -LiteralPath $alias -Force }
    }
    [Console]::WriteLine('released')
}
`

type installerMutexHelper struct {
	input  io.WriteCloser
	output *bufio.Scanner
	cancel context.CancelFunc
}

func startInstallerMutexHelper(t *testing.T, shell, installer string) *installerMutexHelper {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hold-installer-mutex.ps1")
	if err := os.WriteFile(path, []byte(installerMutexScript), 0600); err != nil {
		t.Fatal(err)
	}
	// Keep the original aggregate ceiling of five 20-second cases per host.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	cmd := exec.CommandContext(ctx, shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path, "-Installer", installer)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.WaitDelay = 2 * time.Second
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		stop := time.AfterFunc(5*time.Second, cancel)
		err := cmd.Wait()
		stop.Stop()
		ctxErr := ctx.Err()
		cancel()
		if err != nil || ctxErr != nil {
			t.Errorf("installer lock helper exit: %v context=%v stderr=%s", err, ctxErr, stderr.String())
		}
	})
	h := &installerMutexHelper{input: stdin, output: bufio.NewScanner(stdout), cancel: cancel}
	for _, stage := range []string{"started", "parsed", "compiled"} {
		h.expect(t, stage)
	}
	return h
}

func (h *installerMutexHelper) expect(t *testing.T, stage string) {
	t.Helper()
	start := time.Now()
	timer := time.AfterFunc(20*time.Second, h.cancel)
	ok := h.output.Scan()
	if !timer.Stop() {
		t.Fatalf("installer helper timed out waiting for %q after %s", stage, time.Since(start))
	}
	if !ok || h.output.Text() != stage {
		h.cancel()
		t.Fatalf("installer helper expected %q after %s, got %q (read error: %v)", stage, time.Since(start), h.output.Text(), h.output.Err())
	}
	t.Logf("installer helper %s in %s", stage, time.Since(start))
}

func (h *installerMutexHelper) send(t *testing.T, line string) {
	t.Helper()
	if _, err := fmt.Fprintln(h.input, line); err != nil {
		t.Fatalf("writing installer helper request: %v", err)
	}
}

func (h *installerMutexHelper) acquire(t *testing.T, home string, junction bool) {
	t.Helper()
	// The two hosts can use different console encodings. Keep the wire ASCII.
	flag := "0"
	if junction {
		flag = "1"
	}
	h.send(t, flag+" "+base64.StdEncoding.EncodeToString([]byte(home)))
	h.expect(t, "locked")
}
