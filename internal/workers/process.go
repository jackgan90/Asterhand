package workers

import (
	"io"
	"strings"
	"sync"
)

// Adapters and model probes share the process contract. Session owners decide when to stop it.
type workerProcess interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Done() <-chan struct{}
	Kill() error
}

type spawnProcessFunc func(executable string, args []string, workdir string, env []string) (workerProcess, error)

type spawnWithAdmitFunc func(
	executable string,
	args []string,
	workdir string,
	env []string,
	admit func(proc workerProcess, resume func() error) error,
) (workerProcess, error)

func defaultSpawnWorkerProcess(executable string, args []string, workdir string, env []string) (workerProcess, error) {
	return spawnManagedProcess(executable, args, workdir, env)
}

func defaultSpawnWorkerProcessWithAdmit(
	executable string,
	args []string,
	workdir string,
	env []string,
	admit func(proc workerProcess, resume func() error) error,
) (workerProcess, error) {
	return spawnManagedProcessWithAdmit(executable, args, workdir, env, admit)
}

type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newTailBuffer(maxBytes int) *tailBuffer {
	if maxBytes <= 0 {
		maxBytes = 4096
	}
	return &tailBuffer{max: maxBytes}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}
