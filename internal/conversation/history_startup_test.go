package conversation

import (
	"context"
	"testing"
)

type pendingHistoryRuntime struct {
	*fixtureRuntime
	ready       bool
	rolePending bool
}

func (r *pendingHistoryRuntime) PrepareRead(context.Context, Binding) (bool, error) {
	return r.ready, nil
}

func (r *pendingHistoryRuntime) History(ctx context.Context, b Binding, offset int, cursor string) (Page, error) {
	if r.rolePending {
		return Page{}, FailKey("unavailable", "err.conv.runtime.starting_draft_kept")
	}
	return r.fixtureRuntime.History(ctx, b, offset, cursor)
}

func TestDesktopHistoryReportsStartupAndPreservesBlockingReads(t *testing.T) {
	r := &pendingHistoryRuntime{fixtureRuntime: &fixtureRuntime{}}
	s, _ := newFixtureService(t, r.fixtureRuntime)
	s.runtime = r
	id := createFixture(t, s)
	read := Request{CallContext: CallContext{PollStartup: true}, Target: s.Target(), Action: "history", Conversation: id}
	resp, err := s.Call(t.Context(), read)
	if err == nil || PublicError(err).MessageKey != "err.conv.runtime.starting_draft_kept" || resp.Connection != "connecting" || resp.Page != nil {
		t.Fatalf("cold history should report startup, got %+v %v", resp, err)
	}
	read.PollStartup = false
	if resp, err = s.Call(t.Context(), read); err != nil || resp.Page == nil {
		t.Fatal("unexpected change to blocking read", err)
	}
	r.ready = true
	read.PollStartup = true
	r.rolePending = true
	if resp, err = s.Call(t.Context(), read); err == nil || resp.Connection != "connecting" || resp.Page != nil {
		t.Fatal("a pending role in a shared runtime must keep polling", err)
	}
	r.rolePending = false
	if resp, err = s.Call(t.Context(), read); err != nil || resp.Page == nil {
		t.Fatal("ready history unavailable", err)
	}
}
