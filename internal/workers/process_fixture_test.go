package workers

import (
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"
)

type pipeFakeProc struct {
	inR, inW  *io.PipeReader
	inWriter  *io.PipeWriter
	outR      *io.PipeReader
	outW      *io.PipeWriter
	errR      *io.PipeReader
	errW      *io.PipeWriter
	done      chan struct{}
	closeOnce sync.Once
}

func newPipeFakeProc() *pipeFakeProc {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	return &pipeFakeProc{
		inR:      inR,
		inWriter: inW,
		outR:     outR,
		outW:     outW,
		errR:     errR,
		errW:     errW,
		done:     make(chan struct{}),
	}
}

func (p *pipeFakeProc) Stdin() io.WriteCloser { return p.inWriter }
func (p *pipeFakeProc) Stdout() io.ReadCloser { return p.outR }
func (p *pipeFakeProc) Stderr() io.ReadCloser { return p.errR }
func (p *pipeFakeProc) Done() <-chan struct{} { return p.done }
func (p *pipeFakeProc) Kill() error {
	p.finish()
	return nil
}
func (p *pipeFakeProc) finish() {
	p.closeOnce.Do(func() {
		_ = p.inWriter.Close()
		_ = p.inR.Close()
		_ = p.outW.Close()
		_ = p.errW.Close()
		close(p.done)
	})
}

func writeJSONLine(w io.Writer, v any) {
	b, _ := json.Marshal(v)
	b = append(b, '\n')
	_, _ = w.Write(b)
}

type blockingStdinProc struct {
	stdin  *blockingWriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
	killed atomic.Bool
	outW   *io.PipeWriter
	errW   *io.PipeWriter
}

type blockingWriteCloser struct {
	writeStarted chan struct{}
	startOnce    sync.Once
	closed       chan struct{}
	closeOnce    sync.Once
}

func (b *blockingWriteCloser) Write(p []byte) (int, error) {
	b.startOnce.Do(func() { close(b.writeStarted) })
	<-b.closed
	return 0, io.ErrClosedPipe
}

func (b *blockingWriteCloser) Close() error {
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}

func (p *blockingStdinProc) Stdin() io.WriteCloser { return p.stdin }
func (p *blockingStdinProc) Stdout() io.ReadCloser { return p.stdout }
func (p *blockingStdinProc) Stderr() io.ReadCloser { return p.stderr }
func (p *blockingStdinProc) Done() <-chan struct{} { return p.stdin.closed }
func (p *blockingStdinProc) Wait() error           { <-p.stdin.closed; return errors.New("killed") }
func (p *blockingStdinProc) Kill() error {
	p.killed.Store(true)
	_ = p.stdin.Close()
	_ = p.outW.Close()
	_ = p.errW.Close()
	return nil
}
