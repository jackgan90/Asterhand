package workspace

import (
	"context"
	"testing"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
)

// Like a Windows session, keep the first reason supplied to Terminate.
type firstStopProcess struct {
	sandbox.SessionProcess
	reason string
}

func (p *firstStopProcess) Terminate(reason string) {
	if p.reason == "" {
		p.reason = reason
	}
}

func TestExecTurnStopPreservesQuotaReason(t *testing.T) {
	for _, reason := range []string{"sandbox_temp_limit", "workspace_limit"} {
		t.Run(reason, func(t *testing.T) {
			m := newExecManager(&Service{}, nil, "")
			proc := &firstStopProcess{}
			cancelled := false
			running := &execSession{
				turn: "turn", detached: true, proc: proc, fgCancelCh: make(chan struct{}),
				cancelLaunch: func() {
					// Simulate the process watcher handling ctx.Done immediately.
					cancelled = true
					proc.Terminate("cancelled")
				},
			}
			pending, cancel := context.WithCancel(context.Background())
			defer cancel()
			m.sessions["running"] = running
			m.sessions["starting"] = &execSession{turn: "turn", fgCancelCh: make(chan struct{}), cancelLaunch: cancel}
			finished := &execSession{turn: "turn", exited: true, fgCancelCh: make(chan struct{})}
			m.sessions["finished"] = finished

			m.InitiateTurnStop("turn", reason)
			if finished.stopReason != "" {
				t.Errorf("already exited session inherited %q", finished.stopReason)
			}
			if !cancelled || pending.Err() != context.Canceled {
				t.Fatal("turn stop did not cancel both launch contexts")
			}
			info := sandbox.ExitInfo{Exited: true, ExitCode: 1, Reason: proc.reason}
			state, detail := classifyExecTerminal(info, running.stopReason, false, nil)
			if state != "failed" || detail != reason || proc.reason != reason {
				t.Fatalf("process=%q, activity=(%s, %s), want failure with %s", proc.reason, state, detail, reason)
			}
		})
	}
}
