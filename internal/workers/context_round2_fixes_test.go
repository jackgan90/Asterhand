package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// TestR2P01ActiveTurnAckPersistFailureCannotBeResolvedOrLoseWriteLock verifies
// that a transient DB failure persisting turn_accepted while a turn is STILL
// actively running NEVER inserts the active turn into pendingReconcile, NEVER
// lets ResolveTurn close the running turn or drop its active worktree write lock,
// and cleanly flushes delivered + SID when the turn finishes once DB recovers.
func TestR2P01ActiveTurnAckPersistFailureCannotBeResolvedOrLoseWriteLock(t *testing.T) {
	acceptedEmitted := make(chan struct{})
	releaseFinish := make(chan struct{})
	claudeA := &multiHarnessAdapter{
		id: harnesses.HarnessClaudeCode,
		fakeAdapter: fakeAdapter{
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				ch := make(chan TurnOutcome, 1)
				go func() {
					if onEvent != nil {
						onEvent(AdapterEvent{
							Kind:            "turn_accepted",
							NativeSessionID: handle.NativeSessionID,
							AttemptTurnID:   spec.AttemptTurnID,
						})
					}
					close(acceptedEmitted)
					<-releaseFinish
					ch <- TurnOutcome{
						State:        TurnCompleted,
						NativeTurnID: spec.ClientCorrelationID,
						Items: []NativeItem{
							{Type: "agentMessage", Phase: "final_answer", Text: "active turn completed safely"},
						},
					}
				}()
				return spec.ClientCorrelationID, ch, nil
			},
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{}, claudeA)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "R2-P0-1 topic", "R2-P0-1 answer")

	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessClaudeCode,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessWorkspaceWrite,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessClaudeCode,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Inject transient DB error on snapshot update to delivered ONLY (dispatch succeeds).
	if _, err := svc.store.db.Exec(`CREATE TRIGGER fail_snap_delivered BEFORE UPDATE ON worker_context_snapshots WHEN NEW.status = 'delivered' BEGIN SELECT RAISE(ABORT, 'transient ack db failure'); END;`); err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "write task"})
	if err != nil {
		t.Fatal(err)
	}
	<-acceptedEmitted

	// Drop the transient DB error while the turn is STILL running.
	if _, err := svc.store.db.Exec(`DROP TRIGGER fail_snap_delivered`); err != nil {
		t.Fatal(err)
	}

	// ResolveTurn MUST reject the still-running turn with conflict and MUST NOT release its active write lock!
	if _, rErr := svc.ResolveTurn(t1.ID, "operator", "premature resolve"); testErrCode(rErr) != "conflict" {
		t.Fatalf("expected conflict resolving still-active turn after transient ACK error, got %v", rErr)
	}
	if _, bErr := svc.Send(context.Background(), SendInput{WorkerID: peer.ID, Prompt: "concurrent writer"}); testErrCode(bErr) != "worktree_busy" {
		t.Fatalf("expected peer workspace_write worker STILL blocked by active write lock, got %v", bErr)
	}

	// Let original turn finish -> ensureContextAcceptedPersisted flushes delivered + formal SID,
	// turn commits TurnCompleted, and ONLY THEN does the write lock release.
	close(releaseFinish)
	finalT, _, _, err := svc.Wait(context.Background(), t1.ID, ws.ID, 5*time.Second)
	if err != nil || finalT.State != TurnCompleted || !finalT.AnswerAvailable {
		t.Fatalf("expected active turn to complete cleanly after DB recovery, got state=%s avail=%v err=%v", finalT.State, finalT.AnswerAvailable, err)
	}
	wkAfter, err := svc.GetWorker(wk.ID, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if wkAfter.ContextSnapshot == nil || wkAfter.ContextSnapshot.Status != SnapshotDelivered || wkAfter.NativeSessionID == "" {
		t.Fatalf("expected delivered snapshot and promoted SID after flush, got snap=%+v sid=%q", wkAfter.ContextSnapshot, wkAfter.NativeSessionID)
	}
}

// TestR2P11LateCodexAckPersistFailureRecoversBeforeResolve verifies that when a
// late Codex turn/start ACK fails to persist transiently into SQLite, Service
// retains it in pendingLateAcks and flushes it before ResolveTurn, so ResolveTurn
// takes Branch B (preserving delivered + formal SID) instead of Branch C purging it.
func TestR2P11LateCodexAckPersistFailureRecoversBeforeResolve(t *testing.T) {
	startEntered := make(chan struct{})
	releaseLateAck := make(chan struct{})
	codexA := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			close(startEntered)
			<-releaseLateAck
			return "nt_late_recovered", make(chan TurnOutcome, 1), nil
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, codexA)
	svc.SetBudgets(Budgets{InterruptGrace: 80 * time.Millisecond})
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "R2-P1-1 topic", "R2-P1-1 answer")

	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessReadOnly,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "slow start"})
	if err != nil {
		t.Fatal(err)
	}
	<-startEntered
	if _, err := svc.Cancel(context.Background(), t1.ID, ws.ID); err != nil {
		t.Fatal(err)
	}
	mid, _ := svc.GetTurn(t1.ID, ws.ID)
	if mid.State != TurnReconcile {
		t.Fatalf("expected TurnReconcile after cancel during unacked start, got %s", mid.State)
	}

	// Inject transient DB error before late Codex ACK arrives!
	if _, err := svc.store.db.Exec(`CREATE TRIGGER fail_late_ack BEFORE UPDATE ON worker_context_snapshots WHEN NEW.status = 'delivered' BEGIN SELECT RAISE(ABORT, 'db down on late ack'); END;`); err != nil {
		t.Fatal(err)
	}
	close(releaseLateAck)

	// Wait until late ACK lands in svc.pendingLateAcks.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		svc.mu.Lock()
		_, queued := svc.pendingLateAcks[t1.ID]
		svc.mu.Unlock()
		if queued {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	svc.mu.Lock()
	_, queued := svc.pendingLateAcks[t1.ID]
	svc.mu.Unlock()
	if !queued {
		t.Fatal("expected failed late Codex ACK to be retained in pendingLateAcks")
	}

	// Drop trigger -> DB recovers -> ResolveTurn MUST flush pendingLateAcks FIRST and execute Branch B!
	if _, err := svc.store.db.Exec(`DROP TRIGGER fail_late_ack`); err != nil {
		t.Fatal(err)
	}
	resolved, err := svc.ResolveTurn(t1.ID, "operator", "manual close after recovery")
	if err != nil || resolved.State != TurnFailed || resolved.NativeTurnID != "nt_late_recovered" {
		t.Fatalf("expected ResolveTurn to preserve late native_turn_id and close cleanly, got %+v err=%v", resolved, err)
	}
	wkAfter, err := svc.GetWorker(wk.ID, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if wkAfter.ContextSnapshot == nil || wkAfter.ContextSnapshot.Status != SnapshotDelivered || wkAfter.NativeSessionID == "" || wkAfter.SessionEpoch != 1 {
		t.Fatalf("expected Branch B (delivered + formal SID + epoch 1), got snap=%+v sid=%q epoch=%d", wkAfter.ContextSnapshot, wkAfter.NativeSessionID, wkAfter.SessionEpoch)
	}
}

// TestR2P12RevocationDuringFinalizeDoesNotPublishAnswer verifies that if a caller
// credential is rotated/revoked right before finalizeTurn commits TurnCompleted,
// commitFinalizedTurn pivots atomically to TurnCancelledRevoked and never publishes a normal answer.
func TestR2P12RevocationDuringFinalizeDoesNotPublishAnswer(t *testing.T) {
	svc, hs, ws, _ := setupContextTestEnv(t, &fakeAdapter{})
	tr := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		CollabCallerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	tok, err := hs.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	p, ok, err := hs.AuthenticateCaller(tok)
	if err != nil || !ok {
		t.Fatalf("AuthenticateCaller: ok=%v err=%v", ok, err)
	}

	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:         harnesses.HarnessCodex,
		WorkspaceRoot:     ws.RootPath,
		AccessMode:        harnesses.AccessReadOnly,
		CallerID:          p.CallerID,
		CollabCallerEpoch: p.CollabCallerEpoch,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tRow := Turn{
		ID:          "turn_r2p12_race",
		WorkerID:    wk.ID,
		WorkspaceID: ws.ID,
		HarnessID:   harnesses.HarnessCodex,
		AccessMode:  harnesses.AccessReadOnly,
		CallerID:    p.CallerID,
		State:       TurnRunning,
		StartedAt:   now,
		UpdatedAt:   now,
	}
	wk.State = WorkerRunning
	wk.ActiveTurnID = tRow.ID
	if err := svc.store.SaveTurnAndWorker(tRow, &wk); err != nil {
		t.Fatal(err)
	}
	rt := &runningTurn{
		turnID:      tRow.ID,
		workerID:    wk.ID,
		workspaceID: ws.ID,
		harnessID:   harnesses.HarnessCodex,
		accessMode:  harnesses.AccessReadOnly,
		callerID:    p.CallerID,
		callerEpoch: p.CollabCallerEpoch,
	}
	// Rotate caller credential BEFORE finalizeTurn commits (simulating revocation during SaveResultText/CaptureVCSSnapshot).
	if _, err := hs.IssueCallerCredential(harnesses.HarnessAntigravity); err != nil {
		t.Fatal(err)
	}

	committed, err := svc.finalizeTurn(rt, &wk, &tRow, TurnCompleted, []NativeItem{
		{Type: "agentMessage", Phase: "final_answer", Text: "SECRET_SHOULD_NOT_BE_PUBLISHED"},
	}, "", "")
	if err != nil || !committed {
		t.Fatalf("finalizeTurn failed: committed=%v err=%v", committed, err)
	}
	if tRow.State != TurnCancelledRevoked || tRow.AnswerAvailable || tRow.ErrorCode != "authorization_revoked" {
		t.Fatalf("expected atomic pivot to TurnCancelledRevoked without answer, got state=%s avail=%v code=%s", tRow.State, tRow.AnswerAvailable, tRow.ErrorCode)
	}
	page, err := svc.ReadResult(tRow.ID, ws.ID, 0, 4096)
	if err != nil || page.AnswerAvailable || page.Text != "" {
		t.Fatalf("ReadResult MUST NOT expose answer after revoked finalize pivot: page=%+v err=%v", page, err)
	}
}

// TestR2P13WriteRevokeEpochFilterAndExeBinding verifies that RevokeWorkerWriteHarness
// filters by newWriteEpoch (so a delayed callback after re-enabling write never kills
// a newly admitted workspace_write turn) and Service.Send binds exe from the verified snapshot.
func TestR2P13WriteRevokeEpochFilterAndExeBinding(t *testing.T) {
	ws2 := t.TempDir()
	var (
		mu          sync.Mutex
		seenExes    []string
		t1Start     = make(chan struct{})
		t1Interrupt = make(chan struct{})
		t2Start     = make(chan struct{})
		t2Finish    = make(chan struct{})
	)
	codexA := &fakeAdapter{
		openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
			mu.Lock()
			seenExes = append(seenExes, spec.Executable)
			mu.Unlock()
			return ThreadHandle{NativeSessionID: "sid_" + spec.WorkerID}, nil
		},
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			ch := make(chan TurnOutcome, 1)
			if strings.Contains(spec.Prompt, "TURN_ONE") {
				close(t1Start)
				go func() {
					<-t1Interrupt
					ch <- TurnOutcome{State: TurnCancelled, NativeTurnID: "nt1"}
				}()
			} else {
				close(t2Start)
				go func() {
					<-t2Finish
					ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: "nt2", Items: []NativeItem{{Type: "agentMessage", Phase: "final_answer", Text: "new write turn ok"}}}
				}()
			}
			return "nt_" + spec.AttemptTurnID, ch, nil
		},
		interruptFn: func(ctx context.Context, handle ThreadHandle, nativeTurnID string) error {
			select {
			case <-t1Interrupt:
			default:
				close(t1Interrupt)
			}
			return nil
		},
	}
	svc, hs, ws1, _ := setupContextTestEnv(t, codexA)
	if _, _, err := hs.ResolveWorkspace(ws2, harnesses.AccessWorkspaceWrite); err != nil {
		t.Fatal(err)
	}
	exe1 := filepath.Join(t.TempDir(), "codex-v1.exe")
	exe2 := filepath.Join(t.TempDir(), "codex-v2.exe")
	_ = os.WriteFile(exe1, []byte("v1"), 0600)
	_ = os.WriteFile(exe2, []byte("v2"), 0600)
	tr, fl := true, false
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &tr, AllowWorkspaceWrite: &tr, ManualPath: &exe1}); err != nil {
		t.Fatal(err)
	}
	w1, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws1.RootPath, AccessMode: harnesses.AccessWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	w2, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws2, AccessMode: harnesses.AccessWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}

	// Capture delayed write-revoke callback instead of invoking immediately.
	var delayedWriteEpoch uint64
	hs.OnRevokeWorkerWrite = func(hid string, ep uint64) { delayedWriteEpoch = ep }

	turn1, err := svc.Send(context.Background(), SendInput{WorkerID: w1.ID, Prompt: "TURN_ONE"})
	if err != nil {
		t.Fatal(err)
	}
	<-t1Start

	// Disable write (bumping writeEpoch -> delayedWriteEpoch) then re-enable write with exe2.
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, AllowWorkspaceWrite: &fl}); err != nil {
		t.Fatal(err)
	}
	if delayedWriteEpoch <= 1 {
		t.Fatalf("expected bumped delayedWriteEpoch, got %d", delayedWriteEpoch)
	}
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, AllowWorkspaceWrite: &tr, ManualPath: &exe2}); err != nil {
		t.Fatal(err)
	}

	// Start turn2 at the newer writeEpoch & exe2.
	turn2, err := svc.Send(context.Background(), SendInput{WorkerID: w2.ID, Prompt: "TURN_TWO"})
	if err != nil {
		t.Fatal(err)
	}
	<-t2Start

	// Now deliver the delayed write revoke callback for delayedWriteEpoch:
	// turn1 (admitted before delayedWriteEpoch) MUST be revoked; turn2 (admitted at delayedWriteEpoch) MUST survive!
	svc.RevokeWorkerWriteHarness(harnesses.HarnessCodex, delayedWriteEpoch)
	res1, _, _, err := svc.Wait(context.Background(), turn1.ID, ws1.ID, 3*time.Second)
	if err != nil || res1.State != TurnCancelledRevoked {
		t.Fatalf("expected old write turn1 revoked, got state=%s err=%v", res1.State, err)
	}
	close(t2Finish)
	res2, _, _, err := svc.Wait(context.Background(), turn2.ID, w2.WorkspaceID, 3*time.Second)
	if err != nil || res2.State != TurnCompleted || !res2.AnswerAvailable {
		t.Fatalf("newly admitted write turn2 MUST survive stale write revoke callback: state=%s avail=%v err=%v", res2.State, res2.AnswerAvailable, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenExes) != 2 || seenExes[0] != exe1 || seenExes[1] != exe2 {
		t.Fatalf("expected exact ManualPath executable bindings [%s, %s], got %v", exe1, exe2, seenExes)
	}
}

// TestR2P14ClaudeEmptyAssistantAndDeepSeekBlockedAndStaleProc verifies native
// acceptance edge cases on Claude and DeepSeek adapters.
func TestR2P14ClaudeEmptyAssistantAndDeepSeekBlockedAndStaleProc(t *testing.T) {
	// 1. Claude empty assistant object / empty content MUST NOT emit turn_accepted.
	var claudeAccepted atomic.Int32
	p1 := newPipeFakeProc()
	cs := &claudeSession{
		proc:      p1,
		sessionID: "cl_sid_1",
		active: &claudeActiveTurn{
			attemptTurnID: "turn_cl_1",
			onEvent: func(ev AdapterEvent) {
				if ev.Kind == "turn_accepted" {
					claudeAccepted.Add(1)
				}
			},
		},
	}
	cs.handleAssistant(p1, json.RawMessage(`{}`), true)
	cs.handleAssistant(p1, json.RawMessage(`{"id":"m0","content":[]}`), true)
	cs.handleAssistant(p1, json.RawMessage(`{"id":"m1","content":[{"type":"text","text":"   "}]}`), true)
	if claudeAccepted.Load() != 0 {
		t.Fatalf("Claude empty assistant messages must NOT emit turn_accepted, got %d", claudeAccepted.Load())
	}
	cs.handleAssistant(p1, json.RawMessage(`{"id":"m2","content":[{"type":"text","text":"real answer"}]}`), true)
	if claudeAccepted.Load() != 1 {
		t.Fatalf("Claude real assistant text must emit turn_accepted once, got %d", claudeAccepted.Load())
	}

	// 2. DeepSeek: blockedCode != "" WITH valid matching stopReason="cancelled" MUST emit turn_accepted!
	var dshAccepted atomic.Int32
	ds := &deepseekSession{sessionID: "dsh_sid_block"}
	act := &deepseekActiveTurn{
		turnID:        "dt1",
		attemptTurnID: "turn_dsh_1",
		sessionID:     "dsh_sid_block",
		blockedCode:   TurnBlockedApproval,
		blockedMsg:    "blocked",
		done:          make(chan TurnOutcome, 1),
		onEvent: func(ev AdapterEvent) {
			if ev.Kind == "turn_accepted" {
				dshAccepted.Add(1)
			}
		},
	}
	ds.active = act
	repCh := make(chan rpcReply, 1)
	repCh <- rpcReply{result: json.RawMessage(`{"stopReason":"cancelled"}`)}
	ds.awaitPromptResponse(repCh, act)
	out := <-act.done
	if out.State != TurnBlockedApproval {
		t.Fatalf("expected TurnBlockedApproval outcome, got %s", out.State)
	}
	if dshAccepted.Load() != 1 {
		t.Fatalf("expected turn_accepted on matching stopReason=cancelled even when blockedCode set, got %d", dshAccepted.Load())
	}

	// 3. DeepSeek: stale proc handleSessionUpdate MUST NOT emit turn_accepted on swapped active proc!
	staleProc := newPipeFakeProc()
	liveProc := newPipeFakeProc()
	var staleAccepted atomic.Int32
	ds2 := &deepseekSession{
		proc:      liveProc,
		sessionID: "dsh_sid_live",
		active: &deepseekActiveTurn{
			turnID:        "dt2",
			attemptTurnID: "turn_dsh_2",
			sessionID:     "dsh_sid_live",
			onEvent: func(ev AdapterEvent) {
				if ev.Kind == "turn_accepted" {
					staleAccepted.Add(1)
				}
			},
		},
	}
	ds2.handleSessionUpdate(staleProc, json.RawMessage(`{"sessionId":"dsh_sid_live","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"stale"}}}`))
	if staleAccepted.Load() != 0 {
		t.Fatalf("stale proc update must NOT emit turn_accepted on live DeepSeek session, got %d", staleAccepted.Load())
	}
}

// TestR2P17DecideInteractionHumanSecretPersistFailureRefusesDelivery verifies
// that DecideInteractionHuman persists Turn.HasSecretInput=true BEFORE claiming
// and delivering a secret answer, and keeps the interaction pending on DB failure.
func TestR2P17DecideInteractionHumanSecretPersistFailureRefusesDelivery(t *testing.T) {
	delivered := make(chan InteractionDecision, 1)
	codexA := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			ch := make(chan TurnOutcome, 1)
			go func() {
				dec, _ := spec.OnInteraction(context.Background(), InteractionRequest{
					Kind: InteractionInput,
					Questions: []InteractionQuestion{
						{ID: "api_key", Question: "Enter secret key", IsSecret: true},
					},
				})
				delivered <- dec
				ch <- TurnOutcome{
					State:        TurnCompleted,
					NativeTurnID: "nt_sec",
					Items:        []NativeItem{{Type: "agentMessage", Phase: "final_answer", Text: "used secret"}},
				}
			}()
			return "nt_sec", ch, nil
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, codexA)
	wk, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := svc.Send(context.Background(), SendInput{WorkerID: wk.ID, Prompt: "secret task"})
	if err != nil {
		t.Fatal(err)
	}

	// Wait until the secret interaction is pending.
	var reqID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, iv := range svc.ListAllPendingInteractions() {
			if iv.TurnID == t1.ID {
				reqID = iv.RequestID
				break
			}
		}
		if reqID != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatal("timed out waiting for pending secret interaction")
	}

	// Force SaveTurn failure on turns table BEFORE submitting secret answer.
	if _, err := svc.store.db.Exec(`CREATE TRIGGER fail_secret_flag BEFORE UPDATE ON turns BEGIN SELECT RAISE(ABORT, 'disk error saving secret flag'); END;`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecideInteractionHuman(reqID, InteractionDecision{Decision: DecisionAnswer, Text: "MY_SECRET_VALUE"}); err == nil {
		t.Fatal("expected DecideInteractionHuman to fail when HasSecretInput cannot be persisted")
	}
	// Secret MUST NOT have been delivered, and interaction MUST still be pending!
	select {
	case dec := <-delivered:
		t.Fatalf("secret answer was delivered despite DB persist failure: %+v", dec)
	case <-time.After(100 * time.Millisecond):
	}
	if len(svc.ListAllPendingInteractions()) != 1 {
		t.Fatalf("expected interaction to remain pending after DB failure, got %d", len(svc.ListAllPendingInteractions()))
	}

	// Drop trigger -> retry succeeds -> HasSecretInput=true persisted -> WorkerReader excludes this turn!
	if _, err := svc.store.db.Exec(`DROP TRIGGER fail_secret_flag`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecideInteractionHuman(reqID, InteractionDecision{Decision: DecisionAnswer, Text: "MY_SECRET_VALUE"}); err != nil {
		t.Fatalf("retry DecideInteractionHuman after recovery failed: %v", err)
	}
	dec := <-delivered
	if dec.Decision != DecisionAnswer || dec.Text != "MY_SECRET_VALUE" {
		t.Fatalf("unexpected delivered decision: %+v", dec)
	}
	doneT, _, _, err := svc.Wait(context.Background(), t1.ID, ws.ID, 3*time.Second)
	if err != nil || doneT.State != TurnCompleted || !doneT.HasSecretInput {
		t.Fatalf("expected completed turn with HasSecretInput=true, got state=%s secret=%v err=%v", doneT.State, doneT.HasSecretInput, err)
	}
	readRes, err := svc.store.ReadCompletedTurnsForContext(context.Background(), wk.ID, maxWorkerContextTurns)
	if err != nil || len(readRes.Rows) != 0 || !readRes.HasSecretSkipped {
		t.Fatalf("expected secret-input turn excluded from WorkerReader, got rows=%d secretSkipped=%v err=%v", len(readRes.Rows), readRes.HasSecretSkipped, err)
	}
}

// TestR2P18WorkerReaderChunkedPagingAndCancellation verifies paged metadata +
// out-of-lock chunk redaction and immediate ctx cancellation on ReadCompletedTurnsForContext.
func TestR2P18WorkerReaderChunkedPagingAndCancellation(t *testing.T) {
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{})
	now := time.Now().UTC()
	src, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	// Seed 140 completed turns (> 128 metadata page size) including a large chunked answer containing a secret token.
	for i := 1; i <= 140; i++ {
		tid := "turn_page_" + strings.Repeat("0", 3-len(itoa(i))) + itoa(i)
		ans := "answer " + itoa(i)
		if i == 140 {
			ans = strings.Repeat("body ", 4000) + "\nsk-ant-api03-1234567890abcdefghijklmnop\n" + strings.Repeat("tail ", 4000)
		}
		tr := Turn{
			ID: tid, WorkerID: src.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
			TurnSeq: i, State: TurnCompleted, AnswerAvailable: true, AnswerSource: AnswerSourceFinal,
			PromptBytes: 12, StartedAt: now.Add(time.Duration(i) * time.Second), UpdatedAt: now.Add(time.Duration(i) * time.Second),
		}
		if _, _, err := svc.store.SaveNewTurnWithSnapshotCheck(tr, nil, "prompt "+itoa(i), now); err != nil {
			t.Fatal(err)
		}
		if n, _, err := svc.store.SaveResultText(tid, ans, now); err == nil {
			tr.ResultBytes = n
			_ = svc.store.SaveTurn(tr)
		}
	}

	// 1. Cancelled context aborts immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.store.ReadCompletedTurnsForContext(cctx, src.ID, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// 2. Full paged read preserves Window 0 anchor (turn 1) + newest 9 turns (132..140) with redaction outside Store.mu.
	readRes, err := svc.store.ReadCompletedTurnsForContext(context.Background(), src.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(readRes.Rows) != 10 || readRes.OmittedTurns != 130 {
		t.Fatalf("expected 10 rows and 130 omitted turns, got rows=%d omitted=%d", len(readRes.Rows), readRes.OmittedTurns)
	}
	if readRes.Rows[0].Turn.TurnSeq != 1 || readRes.Rows[9].Turn.TurnSeq != 140 {
		t.Fatalf("expected anchor seq=1 and tail seq=140, got first=%d last=%d", readRes.Rows[0].Turn.TurnSeq, readRes.Rows[9].Turn.TurnSeq)
	}
	if strings.Contains(readRes.Rows[9].AnswerText, "sk-ant-api03-") || !strings.Contains(readRes.Rows[9].AnswerText, "[REDACTED:") {
		t.Fatalf("expected chunked answer redacted outside lock, got len=%d", len(readRes.Rows[9].AnswerText))
	}
}

// TestR2P24CreateSummaryDirectAndOperationLookupPropagatesError verifies that
// Service.Create returns CreateContextSummary directly from the transaction and
// OperationLookup propagates DB errors instead of returning a summary-less receipt.
func TestR2P24CreateSummaryDirectAndOperationLookupPropagatesError(t *testing.T) {
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{})
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "R2-P2-4 topic", "R2-P2-4 answer")

	wk, err := svc.Create(context.Background(), CreateInput{
		OperationID:   "op_r2_p2_4_create",
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessReadOnly,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	if wk.CreateContextSummary == nil || wk.CreateContextSummary.SnapshotID == "" || wk.CreateContextSummary.SourceMode != contexts.ModeWorker {
		t.Fatalf("expected CreateContextSummary populated directly on Create, got %+v", wk.CreateContextSummary)
	}
	// Idempotent replay also returns CreateContextSummary directly.
	wkReplay, err := svc.Create(context.Background(), CreateInput{
		OperationID:   "op_r2_p2_4_create",
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessReadOnly,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil || wkReplay.CreateContextSummary == nil || wkReplay.CreateContextSummary.SnapshotID != wk.CreateContextSummary.SnapshotID {
		t.Fatalf("expected CreateContextSummary on idempotent replay, got %+v err=%v", wkReplay.CreateContextSummary, err)
	}

	// Corrupt snapshot meta_json to force GetCreateContextSummary error -> OperationLookup MUST return error!
	if _, err := svc.store.db.Exec(`UPDATE worker_context_snapshots SET meta_json = X'7B' WHERE worker_id = ?`, wk.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := svc.OperationLookup("workers_create", "op_r2_p2_4_create"); err == nil || ok {
		t.Fatalf("expected OperationLookup to propagate snapshot summary error, got ok=%v err=%v", ok, err)
	}
}

// TestR2P25ReconcileCandidateSIDProbeTrackedByClose verifies that a detached
// candidate-SID ReconcileTurn probe cancels immediately on Service.Close and
// Service.Close waits for the probe goroutine/handle cleanup before returning.
func TestR2P25ReconcileCandidateSIDProbeTrackedByClose(t *testing.T) {
	openEntered := make(chan struct{})
	openUnblocked := make(chan struct{})
	codexA := &fakeAdapter{
		openFn: func(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
			if spec.NativeSessionID == "cand_sid_probe" {
				close(openEntered)
				<-ctx.Done()
				time.Sleep(40 * time.Millisecond)
				close(openUnblocked)
				return ThreadHandle{}, ctx.Err()
			}
			return ThreadHandle{NativeSessionID: "cand_sid_probe"}, nil
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, codexA)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "probe topic", "probe answer")

	wk, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		AccessMode:    harnesses.AccessReadOnly,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tRow := Turn{
		ID: "turn_probe_close", WorkerID: wk.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		State: TurnReconcile, ClientCorrelationID: "corr_probe", StartedAt: now, UpdatedAt: now,
	}
	wk.State = WorkerReconcile
	wk.ActiveTurnID = tRow.ID
	if err := svc.store.SaveTurnAndWorker(tRow, &wk); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.db.Exec(`UPDATE worker_context_snapshots SET status=?, attempt_turn_id=?, attempt_epoch=1, attempt_native_session_id=? WHERE worker_id=?`,
		SnapshotDeliveryUncertain, tRow.ID, "cand_sid_probe", wk.ID); err != nil {
		t.Fatal(err)
	}

	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		_, _ = svc.ReconcileTurn(context.Background(), tRow.ID)
	}()
	<-openEntered

	closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := svc.Close(closeCtx); err != nil {
		t.Fatalf("Service.Close failed: %v", err)
	}
	// openUnblocked MUST already be closed by the time Service.Close returned!
	select {
	case <-openUnblocked:
	default:
		t.Fatal("Service.Close returned before candidate-SID reconcile probe cancelled and exited")
	}
	<-probeDone
}

// TestR2P26CodexRequestWithGuardExpiredDeadlineDoesNotWait30s verifies that if
// ctx deadline expires during a slow/blocking write, requestWithGuard returns
// context.DeadlineExceeded promptly instead of starting a fresh 30s timer.
func TestR2P26CodexRequestWithGuardExpiredDeadlineDoesNotWait30s(t *testing.T) {
	p := newPipeFakeProc()
	defer p.finish()
	// Drain stdin so write succeeds without blocking.
	go func() {
		sc := bufio.NewScanner(p.inR)
		for sc.Scan() {
		}
	}()
	cs := &codexSession{
		proc:    p,
		pending: map[int64]chan rpcReply{},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := cs.requestWithGuard(ctx, "turn/start", map[string]any{"x": 1}, 0, func() error {
		// Sleep past ctx.Deadline() right before write!
		time.Sleep(80 * time.Millisecond)
		return nil
	}, true)
	elapsed := time.Since(started)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("requestWithGuard reset to 30s timer after deadline elapsed: took %v", elapsed)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
