package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/prompt"
)

type chatCommand struct {
	Attachments      []clawAttachment     `json:"attachments,omitempty"`
	Prompt           *prompt.Application  `json:"prompt,omitempty"`
	PromptInstance   string               `json:"prompt_instance,omitempty"`
	ID               string               `json:"id"`
	Action           string               `json:"action"`
	Binding          conversation.Binding `json:"binding"`
	Run              string               `json:"run,omitempty"`
	Text             string               `json:"text,omitempty"`
	Message          string               `json:"message,omitempty"`
	Offset           int                  `json:"offset,omitempty"`
	Cursor           string               `json:"cursor,omitempty"`
	Started          int64                `json:"started,omitempty"`
	Entry            string               `json:"entry,omitempty"`
	Port             int                  `json:"port,omitempty"`
	Token            string               `json:"token,omitempty"`
	StartupTimeoutMS int64                `json:"startup_timeout_ms,omitempty"`
}

type chatResult struct {
	ID     string              `json:"id"`
	Result json.RawMessage     `json:"result"`
	Error  *conversation.Error `json:"error"`
}

type chatProcess struct {
	mediaPort  int
	mediaToken string
	input      io.WriteCloser
	output     io.ReadCloser
	cleanup    func()
	done       chan struct{}
	exited     chan struct{}
	settled    <-chan struct{}
	mu         sync.Mutex
	write      sync.Mutex
	sequence   uint64
	pending    map[string]chan chatResult
	finish     sync.Once
}

func launchChatProcess(cmd *exec.Cmd, diagnostics ...*chatDiagnostics) (*chatProcess, error) {
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	// The optional sink persists only fixed diagnostic fields, never raw stderr.
	if cmd.Stderr == nil {
		cmd.Stderr = io.Discard
	}
	if len(diagnostics) != 0 {
		cmd.Stderr = diagnostics[0]
	}
	cleanup, err := startManaged(cmd)
	if err != nil {
		input.Close()
		output.Close()
		return nil, err
	}
	p := &chatProcess{input: input, output: output, cleanup: cleanup, done: make(chan struct{}), exited: make(chan struct{}), pending: map[string]chan chatResult{}}
	go p.read()
	go func() {
		cmd.Wait()
		if len(diagnostics) != 0 {
			diagnostics[0].exited(cmd.ProcessState.ExitCode())
		}
		close(p.exited)
		p.stop()
	}()
	return p, nil
}

func (p *chatProcess) alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *chatProcess) stop() {
	p.finish.Do(func() {
		close(p.done)
		p.input.Close()
		p.output.Close()
		p.cleanup()
	})
}

func (p *chatProcess) close() error {
	p.stop()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-p.exited:
	case <-timer.C:
		return conversation.FailKey("cleanup_pending", "err.conv.runtime.cleanup_pending")
	}
	if p.settled == nil {
		return nil
	}
	select {
	case <-p.settled:
		return nil
	case <-timer.C:
		return conversation.FailKey("cleanup_pending", "err.conv.runtime.cleanup_pending")
	}
}

func (p *chatProcess) read() {
	defer p.stop()
	scanner := bufio.NewScanner(p.output)
	scanner.Buffer(make([]byte, 8192), 128*1024)
	for scanner.Scan() {
		var result chatResult
		if json.Unmarshal(scanner.Bytes(), &result) != nil || result.ID == "" {
			return
		}
		p.mu.Lock()
		waiter := p.pending[result.ID]
		delete(p.pending, result.ID)
		p.mu.Unlock()
		if waiter != nil {
			waiter <- result
		}
	}
}

func (p *chatProcess) call(ctx context.Context, command chatCommand, result any) error {
	p.mu.Lock()
	if !p.alive() || len(p.pending) >= 16 {
		p.mu.Unlock()
		return conversation.FailKey("unavailable", "err.conv.runtime.conn_unavailable")
	}
	p.sequence++
	command.ID = strconv.FormatUint(p.sequence, 10)
	waiter := make(chan chatResult, 1)
	p.pending[command.ID] = waiter
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, command.ID); p.mu.Unlock() }()
	data, err := json.Marshal(command)
	limit := 128 * 1024
	if command.Action == "submit" && len(command.Attachments) > 0 {
		limit = 6 << 20
	}
	if err != nil || len(data) >= limit {
		return conversation.FailKey("invalid_request", "err.conv.runtime.request_oversized")
	}
	err = p.writeCommand(ctx, append(data, '\n'))
	if err != nil {
		p.stop()
		return conversation.FailKey("unavailable", "err.conv.runtime.conn_interrupted")
	}
	select {
	case reply := <-waiter:
		if reply.Error != nil {
			return reply.Error
		}
		if result != nil {
			if err := json.Unmarshal(reply.Result, result); err != nil {
				return fmt.Errorf("invalid conversation runtime result")
			}
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		return conversation.FailKey("unavailable", "err.conv.runtime.process_interrupted")
	}
}

func (p *chatProcess) writeCommand(ctx context.Context, data []byte) error {
	done := make(chan error, 1)
	go func() {
		p.write.Lock()
		defer p.write.Unlock()
		_, err := p.input.Write(data)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		p.stop()
		<-done
		return ctx.Err()
	case <-p.done:
		<-done
		return conversation.FailKey("unavailable", "err.conv.runtime.conn_closed")
	}
}
