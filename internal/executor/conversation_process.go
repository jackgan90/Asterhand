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
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type chatCommand struct {
	Files            []conversation.InputFile      `json:"files,omitempty"`
	Attachments      []clawAttachment              `json:"attachments,omitempty"`
	Prompt           *prompt.Application           `json:"prompt,omitempty"`
	RolePrompts      map[string]prompt.Application `json:"role_prompts,omitempty"`
	PromptInstance   string                        `json:"prompt_instance,omitempty"`
	ID               string                        `json:"id"`
	Action           string                        `json:"action"`
	Binding          conversation.Binding          `json:"binding"`
	Run              string                        `json:"run,omitempty"`
	Text             string                        `json:"text,omitempty"`
	Message          string                        `json:"message,omitempty"`
	Offset           int                           `json:"offset,omitempty"`
	Cursor           string                        `json:"cursor,omitempty"`
	Started          int64                         `json:"started,omitempty"`
	Entry            string                        `json:"entry,omitempty"`
	Port             int                           `json:"port,omitempty"`
	Token            string                        `json:"token,omitempty"`
	StartupTimeoutMS int64                         `json:"startup_timeout_ms,omitempty"`
}

type chatResult struct {
	ID     string              `json:"id"`
	Result json.RawMessage     `json:"result"`
	Error  *conversation.Error `json:"error"`
}

type chatProcess struct {
	mediaPort  int
	mediaToken string
	transport  *workspace.Transport
	epoch      uint64
	partial    bool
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
	drain      sync.Once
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

// Closing the private pipe stops admissions and asks the bridge to shut down
// its own Gateway. A blocked pipe writer must not hold up the kill deadline.
func (p *chatProcess) beginClose() {
	p.drain.Do(func() {
		close(p.done)
		go p.input.Close()
	})
}

func (p *chatProcess) stop() {
	p.beginClose()
	p.finish.Do(func() {
		p.cleanup()
		p.output.Close()
	})
}

func (p *chatProcess) close() error {
	return p.closeWithGrace(4 * time.Second)
}

func (p *chatProcess) closeWithGrace(grace time.Duration) error {
	p.beginClose()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	// Keep the Job until the bridge observes child exit. Always collect the
	// entire tree, even after a graceful stop or an unresponsive bridge.
	deadline := time.NewTimer(grace)
	defer deadline.Stop()
	select {
	case <-p.exited:
	case <-deadline.C:
	}
	p.stop()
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
	defer func() {
		// During orderly close, EOF can precede cmd.Wait. The close owner
		// already holds the watchdog, so let the bridge finish exiting.
		if p.alive() {
			p.stop()
		}
	}()
	scanner := bufio.NewScanner(p.output)
	scanner.Buffer(make([]byte, 8192), 128*1024)
	for scanner.Scan() {
		var result chatResult
		if json.Unmarshal(scanner.Bytes(), &result) != nil || result.ID == "" {
			return
		}
		if waiter := p.takeWaiter(result.ID); waiter != nil {
			waiter <- result
		}
	}
}

func (p *chatProcess) takeWaiter(id string) chan chatResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	waiter := p.pending[id]
	delete(p.pending, id)
	return waiter
}

// The bridge terminates on its 33rd concurrent command. A cancelled UI read
// may already be running there, so count it until its reply actually arrives.
// Reserve 8 slots for connect, submit, observe and cancel across up to 4 concurrent roles.
const (
	bridgeConcurrency  = 32
	bridgeHistoryLimit = bridgeConcurrency - 8
)

func (p *chatProcess) call(ctx context.Context, command chatCommand, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	if p.alive() && (command.Action == "history" || command.Action == "message") && len(p.pending) >= bridgeHistoryLimit {
		p.mu.Unlock()
		return conversation.FailKey("busy", "err.quickinput.chat_busy_retry")
	}
	if !p.alive() || len(p.pending) >= bridgeConcurrency {
		p.mu.Unlock()
		return conversation.FailKey("unavailable", "err.conv.runtime.conn_unavailable")
	}
	p.sequence++
	command.ID = strconv.FormatUint(p.sequence, 10)
	waiter := make(chan chatResult, 1)
	p.pending[command.ID] = waiter
	p.mu.Unlock()
	data, err := json.Marshal(command)
	limit := 128 * 1024
	if command.Action == "submit" && len(command.Attachments) > 0 {
		limit = 6 << 20
	}
	if err != nil || len(data) >= limit {
		p.takeWaiter(command.ID)
		return conversation.FailKey("invalid_request", "err.conv.runtime.request_oversized")
	}
	if err = p.writeCommand(ctx, command, append(data, '\n')); err != nil {
		return err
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

func (p *chatProcess) writeCommand(ctx context.Context, command chatCommand, data []byte) error {
	// History may also reconcile an unfinished turn (observe) or enforce its
	// existing timeout (cancel). Losing the reader must not truncate a frame.
	detachable := command.Action == "prepare" || command.Action == "history" || command.Action == "message" ||
		command.Action == "observe" || command.Action == "cancel"
	done := make(chan error, 1)
	go func() {
		p.write.Lock()
		defer p.write.Unlock()
		if detachable {
			if err := ctx.Err(); err != nil {
				p.takeWaiter(command.ID)
				done <- err
				return
			}
			// Bound the write itself even if its original caller has left.
			watchdog := time.AfterFunc(5*time.Second, p.stop)
			defer watchdog.Stop()
		}
		n, err := p.input.Write(data)
		if err != nil || n != len(data) {
			p.stop()
			err = conversation.FailKey("unavailable", "err.conv.runtime.conn_interrupted")
		}
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		if detachable && ctx.Err() == context.Canceled {
			return ctx.Err()
		}
		p.stop()
		<-done
		return conversation.FailKey("unavailable", "err.conv.runtime.conn_interrupted")
	case <-p.done:
		<-done
		return conversation.FailKey("unavailable", "err.conv.runtime.conn_closed")
	}
}
