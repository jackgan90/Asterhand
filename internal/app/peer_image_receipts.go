package app

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

type peerImageOperation struct{ node, pair, role, conversation, operation string }
type peerImageReceipt struct {
	owner   string
	ids     []string
	expires time.Time
}

// Sender-side draft IDs are opaque to the receiver. Keep the binding even if
// the window is rebuilt or its composer changes before the receipt arrives.
func (m *peerMedia) trackImages(key peerImageOperation, owner string, ids []string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.receipts == nil {
		m.receipts = make(map[peerImageOperation]peerImageReceipt)
	}
	now := time.Now()
	for op, v := range m.receipts {
		if now.After(v.expires) {
			delete(m.receipts, op)
		}
	}
	if old, ok := m.receipts[key]; ok {
		return old.owner == owner && slices.Equal(old.ids, ids)
	}
	if len(m.receipts) >= 64 {
		return false
	}
	m.receipts[key] = peerImageReceipt{owner, slices.Clone(ids), now.Add(24 * time.Hour)}
	return true
}

func (m *peerMedia) forget(key peerImageOperation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.receipts, key)
}

func (a *App) observePeerImageReceipts(p model.Peer, resp *conversation.Response) {
	if resp.Turn == nil && resp.QueueItem == nil && resp.Queue == nil {
		return
	}
	m := &a.peerMedia
	m.mu.Lock()
	if len(m.receipts) == 0 {
		m.mu.Unlock()
		return
	}
	var confirmed []peerImageReceipt
	roleID := resp.Target.Role
	if roleID == "" {
		roleID = wire.DefaultRole
	}
	observe := func(turn *wire.Turn) {
		if turn == nil || turn.Delivery != "queued" && turn.Delivery != "accepted" && turn.Delivery != "rejected" {
			return
		}
		key := peerImageOperation{p.ID, p.PairID, roleID, turn.Conversation, turn.Operation}
		if receipt, ok := m.receipts[key]; ok {
			delete(m.receipts, key)
			if turn.Delivery != "rejected" {
				confirmed = append(confirmed, receipt)
			}
		}
	}
	observe(resp.Turn)
	if resp.QueueItem != nil {
		observe(resp.QueueItem.Turn)
	}
	if q := resp.Queue; q != nil {
		observe(q.Active)
		for _, items := range [][]wire.QueueItem{q.Entries, q.Failures} {
			for i := range items {
				observe(items[i].Turn)
			}
		}
	}
	m.mu.Unlock()
	for _, receipt := range confirmed {
		a.Chat.ClearSentImages(receipt.owner, receipt.ids)
	}
}

func (a *App) clearPeerMedia(p model.Peer) {
	a.peerMedia.mu.Lock()
	for key := range a.peerMedia.receipts {
		if key.node == p.ID && key.pair == p.PairID {
			delete(a.peerMedia.receipts, key)
		}
	}
	a.peerMedia.mu.Unlock()
	a.peerMedia.resetReads()
	if a.Chat != nil {
		a.Chat.DiscardIncomingImages(incomingImageOwner(p.ID+"."+p.PairID, ""))
	}
}

func validPeerImageHeader(h peerImageHeader, n int, size int64) bool {
	if !conversation.ValidID(h.Conversation) {
		return false
	}
	if len(h.DiscardIDs) > 0 {
		if h.Probe || len(h.DiscardIDs) > wire.MaxImages || h.Size != 0 || int64(n) != size {
			return false
		}
		for _, id := range h.DiscardIDs {
			if !conversation.ValidID(id) {
				return false
			}
		}
		return true
	}
	if h.Size <= 0 || h.Size > chatmedia.MaxBytes {
		return false
	}
	if h.Probe {
		return int64(n) == size
	}
	return int64(n+h.Size) == size
}

// Discard is best effort. Only a batch that was never submitted or was
// explicitly refused can be released; an ambiguous enqueue must reconcile.
func (a *App) discardPeerUploads(ctx context.Context, p model.Peer, roleID, conv string, ids []string) {
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	header := peerImageHeader{Role: roleID, Conversation: conv, DiscardIDs: ids}
	var reply peerImageReply
	_ = a.Peers.SendChatImage(ctx, p, header, strings.NewReader(""), 0, &reply)
}
