//go:build windows

package noticehost

import (
	"testing"
	"time"

	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func TestNotificationDelayedRevealWaitsForCurrentMeasurement(t *testing.T) {
	// A previous frame scheduled timer 72; a newer frame now awaits measurement.
	n := &notificationSurface{
		card:        notifwire.Card{ID: 2, Phase: "visible"},
		layout:      10,
		waiting:     true,
		revealAfter: time.Now().Add(-time.Second),
	}
	s := webviewhost.NewSurface(webviewhost.Options{Role: n})
	n.revealNotification(s)
	if n.shown {
		t.Fatal("old display timer bypassed the current frame's measurement")
	}
}
