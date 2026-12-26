//go:build windows

package quickinput

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/noticehost"
	"github.com/jackgan90/Asterhand/internal/notifications"
)

func TestNotificationHostIndependentProcess(t *testing.T) {
	directory := os.Getenv("ASTERHAND_INPUT_HOST_TEST_DIRECTORY")
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" || directory == "" {
		t.Skip("requires built notification host and Windows desktop")
	}
	launches := 0
	h := noticehost.NewHost(t.TempDir(), func() (noticehost.Process, error) {
		launches++
		return launchWindowsHostKind(directory, "--notification-host")
	})
	defer h.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	frame := notifications.Snapshot{Revision: 1, Theme: "star", Locale: "en-US"}
	if err := h.Apply(ctx, frame); err != nil {
		t.Fatal(err)
	}
	waitNotificationEvent(t, ctx, h, "environment")
	frame.Cards = []notifications.Card{{ID: 1, Phase: "entering", Completion: notifications.Completion{CommandID: "command1234567890", RunID: "execution1234567890", Name: "host-check", Result: "succeeded", Started: time.Now(), Ended: time.Now()}}}
	frame.Revision++
	if err := h.Apply(ctx, frame); err != nil {
		t.Fatal(err)
	}
	waitNotificationEvent(t, ctx, h, "entered")
	frame.Cards[0].Phase = "visible"
	frame.Revision++
	if err := h.Apply(ctx, frame); err != nil {
		t.Fatal(err)
	}
	// Kill only the isolated test host. Retrying the same ID must not replay entry.
	if err := h.ActiveProcess().Stop(); err != nil {
		t.Fatal(err)
	}
	waitNotificationEvent(t, ctx, h, "disconnected")
	frame.Revision++
	frame.Theme = "frost"
	if err := h.Apply(ctx, frame); err != nil {
		t.Fatal(err)
	}
	waitNotificationEvent(t, ctx, h, "environment")
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case event := <-h.Events():
		if event.Kind == "entered" || event.Kind == "disconnected" {
			t.Fatal("bad restoration", event)
		}
	case <-timer.C:
	}
	frame.Cards[0].Phase = "exiting"
	frame.Revision++
	if err := h.Apply(ctx, frame); err != nil {
		t.Fatal(err)
	}
	waitNotificationEvent(t, ctx, h, "exited")
	if launches != 2 {
		t.Fatal("unexpected process count", launches)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNotificationExitingCardKeepsExitDuringReposition(t *testing.T) {
	directory := os.Getenv("ASTERHAND_INPUT_HOST_TEST_DIRECTORY")
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" || directory == "" {
		t.Skip("requires built notification host and Windows desktop")
	}
	h := noticehost.NewHost(t.TempDir(), func() (noticehost.Process, error) {
		return launchWindowsHostKind(directory, "--notification-host")
	})
	defer h.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	frame := notifications.Snapshot{Revision: 1, Theme: "star", Locale: "en-US"}
	apply := func() {
		t.Helper()
		frame.Revision++
		if err := h.Apply(ctx, frame); err != nil {
			t.Fatal(err)
		}
	}
	apply()
	waitNotificationEvent(t, ctx, h, "environment")
	for i, id := range []string{"execution1234567890", "execution1234567891", "execution1234567892"} {
		frame.Cards = append(frame.Cards, notifications.Card{ID: uint64(i + 1), Phase: "entering", Completion: notifications.Completion{
			CommandID: "command1234567890", RunID: id, Name: "overlapping-exit", Result: "succeeded", Started: time.Now(), Ended: time.Now()}})
	}
	apply()
	entered := map[uint64]bool{}
	for len(entered) < 3 {
		entered[waitNotificationEvent(t, ctx, h, "entered").ID] = true
	}
	for i := range frame.Cards {
		frame.Cards[i].Phase = "visible"
	}
	apply()
	frame.Cards[1].Phase = "exiting"
	apply()
	time.Sleep(60 * time.Millisecond)
	frame.Cards[0].Phase = "exiting"
	apply()
	if event := waitNotificationEvent(t, ctx, h, "exited"); event.ID != 2 {
		t.Fatalf("expected middle card first, got %+v", event)
	}
	frame.Cards = []notifications.Card{frame.Cards[0], frame.Cards[2]}
	apply()
	timer := time.NewTimer(1500 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case event := <-h.Events():
			if event.Kind == "exited" && event.ID == 1 {
				return
			}
			if event.Kind == "disconnected" {
				t.Fatal("host disconnected")
			}
		case <-timer.C:
			t.Fatal("reposition lost exit acknowledgement and left the slot occupied")
		}
	}
}

func waitNotificationEvent(t *testing.T, ctx context.Context, h *noticehost.Host, kind string) notifications.Event {
	t.Helper()
	for {
		select {
		case event := <-h.Events():
			if event.Kind == kind {
				return event
			}
			if event.Kind == "disconnected" {
				t.Fatal("unexpected host loss while waiting for", kind)
			}
		case <-ctx.Done():
			t.Fatal("missing notification event", kind, ctx.Err())
		}
	}
}
