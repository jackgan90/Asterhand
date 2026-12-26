//go:build windows

package chatmedia

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"golang.org/x/sys/windows"
)

type stdPipes struct {
	stdinRead, stdinWrite   *os.File
	stdoutRead, stdoutWrite *os.File
	stderrRead, stderrWrite *os.File
}

func openStdPipes() (*stdPipes, error) {
	p := &stdPipes{}
	var err error
	if p.stdinRead, p.stdinWrite, err = os.Pipe(); err != nil {
		return nil, err
	}
	if p.stdoutRead, p.stdoutWrite, err = os.Pipe(); err != nil {
		p.closeAll()
		return nil, err
	}
	if p.stderrRead, p.stderrWrite, err = os.Pipe(); err != nil {
		p.closeAll()
		return nil, err
	}
	return p, nil
}

func (p *stdPipes) closeChildEnds() {
	for _, f := range []*os.File{p.stdinRead, p.stdoutWrite, p.stderrWrite} {
		if f != nil {
			_ = f.Close()
		}
	}
}

func (p *stdPipes) closeParentEnds() {
	for _, f := range []*os.File{p.stdinWrite, p.stdoutRead, p.stderrRead} {
		if f != nil {
			_ = f.Close()
		}
	}
}

func (p *stdPipes) closeAll() {
	p.closeChildEnds()
	p.closeParentEnds()
}

func decoderEnvironment() []string {
	var env []string
	for _, key := range []string{"SystemRoot", "WINDIR", "TEMP", "TMP"} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	env = append(env, "GOMEMLIMIT=768MiB", "GOGC=50")
	return env
}

func closeGuardOnce(guard **os.File) {
	if guard != nil && *guard != nil {
		_ = (*guard).Close()
		*guard = nil
	}
}

func invokeDecoderProcess(ctx context.Context, binPath string, guard *os.File, reqBytes []byte) ([]byte, error) {
	defer closeGuardOnce(&guard)

	job, err := userprocess.NewMemoryBoundedJob("", decoderProcessMemoryLimit, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = userprocess.TerminateAndWaitJob(job, 1, 5*time.Second, 15*time.Millisecond)
		_ = windows.CloseHandle(job)
	}()

	pipes, err := openStdPipes()
	if err != nil {
		return nil, err
	}
	res, spawnErr := userprocess.SpawnAttachedJob(userprocess.SpawnConfig{
		Job:         job,
		Executable:  binPath,
		CommandLine: windows.ComposeCommandLine([]string{binPath}),
		WorkingDir:  filepath.Dir(binPath),
		Environment: decoderEnvironment(),
		Stdin:       windows.Handle(pipes.stdinRead.Fd()),
		Stdout:      windows.Handle(pipes.stdoutWrite.Fd()),
		Stderr:      windows.Handle(pipes.stderrWrite.Fd()),
	})
	runtime.KeepAlive(pipes)
	// Release verification read-guard and child pipe ends as soon as CreateProcess completes.
	closeGuardOnce(&guard)
	pipes.closeChildEnds()

	if res.Process != 0 {
		defer windows.CloseHandle(res.Process)
	}
	if spawnErr != nil {
		pipes.closeParentEnds()
		return nil, spawnErr
	}
	return waitDecoderProcess(ctx, job, res.Process, pipes, reqBytes)
}

func waitDecoderProcess(ctx context.Context, job, proc windows.Handle, pipes *stdPipes, reqBytes []byte) ([]byte, error) {
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		_, _ = pipes.stdinWrite.Write(reqBytes)
		_ = pipes.stdinWrite.Close()
	}()

	type pipeResult struct {
		data []byte
		err  error
	}
	stdoutCh := make(chan pipeResult, 1)
	go func() {
		data, rErr := io.ReadAll(io.LimitReader(pipes.stdoutRead, decoderMaxResponseBytes+1))
		_ = pipes.stdoutRead.Close()
		stdoutCh <- pipeResult{data: data, err: rErr}
	}()
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(io.Discard, io.LimitReader(pipes.stderrRead, 4096))
		_ = pipes.stderrRead.Close()
	}()

	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		_, _ = windows.WaitForSingleObject(proc, windows.INFINITE)
	}()

	var waitErr error
	select {
	case <-waitDone:
	case <-ctx.Done():
		waitErr = ctx.Err()
		_ = userprocess.TerminateAndWaitJob(job, 1, 5*time.Second, 15*time.Millisecond)
		<-waitDone
	}
	<-writeDone
	outRes := <-stdoutCh
	<-stderrDone
	if waitErr != nil {
		return nil, waitErr
	}
	var exitCode uint32
	if err := windows.GetExitCodeProcess(proc, &exitCode); err != nil {
		return outRes.data, err
	}
	if exitCode != 0 {
		return outRes.data, errors.New("media decoder exited non-zero")
	}
	return outRes.data, outRes.err
}
