package quickinput

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func waitTrayEvent(t *testing.T, event <-chan struct{}) {
	t.Helper()
	select {
	case <-event:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for the tray host")
	}
}

func waitTrayWarmup(t *testing.T, c *Controller, started <-chan struct{}) {
	t.Helper()
	waitTrayEvent(t, started)
	// ReadySurface updates the theme and locale after publishing "ready".
	// Wait for the entire startup operation before reading the fake surface.
	c.op.Lock()
	c.op.Unlock()
}

func TestTrayOnlyCanOpenChatWithoutRegisteringGlobalShortcuts(t *testing.T) {
	c := New(t.TempDir())
	t.Cleanup(c.Close)
	c.captureIntent = func() activationIntent { return testActivation{} }
	c.status.Supported = true
	c.UseTrayOnly()
	r := &testRegistrar{held: map[int]Binding{}}
	s := &testSurface{}
	started := make(chan struct{})
	c.Attach(r, func() (Surface, error) {
		close(started)
		return s, nil
	})
	waitTrayWarmup(t, c, started)
	if st := c.Status(); st.Surface != "ready" || s.toggles != 0 || r.next != 0 || s.locale != st.EffectiveLocale || s.theme != st.Desired.Theme {
		t.Fatalf("expected a hidden, initialized host without hotkeys: %+v, %+v", st, s)
	}
	theme := changed(c, "KeyK")
	theme.Binding = c.Status().Desired.Binding
	theme.Theme = "frost"
	if st, err := c.Apply(context.Background(), theme); err != nil || st.Desired.Theme != "frost" || st.Surface != "ready" || s.theme != "frost" {
		t.Fatalf("theme-only edit: status=%+v, err=%v", st, err)
	}
	if err := c.Open(); err != nil || s.toggles != 1 {
		t.Fatalf("first click: toggles=%d, err=%v", s.toggles, err)
	}
	if err := c.Open(); err != nil {
		t.Fatal(err)
	}
	if c.Check(DefaultBinding()) == nil {
		t.Fatal("shortcut checks should be disabled")
	}
	if _, err := c.Apply(context.Background(), changed(c, "KeyK")); err == nil {
		t.Fatal("shortcut settings should be disabled")
	}
	if _, err := c.Retry(); err == nil {
		t.Fatal("shortcut registration should be disabled")
	}
	st := c.Status()
	if s.toggles != 2 || r.next != 0 || st.Registration != "disabled" || st.Effective != nil {
		t.Fatalf("toggles=%d registrations=%d status=%+v", s.toggles, r.next, st)
	}
}

type trayIntent bool

func (intent trayIntent) valid() bool { return bool(intent) }

func TestTrayOnlyClickDuringWarmup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		valid   bool
		toggles int
	}{{"still active", true, 1}, {"user switched away", false, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			c := New(t.TempDir())
			t.Cleanup(c.Close)
			c.status.Supported = true
			c.UseTrayOnly()
			started, release, clicked := make(chan struct{}), make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			t.Cleanup(finish)
			c.captureIntent = func() activationIntent {
				close(clicked)
				return trayIntent(tc.valid)
			}
			s := &testSurface{}
			attached := make(chan struct{})
			go func() {
				c.Attach(nil, func() (Surface, error) {
					close(started)
					<-release
					return s, nil
				})
				close(attached)
			}()
			waitTrayEvent(t, attached)
			waitTrayEvent(t, started)
			done := make(chan error, 1)
			go func() { done <- c.Open() }()
			waitTrayEvent(t, clicked)
			finish()
			if err := <-done; err != nil || s.toggles != tc.toggles || c.Status().Surface != "ready" {
				t.Fatalf("click while initializing: toggles=%d, err=%v", s.toggles, err)
			}
		})
	}
}

func TestTrayOnlyWarmupFailureAllowsOpenRetry(t *testing.T) {
	c := New(t.TempDir())
	t.Cleanup(c.Close)
	c.status.Supported = true
	c.UseTrayOnly()
	c.captureIntent = func() activationIntent { return testActivation{} }
	started := make(chan struct{})
	s := &testSurface{}
	attempts := 0
	c.Attach(nil, func() (Surface, error) {
		attempts++
		if attempts == 1 {
			close(started)
			return nil, errors.New("host temporarily unavailable")
		}
		return s, nil
	})
	waitTrayWarmup(t, c, started)
	if st := c.Status(); st.Surface != "failed" || st.Error == "" || attempts != 1 {
		t.Fatalf("startup failure: %+v", st)
	}
	if err := c.Open(); err != nil {
		t.Fatal(err)
	}
	st := c.Status()
	if attempts != 2 || s.toggles != 1 || st.Surface != "ready" || st.Error != "" || st.Registration != "disabled" || st.Effective != nil {
		t.Fatalf("retry did not restore tray-only state: %+v", st)
	}
}

func TestTrayOnlyStopDuringWarmup(t *testing.T) {
	c := New(t.TempDir())
	t.Cleanup(c.Close)
	c.status.Supported = true
	c.UseTrayOnly()
	s := &testSurface{}
	started := make(chan struct{})
	c.Attach(nil, func() (Surface, error) {
		close(started)
		c.BeginStop()
		return s, nil
	})
	waitTrayWarmup(t, c, started)
	if !s.closed || s.toggles != 0 || c.Status().Surface != "not_created" {
		t.Fatalf("host survived shutdown: %+v", s)
	}
}

func TestTrayOnlySkipsWarmupWhenUnavailable(t *testing.T) {
	for _, state := range []string{"disabled", "unsupported", "invalid", "stopping"} {
		t.Run(state, func(t *testing.T) {
			c := New(t.TempDir())
			t.Cleanup(c.Close)
			c.UseTrayOnly()
			c.status.Desired.Enabled = state != "disabled"
			c.status.Supported = state != "unsupported"
			c.invalid = state == "invalid"
			c.stopping = state == "stopping"
			c.factory = func() (Surface, error) {
				t.Fatal("unexpected host creation")
				return nil, nil
			}
			c.warmTraySurface()
		})
	}
}
