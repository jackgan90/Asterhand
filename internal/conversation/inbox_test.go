package conversation

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
)

func TestInboxReadersHaveIndependentDurablePositions(t *testing.T) {
	rt := &fixtureRuntime{}
	s, db := newFixtureService(t, rt)
	id := createFixture(t, s)
	peer := model.Peer{ID: model.ID(), PairID: model.ID(), Chat: true}
	source := peer.ID + "." + peer.PairID
	if err := db.Put("peer", peer.ID, peer); err != nil {
		t.Fatal(err)
	}
	if err := db.Put("chat-peer-owner", id, source); err != nil {
		t.Fatal(err)
	}
	check := func(source string, seq int64, unread bool, kind, preview string) {
		t.Helper()
		list, err := s.Call(t.Context(), Request{CallContext: CallContext{Source: source}, Action: "list", Target: s.Target()})
		if err != nil || len(list.Conversations) != 1 {
			t.Fatal(list, err)
		}
		c := list.Conversations[0]
		if c.ID != id || c.ActivitySeq != seq || c.Unread != unread || c.LastActivityAt.IsZero() ||
			c.ActivityKind != kind || c.Preview != preview {
			t.Fatalf("unexpected projection: %+v", c)
		}
		r, err := s.Call(t.Context(), Request{CallContext: CallContext{Source: source}, Action: "inbox", Target: s.Target()})
		if err != nil || r.Queue != nil || r.Inbox == nil || (r.Inbox.UnreadCount == 1) != unread || (r.Inbox.Latest != nil) != unread {
			t.Fatalf("inconsistent inbox: %+v, %v", r.Inbox, err)
		}
	}
	ack := func(source string, seq int64) {
		t.Helper()
		r := Request{CallContext: CallContext{Source: source}, Action: "mark_read", Target: s.Target(), Conversation: id, ActivitySeq: seq}
		if _, err := s.Call(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	send := Request{CallContext: CallContext{Source: source}, Action: "submit", Target: s.Target(), Conversation: id, Text: "hello", Operation: model.ID()}
	if _, err := s.Call(t.Context(), send); err != nil {
		t.Fatal(err)
	}
	check("", 1, true, "user", "hello")
	check(source, 1, false, "user", "hello")
	rt.observation = Observation{Accepted: true, Saved: true, Stopped: true, Run: "completed", Preview: "Hi!\nprivate line"}
	for range 2 {
		if _, _, err := s.reconcile(t.Context(), send.Operation); err != nil {
			t.Fatal(err)
		}
	}
	ack("", 1)
	check("", 2, true, "assistant", "Hi!")
	ack("", 2)
	check("", 2, false, "assistant", "Hi!")
	check(source, 2, true, "assistant", "Hi!")
	ack(source, 2)
	send.Source, send.Operation, send.Text, send.JoinShared = "", model.ID(), "joining", true
	if _, err := s.Call(t.Context(), send); err != nil {
		t.Fatal(err)
	}
	check("", 3, false, "user", "joining")
	check(source, 3, true, "user", "joining")
	rt.observation = Observation{Accepted: true, Stopped: true, Run: "cancelled"}
	s.Close()
	s = New(s.Target().Node, db, rt)
	defer s.Close()
	check("", 3, false, "user", "joining")
	check(source, 3, true, "user", "joining")
	ack(source, 3)
	ack(source, 1)
	check(source, 3, false, "user", "joining")
}

func TestInboxResultsReorderWithoutReopeningModel(t *testing.T) {
	rt := &fixtureRuntime{}
	s, db := newFixtureService(t, rt)
	first, second := createFixture(t, s), createFixture(t, s)
	result := ResultMessage{ID: model.ID(), Conversation: second, Text: "git commit --private", Kind: "command"}
	if err := s.AppendResult(result); err != nil {
		t.Fatal(err)
	}
	result.ID, result.Conversation, result.Kind = model.ID(), first, "worker"
	for range 2 {
		if err := s.AppendResult(result); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.Call(t.Context(), Request{Action: "list", Target: s.Target()})
	if err != nil || len(list.Conversations) != 2 || list.Conversations[0].ID != first ||
		list.Conversations[0].Preview != "" || list.Conversations[0].ActivityKind != "result" {
		t.Fatal(list.Conversations, err)
	}
	// A nil runtime would panic on any model access.
	headless := New(s.Target().Node, db, nil)
	r, err := headless.Call(t.Context(), Request{Action: "inbox", Target: s.Target()})
	if err != nil || r.Inbox.UnreadCount != 2 || r.Inbox.Latest.ID != first || r.Inbox.Latest.ActivitySeq != 1 {
		t.Fatal(r.Inbox, err)
	}
	ack := Request{Action: "mark_read", Target: s.Target(), Conversation: first, ActivitySeq: 2}
	if _, err := headless.Call(t.Context(), ack); err == nil {
		t.Fatal("acknowledged a future event")
	}
	ack.ActivitySeq = 1
	if _, err := headless.Call(t.Context(), ack); err != nil {
		t.Fatal(err)
	}
	headless.runtime = rt
	headless.Close()
}

func TestActivityRejectsUnknownInputAndOmitCode(t *testing.T) {
	rt := &fixtureRuntime{loseReply: true}
	s, _ := newFixtureService(t, rt)
	id := createFixture(t, s)
	r := Request{Action: "submit", Target: s.Target(), Conversation: id, Text: "not yet confirmed", Operation: model.ID()}
	if _, err := s.Call(t.Context(), r); err == nil {
		t.Fatal("lost acknowledgement expected")
	}
	list, err := s.Call(t.Context(), Request{Action: "list", Target: s.Target()})
	if err != nil || len(list.Conversations) != 1 || list.Conversations[0].ActivitySeq != 0 || list.Conversations[0].Preview != "" {
		t.Fatal("admission alone published an activity", list, err)
	}
	rt.observation = Observation{Accepted: true, Saved: true, Stopped: true, Run: "completed", Preview: "git status"}
	if _, _, err := s.reconcile(t.Context(), r.Operation); err != nil {
		t.Fatal(err)
	}
	history, err := s.Call(t.Context(), Request{Action: "history", Target: s.Target(), Conversation: id})
	if err != nil || history.Conversation.ActivitySeq != 2 || !history.Conversation.Unread || history.Conversation.Preview != "" {
		t.Fatal(history.Conversation, err)
	}
	for _, input := range []string{"```shell\npwd", "C:\\Users\\example", "token = 1234", "git status", "Bearer abc123"} {
		if activityPreview(input) != "" {
			t.Fatal("private preview:", input)
		}
	}
}
