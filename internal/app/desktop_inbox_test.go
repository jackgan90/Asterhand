package app

import (
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
)

func TestTrayObservationsDoNotReplayReadOrOlderAlerts(t *testing.T) {
	var state trayPeer
	now := time.Now()
	observe := func(when time.Time, kind string, ids ...string) trayChanges {
		var tickets []wire.PendingApproval
		for _, id := range ids {
			tickets = append(tickets, wire.PendingApproval{Approval: id})
		}
		return state.observe(&wire.Inbox{UnreadCount: 1, Latest: &wire.Conversation{ID: kind, LastActivityAt: when, ActivityKind: kind, ActivitySeq: when.Unix()}}, tickets, now)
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
