package app

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
)

func TestPeerInboxTracksOnlyOriginalPairingAndReader(t *testing.T) {
	left, b, rt := pairedChatFixture(t)
	a := left.app
	remote := chatRouter{a}
	target := b.Chat.Target()
	inbox := conversation.Request{Action: "inbox", Target: target}
	sent, err := a.sendNodeChat(t.Context(), target.Node, "", model.ID(), "hello")
	if err != nil {
		t.Fatal(err)
	}
	id := sent.Conversation.ID
	readSubmission(t, rt)
	await(t, "fast reply visible without opening history", func() bool {
		r, err := remote.Call(t.Context(), inbox)
		return err == nil && r.Inbox != nil && r.Inbox.UnreadCount == 1 && r.Inbox.Latest != nil &&
			r.Inbox.Latest.ID == id && r.Inbox.Latest.ActivitySeq == 2 && r.Inbox.Latest.ActivityKind == "assistant"
	})
	req := conversation.Request{Action: "history", Target: target, Conversation: id}
	page, err := remote.Call(t.Context(), req)
	if err != nil || !page.Conversation.Unread || page.Conversation.ActivitySeq != 2 {
		t.Fatal(page.Conversation, err)
	}
	ack := conversation.Request{Action: "mark_read", Target: target, Conversation: id, ActivitySeq: 2}
	if _, err := remote.Call(t.Context(), ack); err != nil {
		t.Fatal(err)
	}
	if r, err := remote.Call(t.Context(), inbox); err != nil || r.Inbox.UnreadCount != 0 {
		t.Fatal("remote position", r, err)
	}
	if r, err := b.Chat.Call(t.Context(), inbox); err != nil || r.Inbox.UnreadCount != 1 {
		t.Fatal("remote acknowledgement changed local position", r, err)
	}
	// Neither a private result nor its counter is visible to the peer.
	local, err := b.Chat.Call(t.Context(), conversation.Request{Action: "create", Target: target, Operation: model.ID()})
	if err != nil {
		t.Fatal(err)
	}
	result := conversation.ResultMessage{ID: model.ID(), Conversation: local.Conversation.ID, Kind: "command", Text: "private result"}
	if err := b.Chat.AppendResult(result); err != nil {
		t.Fatal(err)
	}
	if r, err := remote.Call(t.Context(), inbox); err != nil || r.Inbox.UnreadCount != 0 {
		t.Fatal("private result exposed", r, err)
	}
	private := ack
	private.Conversation, private.ActivitySeq = result.Conversation, 1
	if _, err := remote.Call(t.Context(), private); err == nil {
		t.Fatal("peer marked an unrelated chat read")
	}

	changeIncoming(t, b, a, false, false)
	if _, err := remote.Call(t.Context(), inbox); err == nil {
		t.Fatal("closed pairing read notifications")
	}
	result.ID, result.Conversation = model.ID(), id
	if err := b.Chat.AppendResult(result); err != nil {
		t.Fatal(err)
	}
	changeIncoming(t, b, a, true, false)
	r, err := remote.Call(t.Context(), inbox)
	if err != nil || r.Inbox.UnreadCount != 1 || r.Inbox.Latest.ID != id || r.Inbox.Latest.ActivitySeq != 3 ||
		r.Inbox.Latest.Preview != "" || r.Inbox.Latest.ActivityKind != "result" {
		t.Fatal("missed offline result", r, err)
	}
	peer, err := b.Peers.Get(a.Chat.Target().Node)
	if err != nil {
		t.Fatal(err)
	}
	peer.PairID = model.ID()
	if err := b.Store.Put("peer", peer.ID, peer); err != nil {
		t.Fatal(err)
	}
	if r, err := b.peerConversation(t.Context(), peer, inbox); err != nil || r.Inbox.UnreadCount != 0 {
		t.Fatal("replacement pairing inherited unread chat", r, err)
	}
	if _, err := b.peerConversation(t.Context(), peer, ack); err == nil {
		t.Fatal("replacement pairing acknowledged an old chat")
	}
}
