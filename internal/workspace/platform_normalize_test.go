package workspace

import "testing"

func TestLeavePlatformCallAllowsClearedCancelFunction(t *testing.T) {
	s := &Service{sched: newScheduler(), platformInflight: 1}
	entry := &schedEntry{inflight: 1}
	s.leavePlatformCall(entry, PlatformFailed, "response_limit")
	if s.platformInflight != 0 || entry.inflight != 0 || entry.platformOutcome != PlatformFailed {
		t.Fatalf("call was not accounted for: %+v", entry)
	}
}
