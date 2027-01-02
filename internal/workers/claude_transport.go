package workers

import (
	"context"
	"fmt"
)

func (s *claudeSession) ensureTransportLocked() *ndjsonRPCTransport {
	if s.transport == nil && s.proc != nil {
		s.transport = newNDJSONRPCTransport(s.proc, ndjsonTransportConfig{StderrTailBytes: 4096})
	}
	if s.transport != nil && s.closed {
		s.transport.markClosed(s.closeErr)
	}
	return s.transport
}

func (s *claudeSession) writeJSON(v any) error {
	return s.writeJSONCtx(nil, v)
}

func (s *claudeSession) writeJSONCtx(ctx context.Context, v any) error {
	return s.writeJSONCtxWithGuard(ctx, v, 0, nil)
}

func (s *claudeSession) writeJSONCtxWithGuard(ctx context.Context, v any, maxWireBytes int, beforeWrite func() error) error {
	var guard func(*ndjsonRPCTransport) error
	if beforeWrite != nil {
		guard = func(*ndjsonRPCTransport) error { return beforeWrite() }
	}
	return s.writeJSONCtxWithTransportGuard(ctx, v, maxWireBytes, guard)
}

func (s *claudeSession) writeJSONCtxWithTransportGuard(ctx context.Context, v any, maxWireBytes int, beforeWrite func(*ndjsonRPCTransport) error) error {
	s.mu.Lock()
	closed := s.closed
	tr := s.ensureTransportLocked()
	s.mu.Unlock()
	if closed || tr == nil {
		if _, err := encodeNDJSONFrame(v, maxWireBytes); err != nil {
			return fmt.Errorf("%w: %v", ErrPreStartFailed, err)
		}
		if ctx != nil {
			if cErr := ctx.Err(); cErr != nil {
				return fmt.Errorf("%w: %v", ErrPreStartFailed, cErr)
			}
		}
		return fmt.Errorf("%w: claude process is not running", ErrPreStartFailed)
	}
	var guard func() error
	if beforeWrite != nil {
		guard = func() error { return beforeWrite(tr) }
	}
	return tr.writeJSONGuarded(ctx, v, maxWireBytes, "claude process is not running", guard)
}
