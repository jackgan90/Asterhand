//go:build windows

package workers

import (
	"bytes"
	"context"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type codexSandboxProbeKey struct {
	path    string
	size    int64
	modUnix int64
}

var (
	codexSandboxProbeMu    sync.Mutex
	codexSandboxProbeCache = map[codexSandboxProbeKey][]string{}
)

// codexWindowsSandboxArgs chooses a Windows sandbox backend compatible with
// Asterhand's non-elevated OrdinaryToken. Prefer MXC (matching Codex Desktop)
// when supported by the installed codex CLI; otherwise fall back to unelevated
// restricted-token mode so user config.toml `[windows] sandbox = "elevated"`
// never spawns codex-windows-sandbox-setup.exe or hits global setup mutex ACLs.
func codexWindowsSandboxArgsForMode(accessMode, executable string) []string {
	if accessMode != harnesses.AccessReadOnly {
		return nil
	}
	return codexWindowsSandboxArgs(executable)
}

func codexWindowsSandboxArgs(executable string) []string {
	exe := strings.TrimSpace(executable)
	if exe == "" {
		return nil
	}
	key, ok := codexExecutableFingerprint(exe)
	if ok {
		codexSandboxProbeMu.Lock()
		cached, hit := codexSandboxProbeCache[key]
		codexSandboxProbeMu.Unlock()
		if hit {
			return append([]string(nil), cached...)
		}
	}

	args := probeCodexWindowsSandboxArgs(exe)
	if ok {
		codexSandboxProbeMu.Lock()
		if len(codexSandboxProbeCache) >= 16 {
			clear(codexSandboxProbeCache)
		}
		codexSandboxProbeCache[key] = append([]string(nil), args...)
		codexSandboxProbeMu.Unlock()
	}
	return args
}

func codexExecutableFingerprint(exe string) (codexSandboxProbeKey, bool) {
	info, err := os.Stat(exe)
	if err != nil || info.IsDir() {
		return codexSandboxProbeKey{}, false
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		abs = exe
	}
	return codexSandboxProbeKey{
		path:    strings.ToLower(abs),
		size:    info.Size(),
		modUnix: info.ModTime().UnixNano(),
	}, true
}

func probeCodexWindowsSandboxArgs(exe string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	workdir := os.TempDir()
	proc, err := spawnManagedProcess(exe, []string{"features", "list"}, workdir, sanitizedWorkerEnv())
	if err != nil {
		return []string{"-c", `windows.sandbox="unelevated"`}
	}
	defer func() { _ = proc.Kill() }()
	_ = proc.Stdin().Close()

	var out bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		buf := make([]byte, 4096)
		for out.Len() < 64<<10 {
			n, rErr := proc.Stdout().Read(buf)
			if n > 0 {
				out.Write(buf[:n])
			}
			if rErr != nil {
				break
			}
		}
	}()
	go func() {
		defer wg.Done()
		buf := make([]byte, 4096)
		for {
			if _, rErr := proc.Stderr().Read(buf); rErr != nil {
				break
			}
		}
	}()

	select {
	case <-proc.Done():
	case <-ctx.Done():
		_ = proc.Kill()
	}
	_ = proc.Kill()
	wg.Wait()

	return codexSandboxArgsForFeatures(out.String())
}

func codexSandboxArgsForFeatures(output string) []string {
	if codexFeaturesOutputSupportsPreferMXC(output) {
		return []string{"--enable", "prefer_mxc", "-c", `windows.sandbox="unelevated"`}
	}
	return []string{"-c", `windows.sandbox="unelevated"`}
}

func codexFeaturesOutputSupportsPreferMXC(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "prefer_mxc" && !strings.EqualFold(fields[1], "removed") {
			return true
		}
	}
	return false
}
