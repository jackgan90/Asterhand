package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
)

// Keep the production writer, line reader and reply matching. Reading just one
// byte from the pipe leaves the command partway through an actual Write.
func chatPipe(t *testing.T) (*chatProcess, *io.PipeReader, *json.Encoder) {
	t.Helper()
	p := startupProcess(func() {})
	in, writer := io.Pipe()
	reader, out := io.Pipe()
	p.input, p.output, p.pending = writer, reader, map[string]chan chatResult{}
	t.Cleanup(p.stop)
	go p.read()
	return p, in, json.NewEncoder(out)
}

func issueChatCommand(ctx context.Context, p *chatProcess, action string) <-chan error {
	result := make(chan error, 1)
	go func() { result <- p.call(ctx, chatCommand{Action: action}, nil) }()
	return result
}

func TestChatProcessCancellationDuringFrame(t *testing.T) {
	for _, action := range []string{"history", "message", "observe", "cancel"} {
		t.Run(action, func(t *testing.T) {
			p, in, out := chatPipe(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := issueChatCommand(ctx, p, action)
			var first [1]byte
			if _, err := io.ReadFull(in, first[:]); err != nil {
				t.Fatal(err)
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) || !p.alive() {
					t.Fatalf("cancelled %s: %v, alive=%v", action, err, p.alive())
				}
			case <-time.After(time.Second):
				t.Fatal("cancelled reader waited for the rest of the frame")
			}
			next := issueChatCommand(t.Context(), p, "connection")
			lines := bufio.NewReader(in)
			oldTail, err := lines.ReadBytes('\n')
			if err != nil {
				t.Fatal(err)
			}
			var old, current chatCommand
			if err = json.Unmarshal(append(first[:], oldTail...), &old); err != nil || old.Action != action {
				t.Fatal("truncated command", err)
			}
			if err = json.NewDecoder(lines).Decode(&current); err != nil || current.Action != "connection" || current.ID == old.ID {
				t.Fatal("subsequent command", err)
			}
			if err = out.Encode(chatResult{ID: old.ID, Error: &conversation.Error{Code: "stale"}}); err != nil {
				t.Fatal(err)
			}
			if err = out.Encode(chatResult{ID: current.ID}); err != nil {
				t.Fatal(err)
			}
			if err = <-next; err != nil || !p.alive() {
				t.Fatal("late reply affected next command", err)
			}
		})
	}
}

func TestChatProcessTracksCancelledReadsUntilReply(t *testing.T) {
	p, in, out := chatPipe(t)
	commands := json.NewDecoder(in)
	var firstID string
	for range bridgeHistoryLimit {
		ctx, cancel := context.WithCancel(t.Context())
		result := issueChatCommand(ctx, p, "history")
		var cmd chatCommand
		err := commands.Decode(&cmd)
		cancel()
		if err != nil || !errors.Is(<-result, context.Canceled) {
			t.Fatal("history cancellation", err)
		}
		if firstID == "" {
			firstID = cmd.ID
		}
	}
	err := p.call(t.Context(), chatCommand{Action: "history"}, nil)
	if err == nil || conversation.PublicError(err).Code != "busy" {
		t.Fatal("history did not leave room for control requests", err)
	}
	status := issueChatCommand(t.Context(), p, "connection")
	var cmd chatCommand
	if err := commands.Decode(&cmd); err != nil {
		t.Fatal(err)
	}
	if err := out.Encode(chatResult{ID: firstID}); err != nil {
		t.Fatal(err)
	}
	if err := out.Encode(chatResult{ID: cmd.ID}); err != nil {
		t.Fatal(err)
	}
	if err := <-status; err != nil {
		t.Fatal(err)
	}
	retry := issueChatCommand(t.Context(), p, "history")
	if err := commands.Decode(&cmd); err != nil {
		t.Fatal(err)
	}
	if err := out.Encode(chatResult{ID: cmd.ID}); err != nil {
		t.Fatal(err)
	}
	if err := <-retry; err != nil {
		t.Fatal(err)
	}
}

func TestChatProcessCancelledBeforeWriteReleasesSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _, _ := chatPipe(t)
		cmd := chatCommand{ID: "queued", Action: "history"}
		p.pending[cmd.ID] = make(chan chatResult, 1)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := p.writeCommand(ctx, cmd, []byte("obsolete\n")); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(p.pending) != 0 || !p.alive() {
			t.Fatalf("pending=%d, alive=%v", len(p.pending), p.alive())
		}
	})
}

func TestChatProcessWriteFailureStillStops(t *testing.T) {
	p := startupProcess(func() {})
	t.Cleanup(p.stop)
	p.pending = map[string]chan chatResult{}
	p.input = connectionWriter(func([]byte) (int, error) { return 0, io.ErrClosedPipe })
	if err := p.call(t.Context(), chatCommand{Action: "history"}, nil); err == nil || p.alive() {
		t.Fatal("write failure did not stop the process", err)
	}
}

func TestChatProcessStalledFrameStillStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, in, _ := chatPipe(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := issueChatCommand(ctx, p, "history")
		if _, err := io.ReadFull(in, make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) || !p.alive() {
			t.Fatal("cancelled read stopped the process", err)
		}
		time.Sleep(6 * time.Second)
		if p.alive() {
			t.Fatal("orphaned partial command kept the bridge stuck")
		}
	})
}
