package quickinput

import (
	"context"
	"slices"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestPeerSelectionAndPendingReceiptSurviveHostReplacement(t *testing.T) {
	local, peer := wire.Target{Node: model.ID()}, wire.Target{Node: model.ID()}
	conversation, operation, other := model.ID(), model.ID(), model.ID()
	intent := func(node, op string, order uint64) *chatSubmission {
		return &chatSubmission{node: node, order: order, accepted: true,
			identity: hostipc.PendingSubmission{Operation: op, Conversation: conversation},
			digest:   model.Digest([]byte("draft")), parentRevision: 2}
	}
	c := &chatController{selectedNode: peer.Node, selected: conversation, pending: map[string]*chatSubmission{
		operation: intent(peer.Node, operation, 1), other: intent(local.Node, other, 2),
	}}
	host := &remoteSurface{session: model.ID(), draft: &Draft{text: "draft", revision: 2}}
	discovery := c.decorate(host, wire.Request{Action: "hello"}, wire.Response{Target: local}, model.ID())
	if discovery.SelectedNode != peer.Node || discovery.Pending != nil || discovery.Selected != "" || discovery.ClearSequence != nil {
		t.Fatalf("applied local state to the remote draft: %+v", discovery)
	}
	hello := wire.Request{Action: "peer_hello", Target: peer}
	reply := c.decorate(host, hello, wire.Response{Target: peer}, model.ID())
	if reply.Selected != conversation || reply.Pending == nil || reply.Pending.Operation != operation ||
		reply.ClearSequence == nil || *reply.ClearSequence != 2 {
		t.Fatalf("lost remote selection or receipt: %+v", reply)
	}
}

type offlinePeerTransport struct{ local wire.Target }

func TestRoleSelectionAndDirectoryReadsDoNotAcknowledgeDraft(t *testing.T) {
	node, conversation, op := model.ID(), model.ID(), model.ID()
	same := wire.Target{Node: node, Role: "teacher"}
	other := wire.Target{Node: node, Role: wire.DefaultRole}
	host := &remoteSurface{session: model.ID()}
	c := &chatController{selectedNode: node, selectedRole: same.Role, selected: conversation,
		pending: map[string]*chatSubmission{op: {node: node, identity: hostipc.PendingSubmission{
			Operation: op, Conversation: conversation, Role: same.Role}, host: host.session, sequence: 3}}}
	discovery := c.decorate(host, wire.Request{Action: "hello"}, wire.Response{Target: other}, model.ID())
	if discovery.SelectedNode != node || discovery.SelectedRole != same.Role || discovery.Pending != nil {
		t.Fatalf("lost role: %+v", discovery)
	}
	for _, action := range []string{"list", "pending_approvals", "queue_item"} {
		target := same
		if action == "queue_item" {
			target = other
		}
		reply := c.decorate(host, wire.Request{Action: action}, wire.Response{Target: target,
			Turn: &wire.Turn{Conversation: conversation, Operation: op, Delivery: "accepted"}}, model.ID())
		if reply.Pending != nil || reply.ClearSequence != nil || c.pending[op].accepted {
			t.Fatalf("background read changed foreground receipt: %+v", reply)
		}
	}
	restored := c.decorate(host, wire.Request{Action: "peer_hello"}, wire.Response{Target: same}, model.ID())
	if restored.Pending == nil || restored.Pending.Role != same.Role || restored.Selected != conversation {
		t.Fatalf("lost selected role receipt: %+v", restored)
	}
}

func (t offlinePeerTransport) Call(_ context.Context, req wire.Request) (wire.Response, error) {
	if req.Target != t.local {
		return wire.Response{Target: req.Target}, wire.FailKey("unavailable", "quickinput.node.offline")
	}
	return wire.Response{Target: t.local}, nil
}

func TestPeerChoiceSurvivesOfflineHelloAndExplicitLocalReselection(t *testing.T) {
	local := wire.Target{Node: model.ID(), Role: wire.DefaultRole}
	peer := wire.Target{Node: model.ID(), Role: wire.DefaultRole}
	c := &chatController{client: offlinePeerTransport{local}, ctx: t.Context(), selectedNode: local.Node, selected: model.ID(), selectionRequest: "old"}
	host := &remoteSurface{session: model.ID(), out: make(chan hostipc.Message, 2), done: make(chan struct{})}
	choose := func(target wire.Target) {
		r := wire.Request{Action: "peer_hello", Target: target}
		c.dispatch(host, hostipc.Message{ChatID: model.ID(), Chat: &r})
		c.wg.Wait()
	}
	discovery := func() hostipc.ChatReply {
		return c.decorate(host, wire.Request{Action: "hello"}, wire.Response{Target: local}, model.ID())
	}
	choose(peer)
	c.decorate(host, wire.Request{Action: "history"}, wire.Response{Target: local, Conversation: &wire.Conversation{ID: model.ID()}}, "old")
	if reply := discovery(); reply.SelectedNode != peer.Node || reply.Selected != "" {
		t.Fatalf("offline choice lost: %+v", reply)
	}
	choose(local)
	if reply := discovery(); reply.SelectedNode != "" || reply.Selected != "" {
		t.Fatalf("restored a stale peer after local reselection: %+v", reply)
	}
}

func TestLostImageReceiptUsesLocalIDsAcrossHostReplacement(t *testing.T) {
	local := wire.Target{Node: model.ID(), Role: wire.DefaultRole}
	peer := wire.Target{Node: model.ID(), Role: wire.DefaultRole}
	ids := []string{model.ID(), model.ID()}
	request := wire.Request{Target: peer, Action: "enqueue", Operation: model.ID(), Conversation: model.ID(),
		Text: "first", ImageIDs: slices.Clone(ids)}
	c := &chatController{client: offlinePeerTransport{local}, ctx: t.Context(), selectedNode: peer.Node, pending: map[string]*chatSubmission{}}
	old := &remoteSurface{session: model.ID(), out: make(chan hostipc.Message, 1), done: make(chan struct{})}
	c.dispatch(old, hostipc.Message{ChatID: model.ID(), Chat: &request, Sequence: 1, Revision: 1})
	c.wg.Wait()
	if result := (<-old.out).ChatReply; result.Pending == nil || len(result.ClearImageIDs) > 0 {
		t.Fatalf("lost reply cleared a pending image: %+v", result)
	}
	// The pending submission must retain a snapshot of sender-side IDs.
	request.ImageIDs[0] = model.ID()
	host := &remoteSurface{session: model.ID(), draft: &Draft{text: "new text", revision: 2}}
	handshake := c.decorate(host, wire.Request{Action: "peer_hello", Target: peer}, wire.Response{Target: peer}, model.ID())
	if len(handshake.PendingImages) != 1 || !slices.Equal(handshake.PendingImages[0].ImageIDs, ids) || handshake.PendingImages[0].Operation != request.Operation {
		t.Fatalf("lost unresolved image identities: %+v", handshake.PendingImages)
	}
	checkReceipt := func(node wire.Target, op, conv, delivery string) hostipc.ChatReply {
		item := &wire.QueueItem{Kind: "send", Operation: op, Conversation: conv, Images: []wire.Image{{ID: model.ID()}},
			Turn: &wire.Turn{Operation: op, Conversation: conv, Delivery: delivery}}
		return c.decorate(host, wire.Request{Action: "queue_item", Target: node}, wire.Response{Target: node, QueueItem: item}, model.ID())
	}
	for _, reply := range []hostipc.ChatReply{
		checkReceipt(local, request.Operation, request.Conversation, "accepted"),
		checkReceipt(peer, model.ID(), request.Conversation, "accepted"),
		checkReceipt(peer, request.Operation, model.ID(), "queued"),
		checkReceipt(peer, request.Operation, request.Conversation, "unknown"),
		checkReceipt(peer, request.Operation, request.Conversation, "rejected"),
	} {
		if len(reply.ClearImageIDs) > 0 {
			t.Fatalf("unrelated or unconfirmed receipt cleared a draft: %+v", reply)
		}
	}
	got := checkReceipt(peer, request.Operation, request.Conversation, "queued")
	if !slices.Equal(got.ClearImageIDs, ids) || got.ClearSequence != nil {
		t.Fatalf("lost original IDs or cleared unrelated text: %+v", got)
	}
	recovered := c.decorate(host, wire.Request{Action: "peer_hello", Target: peer}, wire.Response{Target: peer}, model.ID())
	if !slices.Equal(recovered.ClearImageIDs, ids) {
		t.Fatalf("targeted handshake lost confirmed image IDs: %+v", recovered)
	}
}
