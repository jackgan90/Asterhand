package app

import (
	"context"
	"encoding/base64"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

type peerMedia struct {
	mu       sync.Mutex
	epoch    uint64
	ranges   map[peerReadKey]peerReadRange
	receipts map[peerImageOperation]peerImageReceipt
}

type peerReadKey struct {
	node, pair, revision, role, owner, conversation string
	view                                            wire.ImageTransfer
}

type peerReadRange struct {
	next    int
	bytes   []byte
	meta    wire.Image
	final   bool
	expires time.Time
}

func (m *peerMedia) resetReads() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.epoch++
	m.ranges = nil
}

// A buffer is single-pass: only the exact next offset can consume it. A
// reopened view always checks authorization on the receiver, even within TTL.
func (m *peerMedia) take(key peerReadKey, offset int) (peerReadRange, uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	buf, ok := m.ranges[key]
	delete(m.ranges, key)
	if !ok || offset == 0 || buf.next != offset || !time.Now().Before(buf.expires) {
		return peerReadRange{}, m.epoch
	}
	return buf, m.epoch
}

func (m *peerMedia) remainder(key peerReadKey, buf peerReadRange, epoch uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.epoch != epoch {
		return
	}
	if m.ranges == nil {
		m.ranges = make(map[peerReadKey]peerReadRange)
	}
	// Bound read-ahead to four concurrent viewers (2 MiB raw).
	if len(m.ranges) >= wire.MaxImages {
		var oldest peerReadKey
		var expiry time.Time
		for k, v := range m.ranges {
			if expiry.IsZero() || v.expires.Before(expiry) {
				oldest, expiry = k, v.expires
			}
		}
		delete(m.ranges, oldest)
	}
	m.ranges[key] = buf
}

func (a *App) readPeerImage(ctx context.Context, p model.Peer, r conversation.Request) (conversation.Response, error) {
	out := conversation.Response{Target: r.Target}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	view := *r.Transfer
	offset := view.Offset
	view.Offset = 0
	chunk := wire.ImageChunk
	invalid := func() error {
		return conversation.FailKey("invalid_image", "err.chatimage.invalid")
	}
	if r.Action == "file_read" {
		chunk = wire.FileChunk
		invalid = func() error { return conversation.FailKey("invalid_file", "err.chatfile.invalid") }
	}
	key := peerReadKey{p.ID, p.PairID, p.Revision, r.Target.Role, r.ImageOwner, r.Conversation, view}
	buf, epoch := a.peerMedia.take(key, offset)
	if len(buf.bytes) == 0 {
		reply, err := a.callPeerChat(ctx, p, r)
		if err != nil {
			return out, err
		}
		v := reply.Media
		if v == nil || v.ID != view.ID || v.Image == nil || v.Image.ID != v.ID || v.Next < offset ||
			v.Next-offset > wire.PeerImageRange || len(v.Data) > base64.StdEncoding.EncodedLen(wire.PeerImageRange) {
			return out, invalid()
		}
		if r.Action == "file_read" {
			if !validPeerFile(*v.Image) || v.Next > v.Image.Size || v.Done != (v.Next == v.Image.Size) || v.Next == offset && !v.Done {
				return out, invalid()
			}
		} else if v.Next == offset || v.Next > 128<<20 || v.Image.Kind == "file" {
			return out, invalid()
		}
		raw, err := base64.StdEncoding.DecodeString(v.Data)
		if err != nil || len(raw) != v.Next-offset {
			return out, invalid()
		}
		buf = peerReadRange{offset, raw, *v.Image, v.Done, time.Now().Add(15 * time.Second)}
	}
	n := min(len(buf.bytes), chunk)
	out.Media = &wire.ImageResult{ID: view.ID, Image: &buf.meta, Data: base64.StdEncoding.EncodeToString(buf.bytes[:n]),
		Next: offset + n, Done: n == len(buf.bytes) && buf.final}
	if n < len(buf.bytes) {
		buf.bytes = buf.bytes[n:]
		buf.next = offset + n
		a.peerMedia.remainder(key, buf, epoch)
	}
	return out, nil
}
