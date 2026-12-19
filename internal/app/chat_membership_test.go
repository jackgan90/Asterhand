package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
)

func TestSharedChatMembershipFilter(t *testing.T) {
	sender, host, rt := pairedChatFixture(t)
	target, origin := host.Chat.Target(), sender.app.Chat.Target().Node
	send := func(text string) string {
		t.Helper()
		operation := model.ID()
		r, err := sender.app.sendNodeChat(t.Context(), target.Node, "", operation, text)
		if err != nil {
			t.Fatal(err)
		}
		readSubmission(t, rt)
		await(t, "turn persisted", func() bool {
			_, result, err := host.Chat.OperationStatus(operation)
			return err == nil && result != nil && result.Persistence == "saved"
		})
		return r.Conversation.ID
	}
	check := func(mode string, want ...string) {
		t.Helper()
		r, err := host.Chat.Call(t.Context(), conversation.Request{Action: "list", Target: target, RelationNode: origin, Membership: mode})
		if err != nil || len(r.Conversations) != len(want) {
			t.Fatalf("list %q: %v %v", mode, r.Conversations, err)
		}
		for i, id := range want {
			item := r.Conversations[i]
			if item.ID != id || mode != "" && item.PastMembership != (mode == "former") || item.PastMembership && !item.AccessClosed {
				t.Fatalf("list %q: %+v, want %s", mode, item, id)
			}
		}
	}
	old := send("before leaving")
	changeIncoming(t, host, sender.app, false, false)
	check("current", old)
	check("former")
	changeIncoming(t, host, sender.app, true, false)
	leaveGroup(t, sender.app)
	waitRelation(t, host, sender.app, false)
	check("former", old)
	check("current")
	pair := pairNodes(t, &testNode{app: host, cfg: host.Config}, sender)
	current := send("after rejoining")
	check("", current, old)
	check("current", current)
	check("former", old)
	remote, err := host.peerConversation(t.Context(), pair, conversation.Request{Action: "list", Target: target})
	if err != nil || len(remote.FormerSources) != 0 || len(remote.Conversations) != 1 || remote.Conversations[0].ID != current {
		t.Fatal("peer received an unexpected directory", remote.FormerSources, remote.Conversations, err)
	}
	if _, err := host.peerConversation(t.Context(), pair, conversation.Request{Action: "list", Target: target, Membership: "former"}); err == nil {
		t.Fatal("remote request accepted a local membership filter")
	}
	checkMembershipAutomation(t, host, origin, old, current)
}

func TestFormerSourceHintsDoNotDisplaceConversations(t *testing.T) {
	r := conversation.Response{
		FormerSources: map[string]string{model.ID(): strings.Repeat("x", 128*1024)},
		Conversations: []conversation.Conversation{{ID: model.ID(), PastMembership: true}},
	}
	fitLocalDirectoryFrame(&r)
	if len(r.FormerSources) != 0 || len(r.Conversations) != 1 {
		t.Fatal("expected only the optional participant directory to be dropped")
	}
}

func checkMembershipAutomation(t *testing.T, host *App, origin, old, current string) {
	t.Helper()
	tokenFor := func(id string) string {
		_, token := grantTestAutomation(t, host, []string{"read"}, map[string][]string{"conversations": {id}})
		return token
	}
	token := tokenFor("*")
	list := func(input automation.ConversationList) automation.Response {
		return testAutomationCall(host, token, "conversations_list", "", input)
	}
	query := automation.ConversationList{RelationNode: origin, Membership: "former", Limit: 1}
	var ids []string
	for {
		r := list(query)
		var page struct {
			Items []conversation.Conversation `json:"items"`
			Next  string                      `json:"next"`
		}
		if r.Error != nil || json.Unmarshal(compactResult(r.Data), &page) != nil {
			t.Fatal(r.Error, r.Data)
		}
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
		if page.Next == "" {
			break
		}
		query.Cursor = page.Next
		switched := query
		switched.Membership = "current"
		if r := list(switched); r.Error == nil || r.Error.Code != "invalid_cursor" {
			t.Fatal("cursor reused across membership filters", r.Error)
		}
	}
	if query.Cursor == "" || len(ids) != 1 || ids[0] != old {
		t.Fatal(query, ids)
	}
	if r := list(automation.ConversationList{Membership: "other"}); r.Error == nil || r.Error.Code != "invalid_parameters" {
		t.Fatal("invalid filter accepted", r.Error)
	}
	token = tokenFor(current)
	r := list(automation.ConversationList{Membership: "former"})
	var restricted struct {
		Items []conversation.Conversation `json:"items"`
	}
	if r.Error != nil || json.Unmarshal(compactResult(r.Data), &restricted) != nil || restricted.Items == nil || len(restricted.Items) != 0 {
		t.Fatal("former filter bypassed scope", r.Error, r.Data)
	}
}
