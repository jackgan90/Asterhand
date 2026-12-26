package exec

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

type pollTestProcess struct {
	sandbox.SessionProcess
	output *sandbox.OutputBuffer
}

func (p pollTestProcess) OutputSnapshot(offset int64, limit int) sandbox.OutputSlice {
	return p.output.ReadSlice(offset, limit)
}

func (p pollTestProcess) ExitInfo() sandbox.ExitInfo { return sandbox.ExitInfo{} }

func TestExecPollReplayPreservesIncrementalCursor(t *testing.T) {
	m := &Manager{}
	output := sandbox.NewOutputBuffer(128)
	output.Append("abcdef")
	sess := &session{id: "session", proc: pollTestProcess{output: output}, pollCursor: 2}
	read := func(offset *int64, want string, next, cursor int64) {
		t.Helper()
		start, advance := m.resolvePollOffset(sess, offset)
		got := m.snapshotExecResult(sess, start, 2, advance)
		if got.Status != "running" || got.Output != want || got.NextOffset != next || sess.pollCursor != cursor {
			t.Fatalf("output=%q next=%d cursor=%d status=%s, want %q %d %d running",
				got.Output, got.NextOffset, sess.pollCursor, got.Status, want, next, cursor)
		}
	}
	read(nil, "cd", 4, 4)
	replay := int64(0)
	read(&replay, "ab", 2, 4)
	read(nil, "ef", 6, 6)
}

func TestExecDetachedExitRequiresFinalizationForTurnRelease(t *testing.T) {
	sess := &session{id: "session", turn: "turn", slotHeld: true, detached: true, exited: true}
	m := &Manager{
		sessions:   map[string]*session{sess.id: sess},
		turnCounts: map[string]int{sess.turn: 1},
	}
	m.mu.Lock()
	m.releaseTurnSlotLocked(sess)
	m.mu.Unlock()
	if sess.slotHeld || m.turnCounts[sess.turn] != 0 {
		t.Fatal("exited process still occupies a slot")
	}
	if settled, err := m.TurnSettled(sess.turn); err != nil || settled {
		t.Fatalf("before terminal activity: settled=%t, err=%v", settled, err)
	}
	sess.finalized = true
	if settled, err := m.TurnSettled(sess.turn); err != nil || !settled {
		t.Fatalf("after terminal activity: settled=%t, err=%v", settled, err)
	}
}

func TestExecDetachedTerminalPrecedence(t *testing.T) {
	cancelled := sandbox.ExitInfo{Exited: true, Reason: "cancelled", ExitCode: 1}
	clean := sandbox.ExitInfo{Exited: true}
	for _, tc := range []struct {
		exit          sandbox.ExitInfo
		stop          string
		unsafe        bool
		recErr        error
		state, detail string
	}{
		{cancelled, "runtime_stopped", false, contract.Fail("io_error"), "unknown", "runtime_stopped"},
		{cancelled, "cancelled", false, contract.Fail("io_error"), "unknown", "io_error"},
		{cancelled, "cancelled", true, nil, "cancelled", "cancelled"},
		{clean, "sandbox_temp_limit", true, nil, "failed", "sandbox_temp_limit"},
		{clean, "", true, nil, "failed", "unsafe_links_detected"},
		{clean, "", false, nil, "completed", ""},
	} {
		state, detail := classifyExecTerminal(tc.exit, tc.stop, tc.unsafe, tc.recErr)
		if state != tc.state || detail != tc.detail {
			t.Errorf("terminal state=(%s, %s), want (%s, %s)", state, detail, tc.state, tc.detail)
		}
	}
}
