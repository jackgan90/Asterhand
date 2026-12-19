package conversation

import (
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

func TestRoleRoutingAndAuthorIdentity(t *testing.T) {
	node, op := model.ID(), model.ID()
	roles := wire.Roles{{Role: "teacher", Name: "Assistant", Default: true}, {Role: "ci", Name: "Assistant"}}
	teacher, ci := roles.Resolve(node, ""), roles.Resolve(node, "ci")
	if teacher.Role != "teacher" || !roles.Contains(ci.Role) || ConversationID(teacher, op) == ConversationID(ci, op) {
		t.Fatal("display names or operation IDs aliased two roles")
	}
	if err := (Request{Action: "list", Target: ci}).Validate(); err == nil {
		t.Fatal("test role was published in production")
	}
	old := wire.PublishedRoles().Resolve(node, "")
	if !(Binding{}).matchesRole(old.Role) || (Binding{}).matchesRole(teacher.Role) {
		t.Fatal("legacy binding must stay with the original assistant")
	}
	binding := createRecord(teacher, "", op, Descriptor{}).Binding
	if !binding.matchesRole(teacher.Role) || binding.matchesRole(ci.Role) {
		t.Fatal("role was not bound to the runtime conversation")
	}
	if old.Role != DefaultRole || len(wire.PublishedRoles()) != 1 {
		t.Fatal(old)
	}
	for _, r := range []Request{
		{Action: "list", Target: old, JoinShared: true},
		{Action: "connection", Target: old, RelationNode: node},
		{Action: "list", Target: old, RelationNode: "bad"},
		{Action: "list", Target: old, Membership: "unknown"},
		{Action: "history", Target: old, Conversation: op, Membership: "former"},
		{Action: "history", Target: old, Automation: true, Conversation: op},
	} {
		if r.Validate() == nil {
			t.Fatal("accepted extra fields", r.Action)
		}
	}
}

func TestMembershipFilterPrecedesPagination(t *testing.T) {
	s, db := newFixtureService(t, &fixtureRuntime{})
	peer := model.Peer{ID: model.ID(), Name: "Studio", PairID: model.ID(), Chat: true}
	if err := db.Put("peer", peer.ID, peer); err != nil {
		t.Fatal(err)
	}
	var oldest string
	for i := 0; i <= 50; i++ {
		record := createRecord(s.Target(), "", model.ID(), Descriptor{})
		record.HasActivity = true
		record.Conversation.UpdatedAt = time.Unix(int64(i+1), 0).UTC()
		if err := s.catalog.saveConversation(record); err != nil {
			t.Fatal(err)
		}
		pair := peer.PairID
		if i == 0 {
			oldest, pair = record.Conversation.ID, model.ID()
		}
		if err := db.Put("chat-peer-owner", record.Conversation.ID, peer.ID+"."+pair); err != nil {
			t.Fatal(err)
		}
	}
	list := func(mode string) []Conversation {
		t.Helper()
		r, err := s.Call(t.Context(), Request{Action: "list", Target: s.Target(), RelationNode: peer.ID, Membership: mode})
		if err != nil {
			t.Fatal(err)
		}
		if r.FormerSources[peer.ID] != peer.Name {
			t.Fatal("missing participant from an older page", r.FormerSources)
		}
		return r.Conversations
	}
	if rows := list(""); len(rows) != 50 || rows[49].ID == oldest {
		t.Fatal("expected a full first page of newer conversations")
	}
	if rows := list("former"); len(rows) != 1 || rows[0].ID != oldest || !rows[0].PastMembership || !rows[0].AccessClosed {
		t.Fatal("old membership not found", rows)
	}
}

func TestHistoryAuthorIndexOnlyUsesMatchingTurns(t *testing.T) {
	target := Target{Node: model.ID(), Role: DefaultRole}
	peer, id := model.ID(), model.ID()
	for _, tc := range []struct {
		source     string
		depth      uint8
		automation bool
		want       Author
	}{
		{"", 0, false, Author{AuthorNode: target.Node, AuthorKind: "user"}},
		{peer + ".pair", 0, false, Author{AuthorNode: peer, AuthorKind: "user"}},
		{peer + ".pair", 1, false, Author{AuthorNode: peer, AuthorKind: "agent", AuthorRole: DefaultRole}},
		{peer + ".pair", 0, true, Author{AuthorNode: peer, AuthorKind: "automation"}},
	} {
		var p participants
		record := turnRecord{Target: target, Source: tc.source, DelegationDepth: tc.depth, Turn: Turn{ID: model.ID(), Conversation: id, UserMessage: model.ID()}}
		record.Turn.Author = turnAuthor(target, tc.source, "", tc.depth, tc.automation)
		record.restoreAuthor()
		p.remember(record.Turn)
		for _, m := range []Message{{Role: "user", Turn: record.Turn.ID}, {Role: "user", ID: record.Turn.UserMessage}} {
			p.annotate(id, target, &m)
			if m.Author != tc.want {
				t.Fatalf("%+v want %+v", m.Author, tc.want)
			}
			p.annotate(model.ID(), target, &m)
			if m.AuthorKind != "unknown" || m.AuthorNode != "" {
				t.Fatal("cross-conversation lookup", m)
			}
		}
	}
}

func TestLegacyAuthorKeepsKnownOriginWithoutInventingUser(t *testing.T) {
	node := model.ID()
	r := turnRecord{Source: node + ".pair", Target: Target{Node: model.ID(), Role: DefaultRole}}
	r.restoreAuthor()
	if r.Turn.AuthorNode != node || r.Turn.AuthorKind != "unknown" {
		t.Fatal(r.Turn.Author)
	}
	r.Turn.Author = Author{}
	r.DelegationDepth = 1
	r.restoreAuthor()
	if r.Turn.AuthorKind != "agent" || r.Turn.AuthorRole != DefaultRole {
		t.Fatal(r.Turn.Author)
	}
}
