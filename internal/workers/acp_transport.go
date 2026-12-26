package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

func (s *acpSession) ensureTransportLocked() *ndjsonRPCTransport {
	if s.transport == nil && s.proc != nil {
		s.transport = newNDJSONRPCTransport(s.proc, ndjsonTransportConfig{StderrTailBytes: 4096})
	}
	if s.transport != nil && s.closed {
		s.transport.markClosed(s.closeErr)
	}
	return s.transport
}

func (s *acpSession) dispatchPrompt(ctx context.Context, sid, promptText string) (<-chan rpcReply, error) {
	_, ch, err := s.dispatchPromptWithGuard(ctx, sid, promptText, 0, nil, nil)
	return ch, err
}

func (s *acpSession) dispatchPromptWithGuard(ctx context.Context, sid, promptText string, maxWireBytes int, replyCh chan rpcReply, beforeWrite func() error) (int64, <-chan rpcReply, error) {
	s.mu.Lock()
	closed := s.closed
	closeErr := s.closeErr
	tr := s.ensureTransportLocked()
	active := s.active
	s.mu.Unlock()
	if closed || tr == nil {
		if ctx != nil {
			if cErr := ctx.Err(); cErr != nil {
				return 0, nil, fmt.Errorf("%w: %v", ErrPreStartFailed, cErr)
			}
		}
		if closeErr == nil {
			closeErr = errors.New("ACP session closed")
		}
		return 0, nil, fmt.Errorf("%w: %v", ErrPreStartFailed, closeErr)
	}
	return tr.sendRequestFrame(ctx, func(id int64) any {
		return map[string]any{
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
	}, maxWireBytes, replyCh, "ACP session closed", true, beforeWrite, func() {
		if active != nil {
			active.dispatched.Store(true)
		}
	})
}

func (s *acpSession) writeJSONForProc(proc workerProcess, v any) error {
	frame, err := encodeNDJSONFrame(v, 0)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed || s.proc == nil || (proc != nil && s.proc != proc) {
		s.mu.Unlock()
		return nil
	}
	tr := s.ensureTransportLocked()
	s.mu.Unlock()
	if tr == nil {
		return nil
	}
	return tr.writeRawIf(frame, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.closed && s.proc != nil && (proc == nil || s.proc == proc)
	})
}

func (s *acpSession) writeJSON(v any) error {
	s.mu.Lock()
	tr := s.ensureTransportLocked()
	s.mu.Unlock()
	if tr == nil {
		return errors.New(s.acpErrorPrefix() + " process is not running")
	}
	return tr.writeJSON(v)
}

func (s *acpSession) notify(method string, params any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	return s.writeJSON(msg)
}

func (s *acpSession) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	closed := s.closed
	closeErr := s.closeErr
	tr := s.ensureTransportLocked()
	s.mu.Unlock()
	if closed || tr == nil {
		if closeErr == nil {
			closeErr = errors.New(s.acpErrorPrefix() + " session closed")
		}
		return nil, closeErr
	}
	id, ch, err := tr.sendRequestFrame(ctx, func(id int64) any {
		msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
		if params != nil {
			msg["params"] = params
		}
		return msg
	}, 0, nil, s.acpErrorPrefix()+" session closed", false, nil, nil)
	if err != nil {
		return nil, err
	}
	select {
	case rep := <-ch:
		return rep.result, rep.err
	case <-ctx.Done():
		tr.deletePending(id)
		return nil, ctx.Err()
	}
}

func (s *acpSession) startACPReaders(proc workerProcess, tr *ndjsonRPCTransport) {
	tr.startReading(
		func(line string) { s.handleMessage(proc, line) },
		func(err error) { s.onTransportEOF(proc, tr, err) },
	)
	go func() {
		<-proc.Done()
		// Let stdout/stderr readers drain buffered bytes before reaping stuck descendants.
		tr.waitDrained(250 * time.Millisecond)
		_ = proc.Kill()
	}()
}

func (s *acpSession) onTransportEOF(proc workerProcess, tr *ndjsonRPCTransport, err error) {
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.closeErr = err
	s.mu.Unlock()

	stderrText := tr.stderrString()
	harnessID := s.dialect().harnessID()
	tr.closeAndDrain(err, func(id int64, closeErr error) rpcReply {
		return rpcReply{
			id:         id,
			err:        fmt.Errorf("%s acp exited: %v (%s)", harnessID, closeErr, stderrText),
			localClose: true,
		}
	})
}

func (s *acpSession) handleMessage(proc workerProcess, line string) {
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	tr := s.transport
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
		stale := s.proc != proc
		s.mu.Unlock()
		if stale || tr == nil {
			return
		}
		rep := rpcReply{id: id, result: msg.Result}
		if msg.Error != nil {
			rep = rpcReply{id: id, err: s.acpRPCError(msg.Error.Code, msg.Error.Message)}
		}
		tr.resolvePending(id, rep)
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
	return s.dialect().mapRPCError(code, message)
}
