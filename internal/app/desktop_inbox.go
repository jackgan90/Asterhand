package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

// A tray snapshot holds no titles, command previews or message text. A user
// opening the inbox always makes a fresh, authorized read of the conversation.
type trayPeer struct {
	retry     replyRetry
	unread    int
	approvals []string
	latest    string
	seq       int64
	resultAt  time.Time
}

type trayChanges struct{ changed, result, approval bool }

func (s *trayPeer) observe(box *wire.Inbox, approvals []wire.PendingApproval, now time.Time) trayChanges {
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
	next := make([]string, 0, len(approvals))
	for _, item := range approvals {
		next = append(next, item.Approval)
		if !slices.Contains(s.approvals, item.Approval) {
			change.approval = true
		}
	}
	change.changed = change.changed || !slices.Equal(next, s.approvals)
	s.approvals = next
	s.retry = replyRetry{next: now.Add(5 * time.Second)}
	return change
}

func (a *App) watchDesktopInbox(ctx context.Context) {
	defer a.wg.Done()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	states := map[string]*trayPeer{}
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if !a.Input.WatchingInbox() {
				continue
			}
			a.refreshDesktopInbox(ctx, now, states)
		}
	}
}

func (a *App) refreshDesktopInbox(ctx context.Context, now time.Time, states map[string]*trayPeer) {
	var peers []model.Peer
	if a.Config.Get().PeerListen != "" && a.Store.List("peer", &peers) != nil {
		return
	}
	local := a.Chat.Target()
	live := map[string]bool{local.Node: true}
	state := states[local.Node]
	if state == nil {
		state = &trayPeer{}
		states[local.Node] = state
	}
	var changes trayChanges
	if response, err := a.Chat.Call(ctx, wire.Request{Action: "inbox", Target: local}); err == nil && response.Inbox != nil {
		changes = state.observe(response.Inbox, nil, now)
	}
	// Only live pairings. Limit simultaneous connections and keep a failed
	// target on its own backoff, without delaying a local tray update.
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	updates := make(chan trayChanges, len(peers))
	for _, p := range peers {
		if p.PairID == "" || p.Revoked {
			continue
		}
		key := p.ID + "." + p.PairID
		live[key] = true
		entry := states[key]
		if entry == nil {
			entry = &trayPeer{}
			states[key] = entry
		}
		if now.Before(entry.retry.next) {
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			updates <- a.refreshTrayPeer(ctx, now, p, entry)
		}()
	}
	wg.Wait()
	close(updates)
	for change := range updates {
		changes.changed = changes.changed || change.changed
		changes.approval = changes.approval || change.approval
		changes.result = changes.result || change.result
	}
	total := 0
	for key, entry := range states {
		if !live[key] {
			delete(states, key)
			changes.changed = true
			continue
		}
		total += entry.unread
	}
	a.Input.UpdateInbox(total, changes.result)
	if changes.approval {
		a.Input.ApprovalPending()
	} else if changes.changed {
		a.Input.ChatChanged("")
	}
}

func (a *App) refreshTrayPeer(ctx context.Context, now time.Time, record model.Peer, state *trayPeer) trayChanges {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	p, err := a.Peers.Get(record.ID)
	if err == nil && !p.Revoked && p.PairID == record.PairID {
		response, err := a.callPeerChat(ctx, p, nodeChatRequest(p.ID, "inbox", "", ""))
		if err == nil && response.Inbox != nil {
			approvals, err := a.peerPendingApprovals(ctx, p)
			if err != nil {
				previous := state.approvals
				next := state.observe(response.Inbox, nil, now)
				state.approvals = previous
				return next
			}
			return state.observe(response.Inbox, approvals, now)
		}
		var denied *wire.Error
		if errors.As(err, &denied) && denied.Code == "forbidden" {
			state.approvals = nil
		}
	}
	state.retry = state.retry.later(now)
	changed := state.unread > 0
	state.unread = 0
	return trayChanges{changed: changed}
}
