package app

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/prompt"
)

type chatRouter struct{ a *App }

func deniedChat() error { return conversation.FailKey("forbidden", "err.peer.chat_denied") }

func (router chatRouter) Call(ctx context.Context, r conversation.Request) (conversation.Response, error) {
	a := router.a
	var resp conversation.Response
	if err := r.Validate(); err != nil {
		return resp, err
	}
	if r.Action == "peer_hello" {
		a.peerMedia.resetReads()
	}
	if r.Action == "hello" || r.Target == a.Chat.Target() {
		if r.Action == "peer_hello" {
			r.Action = "hello"
			r.Target = conversation.Target{}
		}
		result, err := a.Chat.Call(ctx, r)
		if r.Action == "hello" {
			c := a.Config.Get()
			result.Nodes = []wire.NodeChoice{{Node: c.NodeID, Name: c.Name, Roles: wire.PublishedRoles()}}
			var peers []model.Peer
			if c.PeerListen != "" && a.Store.List("peer", &peers) == nil {
				for _, p := range peers {
					if !p.Revoked && p.PairID != "" {
						result.Nodes = append(result.Nodes, wire.NodeChoice{Node: p.ID, Name: p.Name, Roles: wire.PublishedRoles()})
					}
				}
			}
		}
		return result, err
	}
	resp.Target = r.Target
	if a.Config.Get().PeerListen == "" {
		return resp, conversation.FailKey("forbidden", "err.app.peer_listen_disabled")
	}
	if !peerAction(r) && !outgoingImageDraft(r) {
		return resp, deniedChat()
	}
	p, err := a.Peers.Get(r.Target.Node)
	if err != nil || p.Revoked || p.PairID == "" {
		return resp, deniedChat()
	}
	if outgoingImageDraft(r) {
		return a.editPeerDraft(ctx, p, r)
	}
	if r.Action == "image_read" && r.Transfer.Variant != "pixel" {
		return a.readPeerImage(ctx, p, r)
	}
	if r.Action == "enqueue" && len(r.ImageIDs) > 0 {
		return a.sendPeerImages(ctx, p, r)
	}
	return a.callPeerChat(ctx, p, r)
}

func (a *App) callPeerChat(ctx context.Context, p model.Peer, r conversation.Request) (conversation.Response, error) {
	var resp conversation.Response
	if err := a.Peers.CallChat(ctx, p, r, &resp); err != nil {
		return conversation.Response{Target: r.Target}, conversation.FailKey("unavailable", "quickinput.node.offline")
	}
	var current model.Peer
	if resp.Target != r.Target || a.Store.Get("peer", p.ID, &current) != nil || current.Revoked || current.PairID != p.PairID {
		return conversation.Response{Target: r.Target}, deniedChat()
	}
	// Only the local service can provide a choice of destinations.
	resp.Nodes = nil
	resp.PendingApprovals = nil
	if r.Action != "inbox" {
		resp.Inbox = nil
	} else if resp.Inbox != nil {
		summary := resp.Inbox
		if summary.UnreadCount < 0 || (summary.Latest == nil) != (summary.UnreadCount == 0) {
			return conversation.Response{Target: r.Target}, deniedChat()
		}
		if latest := summary.Latest; latest != nil &&
			(latest.Target != r.Target || !conversation.ValidID(latest.ID) || latest.ActivitySeq <= 0 || !latest.Unread) {
			return conversation.Response{Target: r.Target}, deniedChat()
		}
	}
	a.observePeerImageReceipts(p, &resp)
	resp.DraftImages, resp.DraftQuality, resp.GenerationEnabled = nil, "", false
	if r.Action == "peer_hello" {
		resp.DraftImages, resp.DraftQuality = a.Chat.DraftForSlot(outgoingImageOwner(p, ""), r.RestoreSlot)
	}
	if r.Action != "image_read" {
		resp.Media = nil
	}
	// Older peers can send empty assistant rows. Never render a peer's
	// approval controls, even if it uses a different display policy.
	filterPeerDisplay(&resp)
	if resp.Error != nil {
		return resp, resp.Error
	}
	return resp, nil
}

func peerAction(r conversation.Request) bool {
	if r.JoinShared || r.RelationNode != "" {
		return false
	}
	if r.ImagePrompt != "" || (len(r.ImageIDs) != 0 || r.Quality != "") && r.Action != "enqueue" || r.Transfer != nil && r.Action != "image_read" {
		return false
	}
	switch r.Action {
	case "image_read":
		return conversation.ValidID(r.Conversation) && r.Transfer != nil
	case "peer_hello", "list", "inbox", "mark_read", "connect", "connection", "prepare", "enqueue", "history", "select", "queue", "queue_item", "message", "reconcile", "results":
		return true
	case "cancel":
		return r.Operation != ""
	}
	return false
}

func (a *App) checkChatTurn(source, grant string) (bool, bool) {
	id, pair, ok := strings.Cut(source, ".")
	var p model.Peer
	if !ok || pair == "" || a.Config.Get().PeerListen == "" || a.Store.Get("peer", id, &p) != nil || p.PairID != pair || p.Revoked || !p.Chat {
		return false, false
	}
	return true, grant != "" && p.ExecutionGrant() == grant && p.Execute
}

func (a *App) receiveChat(w http.ResponseWriter, r *http.Request, p model.Peer) {
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	var request conversation.Request
	if err := read(w, r, &request); err != nil {
		a.fail(w, r, 400, err)
		return
	}
	resp, err := a.peerConversation(r.Context(), p, request)
	resp.Target = a.Chat.Target()
	if err != nil {
		resp.Error = conversation.PublicError(err)
	}
	send(w, 200, resp)
}

func (a *App) peerConversation(ctx context.Context, p model.Peer, r conversation.Request) (conversation.Response, error) {
	var empty conversation.Response
	if err := r.Validate(); err != nil {
		return empty, err
	}
	if !peerAction(r) || r.Target != a.Chat.Target() || !p.Chat || p.Revoked || p.PairID == "" {
		return empty, deniedChat()
	}
	source := p.ID + "." + p.PairID
	if p.Execute {
		r.Grant = p.ExecutionGrant()
		if p.Approve {
			r.ApprovalRevision = p.Revision
		}
	}
	if ok, _ := a.checkChatTurn(source, r.Grant); !ok {
		return empty, deniedChat()
	}
	// Older senders only marked the operation. Keep that marker restrictive.
	if r.Action == "enqueue" && strings.HasPrefix(r.Operation, "agent_") {
		r.DelegationDepth = 1
	}
	r.Source = source
	owns := func(id string) bool {
		return a.ownsPeerConversation(source, id)
	}
	switch r.Action {
	case "peer_hello":
		r.Action = "hello"
		r.Target = conversation.Target{}
	case "prepare":
		// Scope idempotent creation to this pairing, including re-pairs of the same device.
		r.Operation = model.Hash([]string{source, r.Operation})[:32]
		id := conversation.ConversationID(r.Target, r.Operation)
		if err := a.Store.Put("chat-peer-owner", id, source); err != nil {
			return empty, err
		}
	case "list":
		ids, e := a.Store.ConversationIDsForPeer(source)
		if e != nil {
			return empty, e
		}
		owns = func(id string) bool { return ids[id] }
		r.Include = owns
	default:
		if r.Conversation != "" && !owns(r.Conversation) {
			return empty, deniedChat()
		}
	}
	if r.Action == "image_read" || len(r.ImageIDs) > 0 {
		r.ImageOwner = incomingImageOwner(source, r.Conversation)
	}
	resp, err := a.Chat.Call(ctx, r)
	if ok, _ := a.checkChatTurn(source, r.Grant); !ok {
		return empty, deniedChat()
	}
	filterPeerChat(&resp, owns)
	return resp, err
}

func filterPeerChat(resp *conversation.Response, owns func(string) bool) {
	resp.PendingApprovals = nil
	resp.Nodes = nil
	resp.Prompt = prompt.Application{}
	resp.ExecutionMode = ""
	resp.GenerationEnabled = false
	resp.DraftImages = nil
	resp.DraftQuality = ""
	if !owns(resp.ActiveConversation) {
		resp.ActiveConversation = ""
		resp.Busy = false
	}
	cleanTurn := func(t *conversation.Turn) {
		if t != nil {
			t.Prompt = prompt.Application{}
			t.Provider = ""
			t.Model = ""
		}
	}
	cleanTurn(resp.Turn)
	if q := resp.Queue; q != nil {
		if q.Active != nil && !owns(q.Active.Conversation) {
			q.Active = nil
		}
		cleanTurn(q.Active)
		exclude := func(item conversation.QueueItem) bool { return !owns(item.Conversation) }
		q.Entries = slices.DeleteFunc(q.Entries, exclude)
		q.Failures = slices.DeleteFunc(q.Failures, exclude)
		for _, items := range [][]conversation.QueueItem{q.Entries, q.Failures} {
			for i := range items {
				items[i].Images = nil
				cleanTurn(items[i].Turn)
			}
		}
	}
	if item := resp.QueueItem; item != nil {
		cleanTurn(item.Turn)
	}
	filterPeerDisplay(resp)
}
