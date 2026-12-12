package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

func (s *claudeSession) writeJSON(v any) error {
	return s.writeJSONCtx(nil, v)
}

func (s *claudeSession) writeJSONCtx(ctx context.Context, v any) error {
	return s.writeJSONCtxWithGuard(ctx, v, 0, nil)
}

func (s *claudeSession) writeJSONCtxWithGuard(ctx context.Context, v any, maxWireBytes int, beforeWrite func() error) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPreStartFailed, err)
	}
	b = append(b, '\n')
	if maxWireBytes > 0 && len(b) > maxWireBytes {
		return fmt.Errorf("%w: prompt_too_large: wire frame %d bytes exceeds %d byte limit", ErrPreStartFailed, len(b), maxWireBytes)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	closed := s.closed
	proc := s.proc
	s.mu.Unlock()
	if closed || proc == nil {
		if ctx != nil {
			if cErr := ctx.Err(); cErr != nil {
				return fmt.Errorf("%w: %v", ErrPreStartFailed, cErr)
			}
		}
		return fmt.Errorf("%w: claude process is not running", ErrPreStartFailed)
	}
	// Final arbitration point after all locking and marshaling, immediately before Write.
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: %v", ErrPreStartFailed, err)
		}
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			return fmt.Errorf("%w: %v", ErrPreStartFailed, err)
		}
	}
	_, err = proc.Stdin().Write(b)
	return err
}

func (s *claudeSession) readLoop(proc workerProcess) {
	scanner := bufio.NewScanner(proc.Stdout())
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		s.handleLine(proc, line)
	}
	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	s.onProcessExit(proc, err)
}
