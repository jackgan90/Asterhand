package executor

import (
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type shutdownPipe struct {
	io.Writer
	closed chan struct{}
	block  <-chan struct{}
}

func (p shutdownPipe) Close() error {
	close(p.closed)
	if p.block != nil {
		<-p.block
	}
	return nil
}

func TestConversationGracefulCloseWaitsForBridge(t *testing.T) {
	eof := make(chan struct{})
	exited := make(chan struct{})
	var collected atomic.Int32
	p := &chatProcess{
		done: make(chan struct{}), exited: exited,
		input:   shutdownPipe{Writer: io.Discard, closed: eof},
		output:  io.NopCloser(strings.NewReader("")),
		cleanup: func() { collected.Add(1) },
	}
	result := make(chan error, 2)
	for range 2 {
		go func() { result <- p.close() }()
	}
	select {
	case <-eof:
	case <-time.After(time.Second):
		t.Fatal("bridge never received stdin EOF")
	}
	// Stdout EOF can arrive before the OS reports process termination.
	p.read()
	if p.alive() || collected.Load() != 0 {
		t.Fatal("bridge still admitting work or Job terminated before exit")
	}
	close(exited)
	for range 2 {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	if collected.Load() != 1 {
		t.Fatal("owned Job must be collected exactly once")
	}
}

func TestConversationCloseForcesUnresponsiveBridge(t *testing.T) {
	exited := make(chan struct{})
	eof := make(chan struct{})
	p := &chatProcess{
		done: make(chan struct{}), exited: exited,
		input:   shutdownPipe{Writer: io.Discard, closed: eof, block: exited},
		output:  io.NopCloser(strings.NewReader("")),
		cleanup: func() { close(exited) },
	}
	result := make(chan error, 1)
	go func() { result <- p.closeWithGrace(40 * time.Millisecond) }()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked stdin prevented forced Job cleanup")
	}
}
