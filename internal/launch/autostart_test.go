package launch

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type stubAutoStartBackend struct {
	supported bool
	mechanism string
	status    AutoStartStatus
	applyErr  error
	calls     []bool
}

func (s *stubAutoStartBackend) Supported() bool   { return s.supported }
func (s *stubAutoStartBackend) Mechanism() string { return s.mechanism }
func (s *stubAutoStartBackend) Inspect() AutoStartStatus {
	st := s.status
	st.Supported = s.supported
	if st.Mechanism == "" {
		st.Mechanism = s.mechanism
	}
	return st
}
func (s *stubAutoStartBackend) Apply(_ context.Context, enabled bool, authorize func() error) (AutoStartStatus, error) {
	if authorize != nil {
		if err := authorize(); err != nil {
			return s.Inspect(), err
		}
	}
	s.calls = append(s.calls, enabled)
	if s.applyErr != nil {
		return s.Inspect(), s.applyErr
	}
	s.status.Available = true
	s.status.Enabled = enabled
	s.status.DisabledByOS = false
	s.status.Reason = ""
	s.status.MessageKey = ""
	return s.Inspect(), nil
}

func TestAutoStartManagerUnsupportedBackend(t *testing.T) {
	mgr := NewAutoStartManagerWithBackend(nil)
	st := mgr.Status()
	if st.Supported || st.Mechanism != "unsupported" || st.Enabled {
		t.Fatalf("expected unsupported status, got: %+v", st)
	}
	_, err := mgr.Set(context.Background(), AutoStartChange{Operation: "op-unsupported-1", Enabled: true})
	var ae *AutoStartError
	if !errors.As(err, &ae) || ae.Status != 400 || ae.Code != "unsupported" {
		t.Fatalf("expected 400 unsupported error, got: %v", err)
	}
}

func TestAutoStartManagerIdempotencyValidationAndEviction(t *testing.T) {
	backend := &stubAutoStartBackend{
		supported: true,
		mechanism: "stub_autostart",
		status:    AutoStartStatus{Available: true, DisabledByOS: true, Reason: "disabled_by_os", MessageKey: "status.desktop.autostart_disabled_by_os"},
	}
	mgr := NewAutoStartManagerWithBackend(backend)

	initial := mgr.Status()
	if !initial.Supported || !initial.Available || initial.Enabled || !initial.DisabledByOS || initial.Mechanism != "stub_autostart" {
		t.Fatalf("unexpected initial status: %+v", initial)
	}

	// Invalid operation ID is rejected cleanly.
	_, err := mgr.Set(context.Background(), AutoStartChange{Operation: "bad", Enabled: true})
	var ae *AutoStartError
	if !errors.As(err, &ae) || ae.Status != 400 || ae.Code != "invalid_parameters" {
		t.Fatalf("expected invalid_parameters for short op id, got: %v", err)
	}

	// Enable updates state and caches result for idempotent replay.
	st, err := mgr.Set(context.Background(), AutoStartChange{Operation: "op-enable-1", Enabled: true})
	if err != nil || !st.Enabled || st.DisabledByOS || st.LastOperation != "op-enable-1" {
		t.Fatalf("unexpected enable outcome: st=%+v err=%v", st, err)
	}
	if len(backend.calls) != 1 {
		t.Fatalf("expected 1 backend call, got %d", len(backend.calls))
	}

	replay, err := mgr.Set(context.Background(), AutoStartChange{Operation: "op-enable-1", Enabled: true})
	if err != nil || !replay.Enabled || len(backend.calls) != 1 {
		t.Fatalf("expected cached replay without second backend call: st=%+v err=%v calls=%d", replay, err, len(backend.calls))
	}

	// If external state changes after op-enable-1, replaying op-enable-1 returns live status + original err without re-running Apply.
	backend.status.Enabled = false
	backend.status.DisabledByOS = false
	replayLive, err := mgr.Set(context.Background(), AutoStartChange{Operation: "op-enable-1", Enabled: true})
	if err != nil || replayLive.Enabled || len(backend.calls) != 1 {
		t.Fatalf("expected idempotent replay to reflect live Enabled=false without calling Apply again: st=%+v err=%v calls=%d", replayLive, err, len(backend.calls))
	}
	backend.status.Enabled = true

	_, err = mgr.Set(context.Background(), AutoStartChange{Operation: "op-enable-1", Enabled: false})
	if !errors.As(err, &ae) || ae.Status != 409 || ae.Code != "conflict" {
		t.Fatalf("expected 409 on mismatched replay, got: %v", err)
	}

	// Evict expired entry and enforce cap cleanly.
	mgr.mu.Lock()
	mgr.ops["expired-op"] = autoStartOpRecord{enabled: false, expires: time.Now().Add(-time.Minute)}
	for i := 0; i < autoStartOpCap+10; i++ {
		mgr.recordOpLocked(fmt.Sprintf("op-cap-%03d", i), autoStartOpRecord{
			enabled: true,
			expires: time.Now().Add(time.Duration(i+1) * time.Second),
		}, time.Now())
	}
	if _, ok := mgr.ops["expired-op"]; ok {
		t.Fatalf("expected expired op evicted")
	}
	if len(mgr.ops) > autoStartOpCap {
		t.Fatalf("expected cache bounded at %d, got %d", autoStartOpCap, len(mgr.ops))
	}
	mgr.mu.Unlock()
}
