package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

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
	active := &deepseekActiveTurn{turnID: "t1", sessionID: "s1", currentPromptID: 42}
	s := &deepseekSession{proc: p, active: active, pending: map[int64]chan rpcReply{}}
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

func TestACPInterruptTurnUnblocksWhenWriteMuBlocked(t *testing.T) {
	// P2-3: Holding writeMu (simulating a full stdin pipe blocked in Write) must not hang InterruptTurn.
	p := newPipeFakeProc()
	defer p.finish()
	a := NewAntigravityAdapter()
	active := &deepseekActiveTurn{turnID: "t-hung", sessionID: "s1"}
	sess := &deepseekSession{adapter: &a.acpWorkerAdapter, proc: p, active: active, sessionID: "s1"}
	h := ThreadHandle{ProcessRef: sess}

	sess.writeMu.Lock()
	start := time.Now()
	err := a.InterruptTurn(context.Background(), h, "t-hung")
	elapsed := time.Since(start)
	sess.writeMu.Unlock()

	if err == nil {
		t.Fatal("expected timeout error when writeMu is held")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("InterruptTurn hung too long (%v)", elapsed)
	}
}

func TestAgyIdleExitRespawnUsesCurrentTurnContext(t *testing.T) {
	// P2-4: After Turn 1 completes and Turn 1's context is cancelled, an idle agy process exiting
	// must respawn cleanly using Turn 2's fresh context instead of Turn 1's cancelled context.
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	var spawnCount atomic.Int32
	var firstProc *pipeFakeProc

	a.spawn = func(_ string, _ []string, _ string, _ []string) (workerProcess, error) {
		n := spawnCount.Add(1)
		fp := newPipeFakeProc()
		if n == 1 {
			firstProc = fp
		}
		go func() {
			defer fp.finish()
			enc := json.NewEncoder(fp.outW)
			sc := bufio.NewScanner(fp.inR)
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
				case "session/new", "session/resume":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "sid-respawn"}})
				case "session/prompt":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]string{"stopReason": "end_turn"}})
				case "session/close":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{}})
				}
			}
		}()
		return fp, nil
	}

	turn1Ctx, turn1Cancel := context.WithCancel(context.Background())
	h, err := a.OpenThread(turn1Ctx, ThreadOpenSpec{
		WorkerID:      "w-respawn",
		Executable:    "agy",
		WorkspaceRoot: ws,
		AccessMode:    harnesses.AccessReadOnly,
		AdmitResume: func(curCtx context.Context, _ workerProcess, resume func() error) error {
			if err := curCtx.Err(); err != nil {
				return err
			}
			return resume()
		},
	})
	if err != nil {
		t.Fatalf("Turn 1 OpenThread: %v", err)
	}
	defer a.CloseThread(h)

	_, done1, err := a.StartTurn(turn1Ctx, h, TurnStartSpec{Prompt: "turn 1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := <-done1; out.State != TurnCompleted {
		t.Fatalf("Turn 1 failed: %+v", out)
	}
	// Cancel Turn 1 context (as service_runner defer rt.signalCancel does) and let idle proc exit!
	turn1Cancel()
	firstProc.finish()
	sess := h.ProcessRef.(*deepseekSession)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		closed := sess.closed
		sess.mu.Unlock()
		if closed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	turn2Ctx, turn2Cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer turn2Cancel()
	_, done2, err := a.StartTurn(turn2Ctx, h, TurnStartSpec{Prompt: "turn 2"}, nil)
	if err != nil {
		t.Fatalf("Turn 2 respawn failed with fresh ctx: %v", err)
	}
	if out := <-done2; out.State != TurnCompleted {
		t.Fatalf("Turn 2 failed: %+v", out)
	}
	if spawnCount.Load() != 2 {
		t.Fatalf("expected 2 spawns (initial + idle respawn), got %d", spawnCount.Load())
	}
}

func TestAgyReadOnlyCommandFiltersRound2(t *testing.T) {
	// P2-5: Quoted paths containing spaces under nodeHome must be caught.
	ws := t.TempDir()
	spacedNodeHome := filepath.Join(t.TempDir(), "Asterhand Data With Spaces")
	cmd := `Get-Content "` + filepath.Join(spacedNodeHome, "node.json") + `"`
	if !commandTouchesHardRedline(cmd, ws, spacedNodeHome) {
		t.Fatalf("expected quoted nodeHome path with spaces to trigger hard redline: %s", cmd)
	}

	// P2-6 & P2-8: Write flags (including quoted) on git diff/log/show and go env must be rejected.
	for _, bad := range []string{
		"git diff --output=patch.txt",
		`git diff "--output=patch with spaces.txt"`,
		"git diff --output patch.txt HEAD",
		"git log --output=log.txt -n 1",
		"go env -w GOOS=linux",
		"go env -u GOOS",
	} {
		if isSafeReadOnlyAgyCommand(bad) {
			t.Errorf("expected mutating flag command blocked: %q", bad)
		}
	}
	if isClaudeAlignedReadOnlyGitCommand("git diff --output=patch.txt") || isClaudeAlignedReadOnlyGitCommand(`git diff "--output=patch.txt"`) {
		t.Error("expected ask_human git diff --output to require approval")
	}

	// P3-1 (R2 & R3): Optional commit arg on git branch/tag and literal --output in git grep must be allowed.
	for _, ok := range []string{
		"git branch --merged",
		"git branch --no-merged",
		"git branch --contains",
		"git branch --merged main",
		"git tag --contains",
		"git tag --merged HEAD",
		"git grep -l -e --output -- internal",
		"git diff -- --output=literal.txt",
		"go env GOOS GOARCH",
	} {
		if !isSafeReadOnlyAgyCommand(ok) {
			t.Errorf("expected read-only query allowed: %q", ok)
		}
	}
}

func TestAgyMultiQuestionValidationAndClaudeIsOther(t *testing.T) {
	// P2-8: Claude AskUserQuestion sets IsOther=true so multi-question UI retains free-text inputs.
	claudeReq := parseClaudeInteractionRequest("AskUserQuestion", json.RawMessage(`{
		"questions":[
			{"id":"q1","question":"Pick color","options":[{"label":"Red"},{"label":"Blue"}]},
			{"id":"q2","question":"Pick mode","options":[{"label":"Fast"},{"label":"Deep"}]}
		]
	}`))
	if len(claudeReq.Questions) != 2 || !claudeReq.Questions[0].IsOther || !claudeReq.Questions[1].IsOther {
		t.Fatalf("expected Claude AskUserQuestion questions to set IsOther=true, got %+v", claudeReq.Questions)
	}

	// P2-7: Single-select elicitation content prefers the last non-empty value if both option and custom were sent.
	var ep agyElicitationSchema
	if err := json.Unmarshal([]byte(`{
		"requestedSchema":{
			"properties":{
				"q1":{"type":"string","title":"Color","oneOf":[{"const":"1","title":"Red"}]},
				"q1_other":{"type":"string","title":"Other"},
				"q2":{"type":"string","title":"Mode","oneOf":[{"const":"1","title":"Fast"}]}
			},
			"required":["q1","q2"]
		}
	}`), &ep); err != nil {
		t.Fatal(err)
	}
	fields, qs := parseAgyElicitationFields(ep)
	if len(qs) != 2 || !qs[0].Required || !qs[1].Required {
		t.Fatalf("expected Required=true preserved from schema, got %+v", qs)
	}
	content := buildAgyElicitationContent(fields, InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"q1": {"Red", "Purple"}, "q2": {"Fast"}},
	})
	if content["q1_other"] != "Purple" || content["q2"] != "1" {
		t.Fatalf("expected custom single-select override Purple and q2=1, got %+v", content)
	}
	// R3 P2-5: Question title alias key & blank slice with text fallback match validator semantics.
	contentAlias := buildAgyElicitationContent(fields, InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"Color": {"Red"}, "q2": {"  "}},
		Text:     "FallbackMode",
	})
	if contentAlias["q1"] != "1" || contentAlias["q2"] != "FallbackMode" {
		t.Fatalf("expected title alias + blank-slice fallback content, got %+v", contentAlias)
	}

	// P2-9: Service.ReplyTurnWithReceipt rejects partial/unknown multi-question answers WITHOUT closing the request.
	svc, ws := setupInteractiveTestService(t, harnesses.HarnessAntigravity, NewAntigravityAdapter())
	turnID := "turn_multi_q"
	now := time.Now().UTC()
	if err := svc.store.SaveTurn(Turn{
		ID: turnID, WorkerID: "w_mq", WorkspaceID: "ws_mq", HarnessID: harnesses.HarnessAntigravity,
		State: TurnWaitingInput, StartedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	pi := &pendingInteraction{
		view: InteractionView{
			RequestID: "req_mq",
			Kind:      InteractionInput,
			TurnID:    turnID,
			WorkerID:  "w_mq",
			Questions: qs,
		},
		decisionCh: make(chan InteractionDecision, 1),
	}
	svc.mu.Lock()
	svc.interactions["req_mq"] = pi
	svc.mu.Unlock()

	// Partial answer (only q1) must return invalid_parameters and keep req_mq pending!
	if _, err := svc.ReplyTurnWithReceipt(ReplyInput{
		TurnID:    turnID,
		RequestID: "req_mq",
		Answers:   map[string][]string{"q1": {"Red"}},
	}); err == nil {
		t.Fatal("expected partial multi-question reply to fail with invalid_parameters")
	}
	if svc.pendingForTurn(turnID) == nil {
		t.Fatal("rejected partial reply must NOT consume/close the pending interaction")
	}

	// Unknown question key must also be rejected while keeping req_mq pending!
	if _, err := svc.ReplyTurnWithReceipt(ReplyInput{
		TurnID:    turnID,
		RequestID: "req_mq",
		Answers:   map[string][]string{"bad_key": {"Red"}},
	}); err == nil {
		t.Fatal("expected unknown question key to fail with invalid_parameters")
	}
	if svc.pendingForTurn(turnID) == nil {
		t.Fatal("rejected unknown-key reply must NOT consume/close the pending interaction")
	}

	// R3 P2-7: DecideInteractionHuman must also reject partial multi-question answers without closing req_mq.
	if _, err := svc.DecideInteractionHuman("req_mq", InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"q1": {"Red"}},
	}); err == nil {
		t.Fatal("expected partial DecideInteractionHuman to fail with invalid_parameters")
	}
	if svc.pendingForTurn(turnID) == nil {
		t.Fatal("rejected partial DecideInteractionHuman must NOT consume the pending interaction")
	}

	// Complete retry must succeed and deliver both answers!
	if _, err := svc.ReplyTurnWithReceipt(ReplyInput{
		TurnID:    turnID,
		RequestID: "req_mq",
		Answers:   map[string][]string{"q1": {"Red"}, "q2": {"Fast"}},
	}); err != nil {
		t.Fatalf("expected complete multi-question retry to succeed, got %v", err)
	}
	dec := <-pi.decisionCh
	if dec.Decision != DecisionAnswer || len(dec.Answers) != 2 {
		t.Fatalf("unexpected delivered decision: %+v", dec)
	}
	_ = ws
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
			return automation.Fail("authorization_revoked", "caller B token rotated")
		}
		return nil
	})
	err = a.SteerTurn(revokedCallerCtx, h, turnID, "caller B steer")
	var autoErr *automation.Error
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
		sess := &deepseekSession{
			adapter: &DeepSeekAdapter{agy: &AntigravityAdapter{}},
			pending: map[int64]chan rpcReply{},
		}
		replies := make(chan rpcReply, 8)
		turnCtx, cancel := context.WithCancel(context.Background())
		active := &deepseekActiveTurn{
			turnID:          "t_fifo",
			currentPromptID: 10,
			promptReplies:   replies,
			turnCtx:         turnCtx,
			turnCancel:      cancel,
			steerReq:        make(chan agySteerHandoff, 1),
			steerClosed:     make(chan struct{}),
		}
		// Simulate steer dispatch by registering pendingID=11 via fake dispatch:
		// push -32603 for id=11 FIRST, then end_turn for id=10 SECOND (wire order).
		p := newPipeFakeProc()
		sess.proc = p
		sess.active = active
		sess.nextID = 10
		sess.pending[10] = replies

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
			doneCh <- sess.waitPromptWithSteer(10, replies, active)
		}()

		handoff := agySteerHandoff{ctx: context.Background(), sid: "sid_1", text: "steer", res: make(chan error, 1)}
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

func TestAgyExplicitOptionalMultiQuestionAllowsPartialAnswer(t *testing.T) {
	var ep agyElicitationSchema
	if err := json.Unmarshal([]byte(`{
		"requestedSchema":{
			"properties":{
				"q1":{"type":"string","title":"Update README?"},
				"q2":{"type":"string","title":"Extra notes?"}
			},
			"required":[]
		}
	}`), &ep); err != nil {
		t.Fatal(err)
	}
	_, qs := parseAgyElicitationFields(ep)
	if len(qs) != 2 || qs[0].Required || qs[1].Required {
		t.Fatalf("expected two optional questions, got %+v", qs)
	}
	// ExplicitRequired=true allows answering only q1 while still rejecting completely empty answers.
	if err := validateInputReplyAnswers(qs, true, "", map[string][]string{"q1": {"yes"}}); err != nil {
		t.Fatalf("expected partial answer allowed for explicit required:[], got %v", err)
	}
	if err := validateInputReplyAnswers(qs, true, "", map[string][]string{}); err == nil {
		t.Fatal("expected completely empty submission to still fail")
	}
	// Legacy multi-question without ExplicitRequired still requires all questions.
	if err := validateInputReplyAnswers(qs, false, "", map[string][]string{"q1": {"yes"}}); err == nil {
		t.Fatal("expected legacy multi-question without ExplicitRequired to still require q2")
	}

	// Verify Service.DecideInteractionHuman honors ExplicitRequired=true end-to-end.
	svc, _ := setupInteractiveTestService(t, harnesses.HarnessAntigravity, NewAntigravityAdapter())
	turnID := "turn_opt_q"
	now := time.Now().UTC()
	if err := svc.store.SaveTurn(Turn{
		ID: turnID, WorkerID: "w_opt", WorkspaceID: "ws_opt", HarnessID: harnesses.HarnessAntigravity,
		State: TurnWaitingInput, StartedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	pi := &pendingInteraction{
		view: InteractionView{
			RequestID:        "req_opt",
			Kind:             InteractionInput,
			TurnID:           turnID,
			WorkerID:         "w_opt",
			ExplicitRequired: true,
			Questions:        qs,
		},
		decisionCh: make(chan InteractionDecision, 1),
	}
	svc.mu.Lock()
	svc.interactions["req_opt"] = pi
	svc.mu.Unlock()
	if _, err := svc.DecideInteractionHuman("req_opt", InteractionDecision{
		Decision: DecisionAnswer,
		Answers:  map[string][]string{"q1": {"yes"}},
	}); err != nil {
		t.Fatalf("expected human partial answer for explicit optional multi-question to succeed, got %v", err)
	}
	dec := <-pi.decisionCh
	if dec.Answers["q1"][0] != "yes" {
		t.Fatalf("unexpected delivered answer: %+v", dec)
	}
}
