package app

import (
	"context"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

func TestTrayObservationsDoNotReplayReadOrOlderAlerts(t *testing.T) {
	var state trayPeer
	now := time.Now()
	observe := func(when time.Time, kind string, ids ...string) trayChanges {
		var tickets []wire.PendingApproval
		for _, id := range ids {
			tickets = append(tickets, wire.PendingApproval{Approval: id})
		}
		change := state.observe(&wire.Inbox{UnreadCount: 1, Latest: &wire.Conversation{ID: kind, LastActivityAt: when, ActivityKind: kind, ActivitySeq: when.Unix()}})
		approvals := state.observeApprovals(tickets)
		change.changed = change.changed || approvals.changed
		change.approval = approvals.approval
		return change
	}
	if event := observe(now, "result"); !event.changed || event.result {
		t.Fatal("initial history must be silent", event)
	}
	later := now.Add(time.Second)
	if event := observe(later, "user", "a"); !event.changed || !event.approval || event.result {
		t.Fatal("new approval", event)
	}
	if event := observe(later, "user", "a"); event != (trayChanges{}) {
		t.Fatal("stable poll", event)
	}
	if event := observe(now, "result"); event.result || !event.changed || event.approval {
		t.Fatal("read exposed older event", event)
	}
	if event := observe(now.Add(2*time.Second), "result", "b"); !event.result || !event.approval {
		t.Fatal("no alert for new result or approval", event)
	}
}

func TestTrayLimitsConcurrentReadsAndPrioritizesOverduePeers(t *testing.T) {
	var d desktopInbox
	now := time.Now()
	peers := []model.Peer{{ID: "a", PairID: "1"}, {ID: "b", PairID: "2"}, {ID: "c", PairID: "3"}}
	first, _ := d.schedule(peers, now, maxTrayReads)
	if len(first) != maxTrayReads {
		t.Fatal("did not fill available slots")
	}
	// Leave one endpoint running past the next poll, then complete the
	// other endpoints at different times. Backoff starts on completion.
	slow := first[0]
	done := now.Add(10 * time.Second)
	for _, q := range first[1:] {
		d.apply(trayReply{query: q, inbox: &wire.Inbox{}}, now)
	}
	next, _ := d.schedule(peers, done, maxTrayReads-1)
	if len(next) != maxTrayReads-1 || next[0].node != "c" || next[1].node != "c" {
		t.Fatal("unscheduled peer starved", next)
	}
	for _, q := range next {
		if q.read == slow.read {
			t.Fatal("duplicate active read")
		}
	}
	d.apply(trayReply{query: slow, err: context.DeadlineExceeded}, done)
	if slow.read.retry.next.Sub(done) != 4*time.Second {
		t.Fatal("backoff must start on completion")
	}
}

func TestTrayApprovalHintsExpireOnFailureDecisionAndReplacement(t *testing.T) {
	var d desktopInbox
	p := model.Peer{ID: "a", PairID: "first"}
	peers := []model.Peer{p}
	now := time.Now()
	start := func() trayQuery {
		t.Helper()
		now = now.Add(8 * time.Second)
		due, _ := d.schedule(peers, now, maxTrayReads)
		for _, q := range due {
			if q.read == &q.state.review {
				return q
			}
		}
		t.Fatal("missing approval poll")
		return trayQuery{}
	}
	ticket := wire.PendingApproval{Approval: "ticket"}
	success := func(q trayQuery) trayChanges {
		return d.apply(trayReply{query: q, approvals: []wire.PendingApproval{ticket}}, now)
	}
	if !success(start()).approval || len(d.hints(peers, now)) != 1 {
		t.Fatal("missing fresh approval")
	}
	if len(d.hints(peers, now.Add(approvalHintLifetime))) != 0 {
		t.Fatal("navigation hint outlived refresh window")
	}
	if event := d.apply(trayReply{query: start(), err: context.DeadlineExceeded}, now); !event.changed || len(d.hints(peers, now)) != 0 {
		t.Fatal("failed approval read left stale hints")
	}
	success(start())
	later := start()
	d.discardApproval(p, ticket.Approval)
	if success(later).approval || len(d.hints(peers, now)) != 0 {
		t.Fatal("late poll restored resolved ticket")
	}
	success(start())
	later = start()
	peers[0].Revoked = true
	if len(d.hints(peers, now)) != 0 {
		t.Fatal("revoked pairing visible")
	}
	peers[0] = model.Peer{ID: p.ID, PairID: "second"}
	d.schedule(peers, now, maxTrayReads)
	if success(later).approval || len(d.hints(peers, now)) != 0 {
		t.Fatal("stale reply survived re-pair")
	}
}
