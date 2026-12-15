package quickinput

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestClosedWindowApprovalAndAdvisorySignals(t *testing.T) {
	c := &Controller{}
	alerts := 0
	c.SetApprovalNotifier(func() { alerts++ })
	c.ApprovalPending()
	if alerts != 1 || c.surface != nil {
		t.Fatal("closed-window notification must not create a surface")
	}
	s := &remoteSurface{session: model.ID(), out: make(chan hostipc.Message, 3), done: make(chan struct{})}
	c.surface = s
	id := model.ID()
	c.ChatChanged(id)
	c.ApprovalPending()
	for _, kind := range []hostipc.Kind{hostipc.ChatChanged, hostipc.ReplyCompleted, hostipc.ChatChanged} {
		msg := <-s.out
		if msg.Kind != kind || msg.Validate(false) != nil || msg.Validate(true) == nil {
			t.Fatalf("invalid signal or sender: %+v", msg)
		}
		if kind == hostipc.ChatChanged && msg.ChatID != id {
			t.Fatalf("mismatched conversation %q", msg.ChatID)
		}
		msg.Text = "not a command"
		if msg.Validate(false) == nil {
			t.Fatal("attention message carried text")
		}
		id = ""
	}
	c.stopping = true
	c.ApprovalPending()
	if alerts != 2 || len(s.out) != 0 {
		t.Fatal("notification after stop")
	}
}

type reviewSurface struct {
	testSurface
	reviews int
	views   []bool
}

func (s *reviewSurface) OpenWorkspace(unread bool) { s.views = append(s.views, unread) }

func (s *reviewSurface) ReviewApprovals() { s.reviews++ }

func TestTrayApprovalActivationDoesNotToggleOrRegister(t *testing.T) {
	c := New(t.TempDir())
	t.Cleanup(c.Close)
	c.captureIntent = func() activationIntent { return testActivation{} }
	c.status.Supported = true
	c.UseTrayOnly()
	v := &reviewSurface{}
	c.factory = func() (Surface, error) { return v, nil }
	for range 2 {
		if err := c.OpenApprovals(); err != nil {
			t.Fatal(err)
		}
	}
	if v.reviews != 2 || v.toggles != 0 || c.active != 0 {
		t.Fatalf("unexpected surface activation: %+v", v)
	}
	for _, unread := range []bool{false, true} {
		if err := c.OpenWorkspace(unread); err != nil {
			t.Fatal(err)
		}
	}
	if len(v.views) != 2 || v.views[0] || !v.views[1] || v.toggles != 0 {
		t.Fatalf("wrong navigation: %+v", v)
	}
	for _, kind := range []hostipc.Kind{hostipc.OpenWorkspace, hostipc.OpenInbox} {
		m := hostipc.Message{Version: hostipc.Version, Session: model.ID(), Kind: kind, Request: 1}
		if m.Validate(false) != nil || m.Validate(true) == nil {
			t.Fatal("workspace activation must be parent-only", kind)
		}
		m.Text = "not navigation"
		if m.Validate(false) == nil {
			t.Fatal("extra activation text", kind)
		}
	}
	m := hostipc.Message{Version: hostipc.Version, Session: model.ID(), Kind: hostipc.ReviewApprovals, Request: 1}
	if m.Validate(false) != nil || m.Validate(true) == nil {
		t.Fatal("review activation must be parent-only")
	}
	m.Text = "arbitrary command"
	if m.Validate(false) == nil {
		t.Fatal("review activation accepted a payload")
	}
}

func TestReplyCompletionUsesCurrentHostWithoutCreatingOrActivating(t *testing.T) {
	c := &Controller{}
	c.ReplyCompleted() // No host: no creation, caching, or activation.
	surface := &remoteSurface{session: "session-completion", out: make(chan hostipc.Message, 1), done: make(chan struct{})}
	c.surface = surface
	c.ReplyCompleted()
	message := <-surface.out
	if message.Kind != hostipc.ReplyCompleted || message.Validate(false) != nil {
		t.Fatal("invalid completion message", message)
	}
	surface.out <- message
	c.ReplyCompleted() // Full optional notification queue must not close the host.
	select {
	case <-surface.done:
		t.Fatal("attention killed host")
	default:
	}
	<-surface.out
	c.stopping = true
	c.ReplyCompleted()
	if len(surface.out) != 0 {
		t.Fatal("notified stopping host")
	}
	c.stopping = false
	close(surface.done)
	c.ReplyCompleted()
	if len(surface.out) != 0 {
		t.Fatal("notified closed host")
	}
}
