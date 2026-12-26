package workers

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestACPReplyMatchesProcessAndRequestOnce(t *testing.T) {
	old, current := newPipeFakeProc(), newPipeFakeProc()
	defer old.finish()
	defer current.finish()
	first, second := make(chan rpcReply, 2), make(chan rpcReply, 2)
	tr := newNDJSONRPCTransport(current, ndjsonTransportConfig{})
	tr.pending[1] = first
	tr.pending[2] = second
	s := &acpSession{proc: current, transport: tr}

	s.handleMessage(old, `{"id":1,"result":"old"}`)
	s.handleMessage(current, `{"id":2,"result":"second"}`)
	s.handleMessage(current, `{"id":2,"error":{"code":-1,"message":"duplicate"}}`)
	if len(first) != 0 || len(second) != 1 || len(tr.pending) != 1 || tr.pending[1] != first {
		t.Fatalf("unexpected routing: first=%d second=%d pending=%v", len(first), len(second), tr.pending)
	}
	if got := <-second; got.id != 2 || string(got.result) != `"second"` || got.err != nil {
		t.Fatalf("unexpected second reply: %+v", got)
	}

	s.handleMessage(current, `{"id":1,"result":"first"}`)
	if len(first) != 1 || len(tr.pending) != 0 {
		t.Fatalf("first reply lost: first=%d pending=%v", len(first), tr.pending)
	}
	if got := <-first; got.id != 1 || string(got.result) != `"first"` || got.err != nil {
		t.Fatalf("unexpected first reply: %+v", got)
	}
}

func TestACPPromptStopReasonsPreservePartialAnswer(t *testing.T) {
	ds, ag := NewDeepSeekAdapter(), NewAntigravityAdapter()
	for _, tc := range []struct {
		name    string
		adapter *acpWorkerAdapter
		result  string
		code    string
		accept  bool
	}{
		{"DeepSeek unknown", ds, `{"stopReason":"unrecognized"}`, "unrecognized", false},
		{"Antigravity unknown", &ag.acpWorkerAdapter, `{"stopReason":"unrecognized"}`, "antigravity_unknown_stop_reason", false},
		{"DeepSeek limit", ds, `{"stopReason":"max_tokens"}`, "max_tokens", true},
		{"Antigravity cancelled", &ag.acpWorkerAdapter, `{"stopReason":"cancelled"}`, "cancelled", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accepted := 0
			active := &acpActiveTurn{
				sessionID: "session", turnID: "turn", done: make(chan TurnOutcome, 1),
				onEvent: func(ev AdapterEvent) {
					if ev.Kind != "turn_accepted" {
						t.Fatalf("unexpected event: %+v", ev)
					}
					accepted++
				},
			}
			active.answerBuf.WriteString("partial")
			s := &acpSession{adapter: tc.adapter, active: active}
			replies := make(chan rpcReply, 1)
			replies <- rpcReply{result: []byte(tc.result)}
			s.awaitPromptResponse(replies, active)
			if s.active != nil || len(active.done) != 1 || accepted > 1 || (accepted == 1) != tc.accept {
				t.Fatalf("active=%t outcomes=%d acceptances=%d", s.active != nil, len(active.done), accepted)
			}
			out := <-active.done
			if out.State != TurnInterrupted || out.ErrorCode != tc.code || out.NativeTurnID != "turn" {
				t.Fatalf("unexpected outcome: %+v", out)
			}
			if len(out.Items) != 1 || out.Items[0].Phase != "partial_answer" || out.Items[0].Text != "partial" {
				t.Fatalf("partial answer lost: %+v", out.Items)
			}
		})
	}
}

type acpExitedRoot struct {
	*pipeFakeProc
	err    error
	killed bool
}

func (p *acpExitedRoot) Kill() error {
	p.killed = true
	p.finish()
	return p.err
}

func TestACPExitedRootRequiresJobStopBeforeCloseOrRespawn(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		p := &acpExitedRoot{pipeFakeProc: newPipeFakeProc()}
		p.finish()
		if !confirmed {
			p.err = errors.New("live descendant")
		}
		spawned := false
		a := &DeepSeekAdapter{spawn: func(string, []string, string, []string) (workerProcess, error) {
			spawned = true
			return nil, errors.New("test replacement")
		}}
		s := &acpSession{adapter: a, proc: p, closed: true}
		h := ThreadHandle{ProcessRef: s}
		if err := a.CloseThread(h); !errors.Is(err, p.err) || !p.killed {
			t.Fatalf("close: %v, killed %v", err, p.killed)
		}
		p.killed = false
		_, _, err := a.StartTurn(context.Background(), h, TurnStartSpec{}, nil)
		if !errors.Is(err, ErrPreStartFailed) || !p.killed || spawned != confirmed {
			t.Fatalf("respawn: err=%v reaped=%v spawned=%v", err, p.killed, spawned)
		}
	}
}

func TestACPInterruptTurnUnblocksWhenWriteMuBlocked(t *testing.T) {
	// P2-3: Holding writeMu (simulating a full stdin pipe blocked in Write) must not hang InterruptTurn.
	p := newPipeFakeProc()
	defer p.finish()
	a := NewAntigravityAdapter()
	active := &acpActiveTurn{turnID: "t-hung", sessionID: "s1"}
	tr := newNDJSONRPCTransport(p, ndjsonTransportConfig{})
	sess := &acpSession{adapter: &a.acpWorkerAdapter, proc: p, transport: tr, active: active, sessionID: "s1"}
	h := ThreadHandle{ProcessRef: sess}

	tr.writeMu.Lock()
	start := time.Now()
	err := a.InterruptTurn(context.Background(), h, "t-hung")
	elapsed := time.Since(start)
	tr.writeMu.Unlock()

	if err == nil {
		t.Fatal("expected timeout error when writeMu is held")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("InterruptTurn hung too long (%v)", elapsed)
	}
}
