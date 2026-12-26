//go:build !windows

package chatmedia

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func decoderEnvironment() []string {
	var env []string
	for _, key := range []string{"PATH", "TMPDIR"} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	env = append(env, "GOMEMLIMIT=768MiB", "GOGC=50")
	return env
}

func invokeDecoderProcess(ctx context.Context, binPath string, guard *os.File, reqBytes []byte) ([]byte, error) {
	closeGuard := func() {
		if guard != nil {
			_ = guard.Close()
			guard = nil
		}
	}
	defer closeGuard()

	cmd := exec.CommandContext(ctx, binPath)
	cmd.Dir = filepath.Dir(binPath)
	cmd.Env = decoderEnvironment()
	cmd.Stdin = bytes.NewReader(reqBytes)
	cmd.WaitDelay = 5 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	closeGuard()
	out, readErr := io.ReadAll(io.LimitReader(stdout, decoderMaxResponseBytes+1))
	waitErr := cmd.Wait()
	if waitErr != nil {
		return out, waitErr
	}
	return out, readErr
}
