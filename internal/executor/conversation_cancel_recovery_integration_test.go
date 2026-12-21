package executor

import (
	"context"
	"image/color"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

// Reproduce the old adapter's stale observation only on the first launch.
// OpenClaw owns the actual input, cancellation and subsequent recovery.
type staleImageRuntime struct{ queueNativeRuntime }

func (r staleImageRuntime) Submit(ctx context.Context, binding conversation.Binding, in conversation.Submission) (conversation.Receipt, error) {
	in.Text = ""
	in.Images = []conversation.InputImage{testInputImage(color.NRGBA{R: 123, A: 255})}
	return r.queueNativeRuntime.Submit(ctx, binding, in)
}

func (staleImageRuntime) Observe(context.Context, conversation.Binding, string, time.Time) (conversation.Observation, error) {
	return conversation.Observation{Accepted: true, Run: "running"}, nil
}

func TestNativeConversationRecoverCancelledImage(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("explicit locked native runtime required")
	}
	var calls atomic.Int32
	server := queuedModelFixture(t, &calls, &atomic.Bool{})
	defer server.Close()
	root, node := t.TempDir(), model.ID()
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	records, err := store.Open(filepath.Join(t.TempDir(), "turns.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()
	launch := func() queueNativeRuntime {
		process := startChatModel(t, root, os.Getenv("ASTERHAND_CHAT_NODE"), os.Getenv("ASTERHAND_CHAT_ENTRY"), server.URL, true, true)
		t.Cleanup(func() { process.close() })
		runtime := NewConversationRuntime(manager)
		runtime.start = func(context.Context, config.Config, openClawOptions, providerBridge, string, string) (*chatProcess, error) {
			return process, nil
		}
		return queueNativeRuntime{runtime}
	}
	call := func(s *conversation.Service, req conversation.Request) conversation.Response {
		t.Helper()
		req.Target = s.Target()
		resp, err := s.Call(t.Context(), req)
		if err != nil {
			t.Fatalf("%s: %v", req.Action, err)
		}
		return resp
	}
	old := conversation.New(node, records, staleImageRuntime{launch()})
	defer old.Close()
	id := call(old, conversation.Request{Action: "create", Operation: model.ID()}).Conversation.ID
	op := model.ID()
	send := call(old, conversation.Request{Action: "submit", Conversation: id, Operation: op, Text: "image.png"})
	if send.Turn.Delivery != "accepted" {
		t.Fatal("expected an accepted input")
	}
	call(old, conversation.Request{Action: "cancel", Conversation: id, Operation: op})
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	s := conversation.New(node, records, launch())
	defer s.Close()
	if !s.RoleBusy(config.DefaultRoleID) {
		t.Fatal("expected the old catalog to restore a busy role")
	}
	s.Start()
	waitIdle := func() {
		t.Helper()
		deadline := time.Now().Add(40 * time.Second)
		for s.RoleBusy(config.DefaultRoleID) {
			if time.Now().After(deadline) {
				t.Fatal("role did not settle")
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	waitIdle()
	got := call(s, conversation.Request{Action: "select", Conversation: id}).Turn
	if got == nil || got.Operation != op || got.Run != "cancelled" || calls.Load() != before {
		t.Fatalf("recovery: turn=%+v model calls before=%d after=%d", got, before, calls.Load())
	}
	if got.UserMessage != "" || got.AssistantMessage != "" || got.Persistence != "unknown" || before != 0 {
		t.Fatalf("fixture missed cancellation before transcript promotion: %+v, model calls=%d", got, before)
	}
	next := model.ID()
	call(s, conversation.Request{Action: "enqueue", Conversation: id, Operation: next, Text: "follow-up", DraftRevision: 2})
	waitIdle()
	got = call(s, conversation.Request{Action: "select", Conversation: id}).Turn
	if got == nil || got.Operation != next || got.Run != "completed" || calls.Load() != before+1 {
		t.Fatalf("follow-up: turn=%+v model calls before=%d after=%d", got, before, calls.Load())
	}
}
