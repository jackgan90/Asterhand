package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestAgySteerTimeoutKeepsTrackingSteerRPCAndInterruptNeverOrdersCancelBeforePrompt(t *testing.T) {
	// P1-1: If caller's steer context expires after dispatchPrompt writes session/prompt #2,
	// waitPromptWithSteer must keep tracking prompt #2 so prompt #1's handoff end_turn does NOT
	// prematurely finish the turn and release the write lock.
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	firstPromptSeen := make(chan struct{})
	steerPromptSeen := make(chan struct{})
	allowHandoff := make(chan struct{})
	allowSteerFinish := make(chan struct{})
	var mu sync.Mutex
	var wireMethods []string

	a.spawn = func(_ string, _ []string, _ string, _ []string) (workerProcess, error) {
		p := newPipeFakeProc()
		go func() {
			defer p.finish()
			enc := json.NewEncoder(p.outW)
			sc := bufio.NewScanner(p.inR)
			var prompt1ID int
			promptCount := 0
			for sc.Scan() {
				var msg struct {
					ID     int             `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				mu.Lock()
				wireMethods = append(wireMethods, msg.Method)
				mu.Unlock()
				switch msg.Method {
				case "initialize":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "sid-steer"}})
				case "session/prompt":
					promptCount++
					if promptCount == 1 {
						prompt1ID = msg.ID
						close(firstPromptSeen)
					} else if promptCount == 2 {
						close(steerPromptSeen)
						go func(p1, p2 int) {
							select {
							case <-allowHandoff:
							case <-p.Done():
								return
							}
							_ = enc.Encode(map[string]any{"id": p1, "result": map[string]string{"stopReason": "end_turn"}})
							select {
							case <-allowSteerFinish:
							case <-p.Done():
								return
							}
							_ = enc.Encode(map[string]any{
								"method": "session/update",
								"params": map[string]any{
									"sessionId": "sid-steer",
									"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "completed-after-timeout"}},
								},
							})
							_ = enc.Encode(map[string]any{"id": p2, "result": map[string]string{"stopReason": "end_turn"}})
						}(prompt1ID, msg.ID)
					}
				case "session/close":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{}})
				}
			}
		}()
		return p, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	h, err := a.OpenThread(ctx, ThreadOpenSpec{WorkerID: "w-st", Executable: "agy", WorkspaceRoot: ws, AccessMode: harnesses.AccessWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseThread(h)

	turnID, done, err := a.StartTurn(ctx, h, TurnStartSpec{Prompt: "first"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-firstPromptSeen

	// Steer with a short caller ctx that expires after the prompt hits the wire, BEFORE handoff resolves.
	shortCtx, shortCancel := context.WithCancel(ctx)
	steerErrCh := make(chan error, 1)
	go func() {
		steerErrCh <- a.SteerTurn(shortCtx, h, turnID, "late-steer")
	}()
	<-steerPromptSeen
	shortCancel()
	if sErr := <-steerErrCh; !errors.Is(sErr, context.Canceled) {
		t.Fatalf("expected context.Canceled from short steer caller, got %v", sErr)
	}

	// Now let prompt #1 resolve handoff. The turn MUST NOT finish yet!
	close(allowHandoff)
	select {
	case out := <-done:
		t.Fatalf("turn prematurely completed on superseded prompt handoff: %+v", out)
	case <-time.After(120 * time.Millisecond):
	}

	// Now let prompt #2 finish -> turn completes with prompt #2's answer.
	close(allowSteerFinish)
	out := <-done
	if out.State != TurnCompleted || len(out.Items) != 1 || out.Items[0].Text != "completed-after-timeout" {
		t.Fatalf("unexpected outcome after steer handoff: %+v", out)
	}

	// P1-2: After InterruptTurn, queued or concurrent SteerTurn must NEVER write session/prompt after session/cancel.
	sess := h.ProcessRef.(*acpSession)
	sess.mu.Lock()
	cancelledTurn := &acpActiveTurn{turnID: "t-cancel", sessionID: "sid-steer", interrupted: true}
	sess.active = cancelledTurn
	sess.mu.Unlock()
	if err := sess.steerBeforeWriteGuard(cancelledTurn, nil); err == nil {
		t.Fatal("expected steerBeforeWriteGuard to reject interrupted turn")
	}
	mu.Lock()
	seenCancel := false
	for _, m := range wireMethods {
		if m == "session/cancel" {
			seenCancel = true
		} else if seenCancel && m == "session/prompt" {
			t.Fatalf("observed session/prompt written after session/cancel: %v", wireMethods)
		}
	}
	mu.Unlock()
}

func TestAgySteerHonorsBeforeWriteFrameAndNeverFollowsSessionCancel(t *testing.T) {
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	firstPromptSeen := make(chan struct{})
	var mu sync.Mutex
	var wireMethods []string
	var revoked atomic.Bool

	a.spawn = func(_ string, _ []string, _ string, _ []string) (workerProcess, error) {
		p := newPipeFakeProc()
		go func() {
			defer p.finish()
			enc := json.NewEncoder(p.outW)
			sc := bufio.NewScanner(p.inR)
			var prompt1ID int
			for sc.Scan() {
				var msg struct {
					ID     int             `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				mu.Lock()
				wireMethods = append(wireMethods, msg.Method)
				mu.Unlock()
				switch msg.Method {
				case "initialize":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "sid-r2-1"}})
				case "session/prompt":
					if prompt1ID == 0 {
						prompt1ID = msg.ID
						close(firstPromptSeen)
					} else {
						_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]string{"stopReason": "end_turn"}})
					}
				case "session/cancel":
					if prompt1ID != 0 {
						_ = enc.Encode(map[string]any{"id": prompt1ID, "result": map[string]string{"stopReason": "cancelled"}})
					}
				case "session/close":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{}})
				}
			}
		}()
		return p, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	h, err := a.OpenThread(ctx, ThreadOpenSpec{WorkerID: "w-r2", Executable: "agy", WorkspaceRoot: ws, AccessMode: harnesses.AccessWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseThread(h)

	turnID, done, err := a.StartTurn(ctx, h, TurnStartSpec{
		Prompt: "first",
		BeforeWriteFrame: func() error {
			if revoked.Load() {
				return errors.New("authorization_revoked: caller credential rotated")
			}
			return nil
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-firstPromptSeen

	// P1-1: Caller revocation must block SteerTurn even before InterruptTurn runs.
	revoked.Store(true)
	if err := a.SteerTurn(ctx, h, turnID, "must-not-send"); err == nil {
		t.Fatal("expected SteerTurn blocked by turn BeforeWriteFrame after caller revocation")
	}

	// Real InterruptTurn sends session/cancel; concurrent/following SteerTurn must never write session/prompt after it.
	revoked.Store(false)
	if err := a.InterruptTurn(ctx, h, turnID); err != nil {
		t.Fatal(err)
	}
	if err := a.SteerTurn(ctx, h, turnID, "after-cancel"); err == nil {
		t.Fatal("expected SteerTurn rejected after InterruptTurn")
	}
	out := <-done
	if out.State != TurnInterrupted {
		t.Fatalf("expected TurnInterrupted, got %+v", out)
	}
	mu.Lock()
	defer mu.Unlock()
	seenCancel := false
	for _, m := range wireMethods {
		if m == "session/cancel" {
			seenCancel = true
		} else if seenCancel && m == "session/prompt" {
			t.Fatalf("session/prompt written after session/cancel: %v", wireMethods)
		}
	}
	if !seenCancel {
		t.Fatalf("expected actual session/cancel on wire, got %v", wireMethods)
	}
}

func TestAgySteerRejectsFinishedPromptAndPreservesFastSuccess(t *testing.T) {
	// P2-1: If s.pending[active.currentPromptID] is already removed (original RPC finished),
	// steerBeforeWriteGuard must refuse to dispatch a new session/prompt.
	p := newPipeFakeProc()
	defer p.finish()
	active := &acpActiveTurn{turnID: "t1", sessionID: "s1", currentPromptID: 42}
	s := &acpSession{proc: p, transport: newNDJSONRPCTransport(p, ndjsonTransportConfig{}), active: active}
	if err := s.steerBeforeWriteGuard(active, nil); err == nil {
		t.Fatal("expected steerBeforeWriteGuard to reject steer when currentPromptID is no longer pending")
	}

	// P2-2: If steer RPC completes immediately and closes steerClosed before SteerTurn enters
	// its second select, SteerTurn must still observe nil from handoff.res instead of steer_failed.
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	firstSeen := make(chan struct{})
	a.spawn = func(_ string, _ []string, _ string, _ []string) (workerProcess, error) {
		fp := newPipeFakeProc()
		go func() {
			defer fp.finish()
			enc := json.NewEncoder(fp.outW)
			sc := bufio.NewScanner(fp.inR)
			n := 0
			for sc.Scan() {
				var msg struct {
					ID     int    `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				switch msg.Method {
				case "initialize":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "sid-fast"}})
				case "session/prompt":
					n++
					if n == 1 {
						close(firstSeen)
					} else if n == 2 {
						// Complete steer RPC directly and immediately, triggering replyPending(nil) + close(steerClosed).
						_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]string{"stopReason": "end_turn"}})
					}
				case "session/close":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{}})
				}
			}
		}()
		return fp, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	h, err := a.OpenThread(ctx, ThreadOpenSpec{WorkerID: "w-fast", Executable: "agy", WorkspaceRoot: ws, AccessMode: harnesses.AccessWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseThread(h)
	turnID, done, err := a.StartTurn(ctx, h, TurnStartSpec{Prompt: "first"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-firstSeen
	if err := a.SteerTurn(ctx, h, turnID, "fast-finish"); err != nil {
		t.Fatalf("expected fast-finishing steer to return nil, got %v", err)
	}
	if out := <-done; out.State != TurnCompleted {
		t.Fatalf("expected completed turn, got %+v", out)
	}
}

func TestAgySteerCheckCallerRevocationBlocksBeforeWrite(t *testing.T) {
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	firstPromptSeen := make(chan struct{})
	var mu sync.Mutex
	var promptCount int

	a.spawn = func(_ string, _ []string, _ string, _ []string) (workerProcess, error) {
		p := newPipeFakeProc()
		go func() {
			defer p.finish()
			enc := json.NewEncoder(p.outW)
			sc := bufio.NewScanner(p.inR)
			for sc.Scan() {
				var msg struct {
					ID     int    `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				switch msg.Method {
				case "initialize":
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": "sid_caller_check"}})
				case "session/prompt":
					mu.Lock()
					promptCount++
					n := promptCount
					mu.Unlock()
					if n == 1 {
						close(firstPromptSeen)
						time.Sleep(150 * time.Millisecond)
						_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
					}
				}
			}
		}()
		return p, nil
	}

	ctx := context.Background()
	h, err := a.OpenThread(ctx, ThreadOpenSpec{Executable: "agy", WorkspaceRoot: ws, AccessMode: harnesses.AccessReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.CloseThread(h) }()

	// Caller A's BeforeWriteFrame remains valid, while Caller B is revoked right before write.
	turnID, doneCh, err := a.StartTurn(ctx, h, TurnStartSpec{
		Prompt:           "caller A turn",
		BeforeWriteFrame: func() error { return nil },
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-firstPromptSeen

	var checks atomic.Int32
	revokedCallerCtx := withSteerCallerCheck(ctx, func() error {
		// Allow initial pre-entry check, then fail at steerBeforeWriteGuard right before stdin write.
		if checks.Add(1) >= 2 {
			return core.Fail("authorization_revoked", "caller B token rotated")
		}
		return nil
	})
	err = a.SteerTurn(revokedCallerCtx, h, turnID, "caller B steer")
	var autoErr *core.Error
	if !errors.As(err, &autoErr) || autoErr.Code != "authorization_revoked" {
		t.Fatalf("expected authorization_revoked from Caller B pre-write guard, got %v", err)
	}
	<-doneCh
	mu.Lock()
	gotPrompts := promptCount
	mu.Unlock()
	if gotPrompts != 1 {
		t.Fatalf("revoked caller B must never write a second session/prompt, got %d", gotPrompts)
	}
}

func TestAgySteerFIFOReplyOrderWhenRejectedBeforeOriginalCompletion(t *testing.T) {
	// Run 50 iterations where BOTH steer rejection (-32603) FIRST and original end_turn SECOND
	// are already buffered in the single FIFO reply channel before waitPromptWithSteer processes them.
	for iter := 0; iter < 50; iter++ {
		ag := NewAntigravityAdapter()
		p := newPipeFakeProc()
		tr := newNDJSONRPCTransport(p, ndjsonTransportConfig{})
		sess := &acpSession{
			adapter:   &ag.acpWorkerAdapter,
			proc:      p,
			transport: tr,
		}
		replies := make(chan rpcReply, 8)
		turnCtx, cancel := context.WithCancel(context.Background())
		active := &acpActiveTurn{
			turnID:          "t_fifo",
			currentPromptID: 10,
			promptReplies:   replies,
			turnCtx:         turnCtx,
			turnCancel:      cancel,
			steerReq:        make(chan acpSteerHandoff, 1),
			steerClosed:     make(chan struct{}),
		}
		// Simulate steer dispatch by registering pendingID=11 via fake dispatch:
		// push -32603 for id=11 FIRST, then end_turn for id=10 SECOND (wire order).
		sess.active = active
		tr.nextID = 10
		tr.pending[10] = replies

		// Wait until steer writes to stdin, then enqueue BOTH replies in strict wire order before releasing.
		steerWritten := make(chan struct{})
		go func() {
			sc := bufio.NewScanner(p.inR)
			if sc.Scan() {
				close(steerWritten)
			}
		}()

		doneCh := make(chan rpcReply, 1)
		go func() {
			doneCh <- sess.waitAgyPromptWithSteer(10, replies, active)
		}()

		handoff := acpSteerHandoff{ctx: context.Background(), sid: "sid_1", text: "steer", res: make(chan error, 1)}
		active.steerReq <- handoff
		<-steerWritten

		// Push BOTH replies into the shared FIFO queue in exact wire arrival order:
		// 1) steer RPC id=11 rejected with -32603
		// 2) original RPC id=10 succeeds with end_turn
		replies <- rpcReply{id: 11, err: errors.New("agy rpc -32603: busy")}
		replies <- rpcReply{id: 10, result: json.RawMessage(`{"stopReason":"end_turn"}`)}

		steerErr := <-handoff.res
		turnRep := <-doneCh
		cancel()
		p.finish()

		if steerErr == nil || !errors.Is(steerErr, steerErr) || steerErr.Error() != "agy rpc -32603: busy" {
			t.Fatalf("iter %d: expected steerErr=-32603, got %v", iter, steerErr)
		}
		if turnRep.err != nil || string(turnRep.result) != `{"stopReason":"end_turn"}` {
			t.Fatalf("iter %d: expected original turn end_turn preserved, got %+v", iter, turnRep)
		}
	}
}
