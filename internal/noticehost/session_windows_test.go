//go:build windows

package noticehost

import (
	"context"
	"testing"

	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
)

func TestNotificationSessionRequiresActiveUnlockedState(t *testing.T) {
	for _, test := range []struct {
		name string
		info notificationSessionInfo
		want bool
	}{
		{"unlocked", notificationSessionInfo{Level: 1, State: 0, SessionFlags: 1}, true},
		{"locked", notificationSessionInfo{Level: 1, State: 0, SessionFlags: 0}, false},
		{"disconnected", notificationSessionInfo{Level: 1, State: 4, SessionFlags: 1}, false},
		{"unknown lock", notificationSessionInfo{Level: 1, State: 0, SessionFlags: -1}, false},
		{"unknown structure", notificationSessionInfo{Level: 0, State: 0, SessionFlags: 1}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.info.visible(); got != test.want {
				t.Fatalf("visible=%v, want %v", got, test.want)
			}
		})
	}
}

func TestNotificationStartupAndPowerResumeRespectLockedSession(t *testing.T) {
	visible := false
	peer := &hostipc.Peer{Ctx: context.Background(), Out: make(chan hostipc.Delivery, 32), Failures: make(chan error, 1)}
	d := &notificationDesktop{peer: peer, sessionVisible: func() bool { return visible }}
	check := func(want bool) {
		t.Helper()
		var environment *notifwire.Event
		for len(peer.Out) > 0 {
			event := (<-peer.Out).Message.Notification
			if event.Kind == "environment" {
				environment = event
			}
		}
		if environment == nil || environment.Paused != want || d.paused != want {
			t.Fatalf("environment=%+v paused=%v, want %v", environment, d.paused, want)
		}
	}
	d.RefreshEnvironment()
	check(true) // A host first started while locked must not begin countdown.
	d.Suspend(true)
	check(true)
	d.Suspend(false)
	check(true) // Power resume is not session unlock.
	visible = true
	d.RefreshEnvironment()
	check(false)
	d.Suspend(true)
	check(true)
	d.RefreshEnvironment()
	check(true) // A session change cannot override suspended power state.
	d.Suspend(false)
	check(false)
}

func TestNativeNotificationSessionQuery(t *testing.T) {
	webviewtest.RequireNativeDesktop(t)
	if !notificationSessionVisible() {
		t.Fatal("test requires a connected, unlocked interactive session")
	}
}
