package quickinput

import (
	"context"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

// Simulate a transport which can still return a successful response after
// cancellation. Tests control exactly when each request releases its slot.
type heldChatCall struct {
	ctx     context.Context
	release chan struct{}
}

type heldChatTransport struct {
	ctx   context.Context
	calls chan heldChatCall
}

func (f heldChatTransport) Call(ctx context.Context, r wire.Request) (wire.Response, error) {
	call := heldChatCall{ctx, make(chan struct{})}
	f.calls <- call
	select {
	case <-f.ctx.Done():
		return wire.Response{}, f.ctx.Err()
	case <-call.release:
	}
	result := wire.Response{Target: r.Target}
	if r.Conversation != "" {
		result.Conversation = &wire.Conversation{ID: r.Conversation}
	}
	return result, nil
}

func holdChatCalls(t *testing.T) (*chatController, *remoteSurface, func(wire.Request) heldChatCall) {
	t.Helper()
	f := heldChatTransport{t.Context(), make(chan heldChatCall, 8)}
	host := &remoteSurface{session: model.ID(), draft: &Draft{}, out: make(chan hostipc.Message, 16), done: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	c := &chatController{client: f, ctx: ctx, cancel: cancel, pending: map[string]*chatSubmission{}}
	t.Cleanup(c.close)
	return c, host, func(r wire.Request) heldChatCall {
		t.Helper()
		c.dispatch(host, hostipc.Message{ChatID: model.ID(), Chat: &r})
		select {
		case call := <-f.calls:
			return call
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not reach transport", r.Action)
			return heldChatCall{}
		}
	}
}

func TestChatHistorySwitchCancelsBeforeBusyAndReleasesOnReturn(t *testing.T) {
	c, host, start := holdChatCalls(t)
	a, b := wire.Target{Node: model.ID()}, wire.Target{Node: model.ID()}
	first := start(wire.Request{Action: "history", Target: a, Conversation: model.ID()})
	hello := start(wire.Request{Action: "peer_hello", Target: b})
	if first.ctx.Err() != context.Canceled {
		t.Fatal("switching nodes did not cancel the old history")
	}
	second := start(wire.Request{Action: "history", Target: b, Conversation: model.ID()})
	latest := wire.Request{Action: "history", Target: b, Conversation: model.ID()}
	c.dispatch(host, hostipc.Message{ChatID: model.ID(), Chat: &latest})
	if second.ctx.Err() != context.Canceled {
		t.Fatal("switching topics did not cancel the old history when both slots were occupied")
	}
	select {
	case m := <-host.out:
		if e := m.ChatReply.Response.Error; e == nil || e.Code != "busy" || e.MessageKey != "err.quickinput.chat_busy_retry" {
			t.Fatalf("expected busy while the cancelled reads drain, got %+v", m)
		}
	default:
		t.Fatal("released a slot before the transport returned")
	}
	close(second.release)
	close(first.release)
	close(hello.release)
	c.wg.Wait()
	if c.selected != "" || c.selectedNode != b.Node {
		t.Fatal("late history replaced the new target after a busy response")
	}
	close(start(latest).release)
	c.wg.Wait()
	if c.selected != latest.Conversation || c.reads != 0 || c.inflight != 0 || len(c.history) != 0 {
		t.Fatal("newest history failed to recover after draining")
	}
}

func TestChatDraftPreviewHasOneIndependentSlot(t *testing.T) {
	c, host, start := holdChatCalls(t)
	target := wire.Target{Node: model.ID(), Role: wire.DefaultRole}
	preview := wire.Request{Action: "image_read", Target: target,
		Transfer: &wire.ImageTransfer{ID: model.ID(), Variant: "preview"}}
	expectBusy := func(r wire.Request) {
		t.Helper()
		id := model.ID()
		c.dispatch(host, hostipc.Message{ChatID: id, Chat: &r})
		select {
		case msg := <-host.out:
			if msg.ChatID != id || msg.ChatReply.Response.Error == nil || msg.ChatReply.Response.Error.Code != "busy" {
				t.Fatalf("expected busy for %s, got %+v", r.Action, msg)
			}
		default:
			t.Fatalf("unexpected admission for %+v", r)
		}
	}
	var shared []heldChatCall
	for range 4 {
		shared = append(shared, start(wire.Request{Action: "inbox", Target: target}))
	}
	for _, variant := range []string{"thumbnail", "original", "pixel"} {
		expectBusy(wire.Request{Action: "image_read", Target: target,
			Transfer: &wire.ImageTransfer{ID: model.ID(), Variant: variant}})
	}
	history := preview
	history.Conversation = model.ID()
	expectBusy(history)
	for range 4 {
		shared = append(shared, start(wire.Request{Action: "list", Target: target}))
	}
	expectBusy(wire.Request{Action: "list", Target: target})
	first := start(preview)
	expectBusy(preview)
	close(first.release)
	select {
	case <-first.ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("preview did not finish")
	}
	// The next chunk must be admitted while all eight shared calls still wait.
	preview.Transfer = &wire.ImageTransfer{ID: preview.Transfer.ID, Variant: "preview", Offset: wire.ImageChunk}
	close(start(preview).release)
	for _, call := range shared {
		close(call.release)
	}
	c.wg.Wait()
	if c.draftPreview || c.inflight != 0 || c.reads != 0 {
		t.Fatal("preview and shared work did not release their slots")
	}
}

func TestChatHistorySwitchKeepsCurrentPagesAndIndependentWork(t *testing.T) {
	c, _, start := holdChatCalls(t)
	target := wire.Target{Node: model.ID(), Role: wire.DefaultRole}
	page := wire.Request{Action: "history", Target: target, Conversation: model.ID()}
	latest := start(page)
	page.Offset = 50
	older := start(page)
	close(start(wire.Request{Action: "peer_hello", Target: target}).release)
	close(start(wire.Request{Action: "select", Target: target, Conversation: model.ID()}).release)
	if latest.ctx.Err() != nil || older.ctx.Err() != nil {
		t.Fatal("a same-target handshake, title refresh or pagination interrupted history")
	}
	close(start(wire.Request{Action: "select", Target: target}).release)
	if latest.ctx.Err() != context.Canceled || older.ctx.Err() != context.Canceled {
		t.Fatal("clearing the selection should cancel both old pages")
	}
	close(latest.release)
	close(older.release)
	c.wg.Wait()
	request := wire.Request{Action: "enqueue", Target: target, Conversation: model.ID(), Operation: model.ID(), Text: "test"}
	send := start(request)
	request.Action, request.Text = "reconcile", ""
	check := start(request)
	page.Offset = 0
	history := start(page)
	other := wire.Target{Node: target.Node, Role: "teacher"}
	close(start(wire.Request{Action: "peer_hello", Target: other}).release)
	if history.ctx.Err() != context.Canceled || check.ctx.Err() != nil || send.ctx.Err() != nil {
		t.Fatal("a role switch must only cancel history")
	}
	close(history.release)
	close(check.release)
	close(send.release)
	c.wg.Wait()
}
