package app

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

const (
	maxTrayReads = 4
	// Allow a full poll across a slow relay, but never serve an old
	// navigation hint indefinitely after sleep or a stalled refresh.
	approvalHintLifetime = 30 * time.Second
)

// Only navigation metadata is retained, never command previews or messages.
// The mutex protects snapshots shared by the watcher and desktop router. No
// network, store or UI calls run under it.
type desktopInbox struct {
	mu    sync.Mutex
	peers map[string]*trayPeer
}

type trayPeer struct {
	mail, review trayRead
	unread       int
	approvals    []wire.PendingApproval
	hintsUntil   time.Time
	decisions    uint64
	latest       string
	seq          int64
	resultAt     time.Time
}

type trayRead struct {
	retry  replyRetry
	active bool
}

type trayQuery struct {
	node, pair string
	state      *trayPeer
	read       *trayRead
	decisions  uint64
}

type trayReply struct {
	query     trayQuery
	inbox     *wire.Inbox
	approvals []wire.PendingApproval
	err       error
}

type trayChanges struct{ changed, result, approval bool }

func (s *trayPeer) observe(box *wire.Inbox) trayChanges {
	var change trayChanges
	var id string
	var seq int64
	if box.Latest != nil {
		latest := box.Latest
		id, seq = latest.ID, latest.ActivitySeq
		// A read can reveal an older result. Do not notify about that result
		// again. On first attachment just show the existing unread count.
		if latest.LastActivityAt.After(s.resultAt) {
			change.result = latest.ActivityKind == "result" && !s.resultAt.IsZero()
			s.resultAt = latest.LastActivityAt
		}
	}
	if s.resultAt.IsZero() {
		s.resultAt = time.Unix(0, 0)
	}
	change.changed = id != s.latest || seq != s.seq || s.unread != box.UnreadCount
	s.latest, s.seq, s.unread = id, seq, box.UnreadCount
	return change
}

func (s *trayPeer) observeApprovals(next []wire.PendingApproval) trayChanges {
	change := trayChanges{changed: !slices.Equal(next, s.approvals)}
	for _, item := range next {
		if !slices.ContainsFunc(s.approvals, func(old wire.PendingApproval) bool { return old.Approval == item.Approval }) {
			change.approval = true
			break
		}
	}
	s.approvals = next
	return change
}

// HasPendingApprovals uses only local state. The desktop watcher maintains
// the paired devices' hints even when the chat window is hidden.
func (a *App) HasPendingApprovals() bool {
	if a.Chat.HasPendingApprovals() {
		return true
	}
	if a.Config.Get().PeerListen == "" {
		return false
	}
	a.inbox.mu.Lock()
	defer a.inbox.mu.Unlock()
	now := time.Now()
	for _, s := range a.inbox.peers {
		if len(s.approvals) > 0 && now.Before(s.hintsUntil) {
			return true
		}
	}
	return false
}

func (d *desktopInbox) hints(peers []model.Peer, now time.Time) []wire.PendingApproval {
	d.mu.Lock()
	defer d.mu.Unlock()
	var items []wire.PendingApproval
	// Always follow the live pairing list and its stable keyboard order.
	for _, p := range peers {
		if !p.Revoked && p.PairID != "" {
			if s := d.peers[p.ID+"."+p.PairID]; s != nil && now.Before(s.hintsUntil) {
				items = append(items, s.approvals...)
			}
		}
	}
	return items
}

func (d *desktopInbox) discardApproval(p model.Peer, id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s := d.peers[p.ID+"."+p.PairID]; s != nil {
		s.decisions++
		s.approvals = slices.DeleteFunc(s.approvals, func(item wire.PendingApproval) bool { return item.Approval == id })
	}
}

// Local updates and finished reads are published immediately, even if other
// devices are offline. No ticking goroutine waits for a remote response.
func (a *App) watchDesktopInbox(ctx context.Context) {
	defer a.shutdown.DoneTask()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	// Each worker owns one slot until its single reply is consumed. All
	// outstanding replies fit even if shutdown has stopped the reader.
	replies := make(chan trayReply, maxTrayReads)
	var local trayPeer
	active := 0
	for {
		select {
		case <-ctx.Done():
			return
		case reply := <-replies:
			active--
			if !a.Input.WatchingInbox() || a.Config.Get().PeerListen == "" {
				a.inbox.reset()
				continue
			}
			change := a.inbox.apply(reply, time.Now())
			if change.changed {
				a.publishTray(local.unread, change)
			}
		case <-ticker.C:
			if !a.Input.WatchingInbox() {
				a.inbox.reset()
				continue
			}
			var change trayChanges
			if response, err := a.Chat.Call(ctx, wire.Request{Action: "inbox", Target: wire.Target{Node: a.Chat.Target().Node, Role: ""}}); err == nil && response.Inbox != nil {
				change = local.observe(response.Inbox)
			}
			var peers []model.Peer
			if a.Config.Get().PeerListen != "" {
				var err error
				if peers, err = a.Peers.List(); err != nil {
					peers = nil
				}
			}
			queries, removed := a.inbox.schedule(peers, time.Now(), maxTrayReads-active)
			change.changed = change.changed || removed
			a.publishTray(local.unread, change)
			for _, q := range queries {
				active++
				wg.Go(func() { replies <- a.refreshTrayPeer(ctx, q) })
			}
		}
	}
}

func (d *desktopInbox) reset() {
	d.mu.Lock()
	d.peers = nil
	d.mu.Unlock()
}

func (a *App) publishTray(total int, changes trayChanges) {
	a.inbox.mu.Lock()
	for _, entry := range a.inbox.peers {
		total += entry.unread
	}
	a.inbox.mu.Unlock()
	a.Input.UpdateInbox(total, changes.result)
	if changes.approval {
		a.Input.ApprovalPending()
	} else if changes.changed {
		a.Input.ChatChanged("")
	}
}

func (d *desktopInbox) schedule(peers []model.Peer, now time.Time, available int) ([]trayQuery, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	live := make(map[string]*trayPeer)
	var due []trayQuery
	var expired bool
	for _, p := range peers {
		if p.PairID == "" || p.Revoked {
			continue
		}
		key := p.ID + "." + p.PairID
		s := d.peers[key]
		if s == nil {
			s = &trayPeer{}
		}
		if len(s.approvals) > 0 && !now.Before(s.hintsUntil) {
			s.approvals = nil
			expired = true
		}
		live[key] = s
		delete(d.peers, key)
		for _, read := range []*trayRead{&s.mail, &s.review} {
			if !read.active && !now.Before(read.retry.next) {
				due = append(due, trayQuery{p.ID, p.PairID, s, read, s.decisions})
			}
		}
	}
	removed := len(d.peers) > 0
	d.peers = live
	// Serve overdue devices before the next cycle of faster peers.
	slices.SortStableFunc(due, func(a, b trayQuery) int { return a.read.retry.next.Compare(b.read.retry.next) })
	due = due[:min(available, len(due))]
	for _, q := range due {
		q.read.active = true
	}
	return due, removed || expired
}

func (d *desktopInbox) apply(reply trayReply, now time.Time) trayChanges {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := reply.query
	s := d.peers[q.node+"."+q.pair]
	if s != q.state {
		return trayChanges{}
	}
	q.read.active = false
	if q.read == &s.review && q.decisions != s.decisions {
		return trayChanges{}
	}
	if reply.err != nil || q.read == &s.mail && reply.inbox == nil {
		q.read.retry = q.read.retry.later(now)
		if q.read == &s.review {
			return s.observeApprovals(nil)
		}
		changed := s.unread != 0
		s.unread = 0
		return trayChanges{changed: changed}
	}
	q.read.retry = replyRetry{next: now.Add(5 * time.Second)}
	if q.read == &s.review {
		s.hintsUntil = now.Add(approvalHintLifetime)
		return s.observeApprovals(reply.approvals)
	}
	return s.observe(reply.inbox)
}

func (a *App) refreshTrayPeer(ctx context.Context, q trayQuery) trayReply {
	ctx, cancel := context.WithTimeout(ctx, peerReadTimeout)
	defer cancel()
	reply := trayReply{query: q}
	p, err := a.Peers.Get(q.node)
	if err != nil || p.Revoked || p.PairID != q.pair {
		reply.err = deniedChat()
	} else if q.read == &q.state.review {
		reply.approvals, reply.err = a.peerPendingApprovals(ctx, p)
	} else {
		response, err := a.callPeerChat(ctx, p, wire.Request{Target: wire.Target{Node: p.ID, Role: ""}, Action: "inbox"})
		reply.inbox, reply.err = response.Inbox, err
	}
	return reply
}
