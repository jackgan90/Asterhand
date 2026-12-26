package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const defaultNDJSONMaxScanBytes = 8 << 20

type ndjsonTransportConfig struct {
	MaxScanBytes    int
	StderrTailBytes int // >0 captures stderr tail; <=0 discards stderr
}

// ndjsonRPCTransport handles frame-level NDJSON line reading with configurable
// wire-frame size limits, synchronized JSON frame writing, integer request-ID
// pending-reply correlation, stderr tail capture, and clean close/EOF drain.
// Protocol-specific ACK waits, notification routing, late-ACK recovery, and
// delivery semantics remain in each adapter.
type ndjsonRPCTransport struct {
	proc         workerProcess
	maxScanBytes int
	stderr       *tailBuffer

	writeMu sync.Mutex

	mu         sync.Mutex // leaf lock: never acquires writeMu or invokes callbacks
	nextID     int64
	pending    map[int64]chan rpcReply
	closed     bool
	closeErr   error
	readDone   chan struct{}
	stderrDone chan struct{}
}

func newNDJSONRPCTransport(proc workerProcess, cfg ndjsonTransportConfig) *ndjsonRPCTransport {
	maxScan := cfg.MaxScanBytes
	if maxScan <= 0 {
		maxScan = defaultNDJSONMaxScanBytes
	}
	var stderr *tailBuffer
	if cfg.StderrTailBytes > 0 {
		stderr = newTailBuffer(cfg.StderrTailBytes)
	}
	return &ndjsonRPCTransport{
		proc:         proc,
		maxScanBytes: maxScan,
		stderr:       stderr,
		pending:      map[int64]chan rpcReply{},
		readDone:     make(chan struct{}),
		stderrDone:   make(chan struct{}),
	}
}

func (t *ndjsonRPCTransport) drainStderr() {
	defer close(t.stderrDone)
	if t.proc == nil || t.proc.Stderr() == nil {
		return
	}
	if t.stderr != nil {
		_, _ = io.Copy(t.stderr, t.proc.Stderr())
	} else {
		_, _ = io.Copy(io.Discard, t.proc.Stderr())
	}
}

func (t *ndjsonRPCTransport) readStdout(onLine func(line string), onEOF func(err error)) {
	defer close(t.readDone)
	if t.proc == nil || t.proc.Stdout() == nil {
		if onEOF != nil {
			onEOF(io.EOF)
		}
		return
	}
	scanner := bufio.NewScanner(t.proc.Stdout())
	scanner.Buffer(make([]byte, 0, 64<<10), t.maxScanBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if onLine != nil {
			onLine(line)
		}
	}
	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	if onEOF != nil {
		onEOF(err)
	}
}

func (t *ndjsonRPCTransport) startReading(onLine func(line string), onEOF func(err error)) {
	go t.drainStderr()
	go t.readStdout(onLine, onEOF)
}

func (t *ndjsonRPCTransport) waitDrained(timeout time.Duration) {
	if t == nil {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-t.readDone:
		select {
		case <-t.stderrDone:
		case <-timer.C:
		}
	case <-timer.C:
	}
}

func (t *ndjsonRPCTransport) stderrString() string {
	if t == nil || t.stderr == nil {
		return ""
	}
	return t.stderr.String()
}

func encodeNDJSONFrame(v any, maxWireBytes int) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	if maxWireBytes > 0 && len(b) > maxWireBytes {
		return nil, fmt.Errorf("prompt_too_large: wire frame %d bytes exceeds %d byte limit", len(b), maxWireBytes)
	}
	return b, nil
}

func (t *ndjsonRPCTransport) writeRaw(frame []byte) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if t.proc == nil {
		return errors.New("transport process is not running")
	}
	_, err := t.proc.Stdin().Write(frame)
	return err
}

func (t *ndjsonRPCTransport) writeJSON(v any) error {
	frame, err := encodeNDJSONFrame(v, 0)
	if err != nil {
		return err
	}
	return t.writeRaw(frame)
}

func (t *ndjsonRPCTransport) writeRawIf(frame []byte, allow func() bool) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if allow != nil && !allow() {
		return nil
	}
	if t.proc == nil {
		return nil
	}
	_, err := t.proc.Stdin().Write(frame)
	return err
}

// writeJSONGuarded marshals v, enforces maxWireBytes, acquires writeMu,
// validates transport state, ctx, and beforeWrite (wrapping pre-write failures
// with ErrPreStartFailed), and writes the NDJSON frame to stdin.
func (t *ndjsonRPCTransport) writeJSONGuarded(ctx context.Context, v any, maxWireBytes int, closedMsg string, beforeWrite func() error) error {
	frame, err := encodeNDJSONFrame(v, maxWireBytes)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPreStartFailed, err)
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	closed, _ := t.isClosed()
	if closed || t.proc == nil {
		if ctx != nil {
			if cErr := ctx.Err(); cErr != nil {
				return fmt.Errorf("%w: %v", ErrPreStartFailed, cErr)
			}
		}
		return fmt.Errorf("%w: %s", ErrPreStartFailed, closedMsg)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: %v", ErrPreStartFailed, err)
		}
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			return fmt.Errorf("%w: %w", ErrPreStartFailed, err)
		}
	}
	_, err = t.proc.Stdin().Write(frame)
	return err
}

// sendRequestFrame allocates a request ID, encodes and size-checks the frame,
// registers replyCh in the pending map, runs beforeWrite and onBeforeStdinWrite
// immediately before writing to stdin, and cleans up the pending entry on failure.
// Failures before Stdin().Write are wrapped with ErrPreStartFailed when wrapPreWrite is true.
func (t *ndjsonRPCTransport) sendRequestFrame(
	ctx context.Context,
	buildMsg func(id int64) any,
	maxWireBytes int,
	replyCh chan rpcReply,
	closedMsg string,
	wrapPreWrite bool,
	beforeWrite func() error,
	onBeforeStdinWrite func(),
) (int64, chan rpcReply, error) {
	wrap := func(err error) error {
		if wrapPreWrite {
			return fmt.Errorf("%w: %w", ErrPreStartFailed, err)
		}
		return err
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return 0, nil, wrap(err)
		}
	}
	id := t.allocID()
	frame, err := encodeNDJSONFrame(buildMsg(id), maxWireBytes)
	if err != nil {
		return 0, nil, wrap(err)
	}
	ch, err := t.registerPending(ctx, id, replyCh, closedMsg)
	if err != nil {
		return 0, nil, wrap(err)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			t.deletePending(id)
			return 0, nil, wrap(err)
		}
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			t.deletePending(id)
			return 0, nil, wrap(err)
		}
	}
	if onBeforeStdinWrite != nil {
		onBeforeStdinWrite()
	}
	if _, err := t.proc.Stdin().Write(frame); err != nil {
		t.deletePending(id)
		return 0, nil, err
	}
	return id, ch, nil
}

func (t *ndjsonRPCTransport) allocID() int64 {
	t.mu.Lock()
	t.nextID++
	id := t.nextID
	t.mu.Unlock()
	return id
}

func (t *ndjsonRPCTransport) registerPending(ctx context.Context, id int64, replyCh chan rpcReply, closedMsg string) (chan rpcReply, error) {
	ch := replyCh
	if ch == nil {
		ch = make(chan rpcReply, 1)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.proc == nil {
		err := t.closeErr
		if err == nil {
			err = errors.New(closedMsg)
		}
		return nil, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if t.pending == nil {
		t.pending = map[int64]chan rpcReply{}
	}
	t.pending[id] = ch
	return ch, nil
}

func (t *ndjsonRPCTransport) deletePending(id int64) {
	if t == nil {
		return
	}
	t.mu.Lock()
	delete(t.pending, id)
	t.mu.Unlock()
}

func (t *ndjsonRPCTransport) hasPending(id int64) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	_, ok := t.pending[id]
	t.mu.Unlock()
	return ok
}

func (t *ndjsonRPCTransport) resolvePending(id int64, rep rpcReply) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	ch := t.pending[id]
	delete(t.pending, id)
	t.mu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- rep:
	default:
	}
	return true
}

func (t *ndjsonRPCTransport) isClosed() (bool, error) {
	if t == nil {
		return true, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed, t.closeErr
}

func (t *ndjsonRPCTransport) markClosed(err error) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.closed = true
	if t.closeErr == nil {
		t.closeErr = err
	}
	t.mu.Unlock()
}

func (t *ndjsonRPCTransport) closeAndDrain(err error, buildReply func(id int64, closeErr error) rpcReply) (alreadyClosed bool) {
	if t == nil {
		return true
	}
	t.mu.Lock()
	alreadyClosed = t.closed
	t.closed = true
	if t.closeErr == nil {
		t.closeErr = err
	}
	closeErr := t.closeErr
	pending := t.pending
	t.pending = map[int64]chan rpcReply{}
	t.mu.Unlock()

	if buildReply != nil {
		for id, ch := range pending {
			select {
			case ch <- buildReply(id, closeErr):
			default:
			}
		}
	}
	return alreadyClosed
}
