package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

func (s *acpSession) dispatchPrompt(ctx context.Context, sid, promptText string) (<-chan rpcReply, error) {
	_, ch, err := s.dispatchPromptWithGuard(ctx, sid, promptText, 0, nil, nil)
	return ch, err
}

func (s *acpSession) dispatchPromptWithGuard(ctx context.Context, sid, promptText string, maxWireBytes int, replyCh chan rpcReply, beforeWrite func() error) (int64, <-chan rpcReply, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return 0, nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
		}
	}
	s.nextID++
	id := s.nextID
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "session/prompt",
		"params": map[string]any{
			"sessionId": sid,
			"prompt": []map[string]any{
				{"type": "text", "text": promptText},
			},
		},
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
	}
	b = append(b, '\n')
	if maxWireBytes > 0 && len(b) > maxWireBytes {
		return 0, nil, fmt.Errorf("%w: prompt_too_large: wire frame %d bytes exceeds %d byte limit", ErrPreStartFailed, len(b), maxWireBytes)
	}

	ch := replyCh
	if ch == nil {
		ch = make(chan rpcReply, 1)
	}
	s.mu.Lock()
	if s.closed || s.proc == nil {
		err := s.closeErr
		if err == nil {
			err = errors.New("ACP session closed")
		}
		s.mu.Unlock()
		return 0, nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
	}
	// Check cancellation after acquiring session lock before registering pending.
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return 0, nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
		}
	}
	proc := s.proc
	active := s.active
	s.pending[id] = ch
	s.mu.Unlock()

	// Final arbitration point immediately before writing to stdin (zero locking or marshaling left).
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			s.mu.Lock()
			delete(s.pending, id)
			s.mu.Unlock()
			return 0, nil, fmt.Errorf("%w: %v", ErrPreStartFailed, err)
		}
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			s.mu.Lock()
			delete(s.pending, id)
			s.mu.Unlock()
			return 0, nil, fmt.Errorf("%w: %w", ErrPreStartFailed, err)
		}
	}
	if active != nil {
		active.dispatched.Store(true)
	}
	if _, err := proc.Stdin().Write(b); err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return 0, nil, err
	}
	return id, ch, nil
}

func (s *acpSession) writeJSONForProc(proc workerProcess, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	stale := s.closed || s.proc == nil || (proc != nil && s.proc != proc)
	curProc := s.proc
	s.mu.Unlock()
	if stale || curProc == nil {
		return nil
	}
	_, err = curProc.Stdin().Write(b)
	return err
}

func (s *acpSession) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil {
		return errors.New(s.acpErrorPrefix() + " process is not running")
	}
	_, err = proc.Stdin().Write(b)
	return err
}

func (s *acpSession) notify(method string, params any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	return s.writeJSON(msg)
}

func (s *acpSession) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.writeMu.Lock()
	s.nextID++
	id := s.nextID
	s.writeMu.Unlock()

	ch := make(chan rpcReply, 1)
	s.mu.Lock()
	if s.closed {
		err := s.closeErr
		if err == nil {
			err = errors.New(s.acpErrorPrefix() + " session closed")
		}
		s.mu.Unlock()
		return nil, err
	}
	s.pending[id] = ch
	s.mu.Unlock()

	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if err := s.writeJSON(msg); err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, err
	}
	select {
	case rep := <-ch:
		return rep.result, rep.err
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (s *acpSession) startACPReaders(proc workerProcess, stderrBuf *tailBuffer) {
	readDone := make(chan struct{})
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrBuf, proc.Stderr())
	}()
	go func() {
		defer close(readDone)
		s.readLoop(proc)
	}()
	go func() {
		<-proc.Done()
		// Let stdout/stderr readers drain buffered bytes before reaping stuck descendants.
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-readDone:
			select {
			case <-stderrDone:
			case <-timer.C:
			}
		case <-timer.C:
		}
		_ = proc.Kill()
	}()
}

func (s *acpSession) readLoop(proc workerProcess) {
	scanner := bufio.NewScanner(proc.Stdout())
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		s.handleMessage(proc, line)
	}
	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.closeErr = err
	stderrText := ""
	if s.stderr != nil {
		stderrText = s.stderr.String()
	}
	for id, ch := range s.pending {
		select {
		case ch <- rpcReply{id: id, err: fmt.Errorf("%s acp exited: %v (%s)", s.adapter.HarnessID(), err, stderrText), localClose: true}:
		default:
		}
		delete(s.pending, id)
	}
	s.mu.Unlock()
}

func (s *acpSession) handleMessage(proc workerProcess, line string) {
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return
	}
	if msg.Method == "" && len(msg.ID) > 0 {
		var id int64
		if err := json.Unmarshal(msg.ID, &id); err != nil {
			return
		}
		s.mu.Lock()
		if s.proc != proc {
			s.mu.Unlock()
			return
		}
		ch := s.pending[id]
		delete(s.pending, id)
		s.mu.Unlock()
		if ch != nil {
			rep := rpcReply{id: id, result: msg.Result}
			if msg.Error != nil {
				rep = rpcReply{id: id, err: s.acpRPCError(msg.Error.Code, msg.Error.Message)}
			}
			select {
			case ch <- rep:
			default:
			}
		}
		return
	}
	if msg.Method != "" && len(msg.ID) > 0 {
		s.handleServerRequest(proc, msg.ID, msg.Method, msg.Params)
		return
	}
	if msg.Method == "session/update" {
		s.handleSessionUpdate(proc, msg.Params)
	}
}

func (s *acpSession) acpRPCError(code int, message string) error {
	if s.adapter != nil && s.adapter.agy != nil {
		lower := strings.ToLower(message)
		if code == -32000 && (strings.Contains(lower, "authentication required") || strings.Contains(lower, "not logged in")) {
			return errAgyLoginRequired
		}
	}
	return fmt.Errorf("rpc error %d: %s", code, firstLine(message, 240))
}
