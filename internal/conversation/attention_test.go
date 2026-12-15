package conversation

import (
	"slices"
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
)

func TestConversationWakeVersionScopedAcrossFastTurn(t *testing.T) {
	runtime := &fixtureRuntime{observation: Observation{Accepted: true, Stopped: true, Saved: true, Run: "completed"}}
	s, _ := newFixtureService(t, runtime)
	id, other := createFixture(t, s), createFixture(t, s)
	version := func(id string) string {
		response, err := s.Call(t.Context(), Request{Action: "results", Target: s.Target(), Conversation: id})
		if err != nil || response.Results == nil || response.Results.ConversationVersion == "" {
			t.Fatalf("missing activity version: %+v, %v", response, err)
		}
		return response.Results.ConversationVersion
	}
	before, unchanged := version(id), version(other)
	history, err := s.Call(t.Context(), Request{Action: "history", Target: s.Target(), Conversation: id})
	if err != nil || history.ConversationVersion != before {
		t.Fatalf("mismatched baseline: %q and %q (%v)", history.ConversationVersion, before, err)
	}
	var changed []string
	s.SetChangeHandler(func(id string) { changed = append(changed, id) })
	op := model.ID()
	if _, err := s.Call(t.Context(), Request{Action: "submit", Operation: op, Target: s.Target(), Conversation: id, Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	running := version(id)
	if _, _, err := s.reconcile(t.Context(), op); err != nil {
		t.Fatal(err)
	}
	after := version(id)
	if before == running || running == after || before == after || after != version(id) || unchanged != version(other) {
		t.Fatal("missed a turn, unstable revision or leaked unrelated activity")
	}
	if !slices.Equal(changed, []string{id, id}) {
		t.Fatalf("change signals: %v", changed)
	}
}

func TestLocalResultVersionFollowsSharedAccess(t *testing.T) {
	s, records := newFixtureService(t, &fixtureRuntime{})
	id := createFixture(t, s)
	peer := model.Peer{ID: model.ID(), PairID: model.ID()}
	source := peer.ID + "." + peer.PairID
	if err := records.Put("chat-peer-owner", id, source); err != nil {
		t.Fatal(err)
	}
	check := func(chat bool) string {
		t.Helper()
		peer.Chat = chat
		if err := records.Put("peer", peer.ID, peer); err != nil {
			t.Fatal(err)
		}
		req := Request{Action: "results", Target: s.Target(), Conversation: id}
		result, err := s.Call(t.Context(), req)
		if err != nil || result.Results == nil {
			t.Fatalf("results: %+v, %v", result, err)
		}
		req.Action = "history"
		history, err := s.Call(t.Context(), req)
		if err != nil || history.Conversation == nil || history.Conversation.AccessClosed == chat ||
			history.ConversationVersion != result.Results.ConversationVersion {
			t.Fatalf("history disagrees with result version: %+v, %v", history, err)
		}
		return history.ConversationVersion
	}
	open := check(true)
	if check(false) == open || check(true) != open {
		t.Fatal("local viewer missed a permission change")
	}
}
