package workers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBuiltinAdapterDescriptorsConsistent(t *testing.T) {
	adapters := []Adapter{
		NewCodexAdapter(),
		NewClaudeAdapter(),
		NewDeepSeekAdapter(),
		NewAntigravityAdapter(),
	}
	for _, a := range adapters {
		da, ok := a.(DescribedAdapter)
		if !ok {
			t.Fatalf("%T (%s) must implement DescribedAdapter", a, a.HarnessID())
		}
		desc := da.Descriptor()
		if desc.HarnessID != a.HarnessID() {
			t.Fatalf("%s descriptor harness mismatch: %q", a.HarnessID(), desc.HarnessID)
		}
		_, isSteerer := a.(SteerAdapter)
		if desc.SupportsSteering != isSteerer {
			t.Fatalf("%s SupportsSteering=%v disagrees with SteerAdapter=%v", a.HarnessID(), desc.SupportsSteering, isSteerer)
		}
		if ins, ok := a.(TurnHistoryInspector); ok && desc.SupportsTurnHistoryInspect != ins.SupportsTurnHistoryInspect() {
			t.Fatalf("%s SupportsTurnHistoryInspect=%v disagrees with TurnHistoryInspector=%v", a.HarnessID(), desc.SupportsTurnHistoryInspect, ins.SupportsTurnHistoryInspect())
		}
		if desc.StartTurnTimeout <= 0 {
			t.Fatalf("%s StartTurnTimeout must be positive", a.HarnessID())
		}
		if desc.BuildWireEstimateFrame == nil {
			t.Fatalf("%s missing BuildWireEstimateFrame", a.HarnessID())
		}
		static := staticAdapterDescriptor(a.HarnessID())
		if static.HarnessID != desc.HarnessID ||
			static.SupportsSteering != desc.SupportsSteering ||
			static.SupportsTurnHistoryInspect != desc.SupportsTurnHistoryInspect ||
			static.ContextAckOnStartReturn != desc.ContextAckOnStartReturn ||
			static.RequiresWorkspaceWriteDACCheck != desc.RequiresWorkspaceWriteDACCheck {
			t.Fatalf("%s static descriptor diverges from adapter descriptor", a.HarnessID())
		}
	}
}

func TestNDJSONRPCTransportFramingCorrelationAndEOFDrain(t *testing.T) {
	proc := newPipeFakeProc()
	defer proc.finish()

	tr := newNDJSONRPCTransport(proc, ndjsonTransportConfig{StderrTailBytes: 128})
	tr.startReading(func(line string) {
		var env struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal([]byte(line), &env) == nil && env.ID > 0 {
			tr.resolvePending(env.ID, rpcReply{id: env.ID, result: env.Result})
		}
	}, func(err error) {
		tr.closeAndDrain(err, func(id int64, closeErr error) rpcReply {
			return rpcReply{id: id, err: closeErr, localClose: true}
		})
	})

	// Oversized wire frame rejected pre-write with ErrPreStartFailed.
	if _, _, err := tr.sendRequestFrame(context.Background(), func(id int64) any {
		return map[string]any{"id": id, "payload": strings.Repeat("a", 64)}
	}, 32, nil, "closed", true, nil, nil); !errors.Is(err, ErrPreStartFailed) || !strings.Contains(err.Error(), "prompt_too_large") {
		t.Fatalf("expected ErrPreStartFailed prompt_too_large, got %v", err)
	}

	// Drain stdin asynchronously so writes never block.
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := proc.inR.Read(buf); err != nil {
				return
			}
		}
	}()

	id1, ch1, err := tr.sendRequestFrame(context.Background(), func(id int64) any {
		return map[string]any{"id": id, "method": "ping1"}
	}, 0, nil, "closed", false, nil, nil)
	if err != nil {
		t.Fatalf("sendRequestFrame 1: %v", err)
	}
	id2, ch2, err := tr.sendRequestFrame(context.Background(), func(id int64) any {
		return map[string]any{"id": id, "method": "ping2"}
	}, 0, nil, "closed", false, nil, nil)
	if err != nil {
		t.Fatalf("sendRequestFrame 2: %v", err)
	}

	// Reply to id2 first; id1 stays pending until EOF drains it.
	writeJSONLine(proc.outW, map[string]any{"id": id2, "result": "ok2"})
	select {
	case rep := <-ch2:
		if rep.err != nil || string(rep.result) != `"ok2"` {
			t.Fatalf("unexpected rep2: %+v", rep)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for rep2")
	}

	_, _ = proc.errW.Write([]byte("stderr diagnostic tail"))
	_ = proc.errW.Close()
	_ = proc.outW.Close()
	tr.waitDrained(2 * time.Second)

	select {
	case rep := <-ch1:
		if !rep.localClose || rep.err == nil {
			t.Fatalf("expected EOF localClose drain for id1=%d, got %+v", id1, rep)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for EOF drain on id1")
	}
	if got := tr.stderrString(); got != "stderr diagnostic tail" {
		t.Fatalf("unexpected stderr tail: %q", got)
	}
}

func TestNDJSONRPCTransportMarkClosedBeforeEOFStillDrainsIdempotently(t *testing.T) {
	proc := newPipeFakeProc()
	defer proc.finish()

	tr := newNDJSONRPCTransport(proc, ndjsonTransportConfig{StderrTailBytes: 128})
	tr.startReading(nil, func(err error) {
		tr.closeAndDrain(err, func(id int64, closeErr error) rpcReply {
			return rpcReply{id: id, err: closeErr, localClose: true}
		})
	})

	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := proc.inR.Read(buf); err != nil {
				return
			}
		}
	}()

	id1, ch1, err := tr.sendRequestFrame(context.Background(), func(id int64) any {
		return map[string]any{"id": id, "method": "pending_before_kill"}
	}, 0, nil, "closed", false, nil, nil)
	if err != nil {
		t.Fatalf("sendRequestFrame: %v", err)
	}

	// Simulate ForceKill marking transport closed before stdout EOF arrives.
	tr.markClosed(errors.New("forced close"))
	_ = proc.outW.Close()
	_ = proc.errW.Close()
	tr.waitDrained(2 * time.Second)

	select {
	case rep := <-ch1:
		if rep.id != id1 || !rep.localClose || rep.err == nil {
			t.Fatalf("expected localClose reply after markClosed+EOF, got %+v", rep)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending request stayed blocked after markClosed followed by EOF")
	}

	// Duplicate closeAndDrain must be idempotent: no panic and no second delivery.
	calls := 0
	if already := tr.closeAndDrain(errors.New("duplicate"), func(id int64, closeErr error) rpcReply {
		calls++
		return rpcReply{id: id, err: closeErr, localClose: true}
	}); !already {
		t.Fatal("expected alreadyClosed=true on duplicate closeAndDrain")
	}
	if calls != 0 {
		t.Fatalf("expected 0 buildReply calls on duplicate closeAndDrain, got %d", calls)
	}
	select {
	case extra := <-ch1:
		t.Fatalf("unexpected duplicate delivery on ch1: %+v", extra)
	default:
	}
}

func TestACPForceKillUnblocksWaitingPromptReply(t *testing.T) {
	proc := newPipeFakeProc()
	defer proc.finish()

	adapter := NewDeepSeekAdapter()
	tr := newNDJSONRPCTransport(proc, ndjsonTransportConfig{StderrTailBytes: 4096})
	sess := &acpSession{
		adapter:   adapter,
		proc:      proc,
		transport: tr,
		sessionID: "sess-1",
	}
	sess.startACPReaders(proc, tr)

	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := proc.inR.Read(buf); err != nil {
				return
			}
		}
	}()

	replies, err := sess.dispatchPrompt(context.Background(), "sess-1", "hello")
	if err != nil {
		t.Fatalf("dispatchPrompt: %v", err)
	}

	if err := adapter.ForceKill(ThreadHandle{ProcessRef: sess}); err != nil {
		t.Fatalf("ForceKill: %v", err)
	}

	select {
	case rep := <-replies:
		if !rep.localClose || rep.err == nil {
			t.Fatalf("expected localClose error after ForceKill, got %+v", rep)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ACP ForceKill failed to unblock waiting prompt reply goroutine")
	}
}
