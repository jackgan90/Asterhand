package workers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestTurnAdmissionCancelledBeforeCommitAndReplay(t *testing.T) {
	fa := &fakeAdapter{}
	s, hs, ws := setupTestService(t, fa)
	allowWrite := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: fa.HarnessID(), AllowWorkspaceWrite: &allowWrite,
	}); err != nil {
		t.Fatal(err)
	}
	w, err := s.Create(t.Context(), CreateInput{
		HarnessID: fa.HarnessID(), WorkspaceRoot: ws.RootPath, Alias: "admission",
		AccessMode: harnesses.AccessWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := SendInput{WorkerID: w.ID, OperationID: "op_admission", Prompt: "report status"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Send(ctx, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled send: %v", err)
	}
	if _, err := s.store.TurnByOperationID(req.OperationID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancelled send left a turn: %v", err)
	}
	s.mu.Lock()
	owners := len(s.activeTurns) + len(s.workerTurn) + len(s.writeLocks)
	s.mu.Unlock()
	if owners != 0 {
		t.Fatalf("cancelled send left %d ownership records", owners)
	}

	first, err := s.Send(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if first.TurnSeq != 1 || first.WriteLockRoot != w.WorkspaceRoot {
		t.Fatalf("retry: sequence=%d, lock=%q", first.TurnSeq, first.WriteLockRoot)
	}
	done, _, _, err := s.Wait(t.Context(), first.ID, w.WorkspaceID, 5*time.Second)
	if err != nil || done.State != TurnCompleted {
		t.Fatalf("retry: state=%q, err=%v", done.State, err)
	}
	replay, err := s.Send(t.Context(), req)
	if err != nil || replay.ID != first.ID || replay.State != TurnCompleted {
		t.Fatalf("replay: id=%q, state=%q, err=%v", replay.ID, replay.State, err)
	}
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if fa.startCalls != 1 {
		t.Fatalf("adapter started %d times, want 1", fa.startCalls)
	}
}

func TestTurnStopWallClockPrecedesSimultaneousStall(t *testing.T) {
	done := make(chan TurnOutcome, 1)
	fa := &fakeAdapter{
		startFn: func(context.Context, ThreadHandle, TurnStartSpec, func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			return "native-timeout", done, nil
		},
		interruptFn: func(context.Context, ThreadHandle, string) error {
			done <- TurnOutcome{State: TurnCancelled}
			return nil
		},
	}
	s, _, ws := setupTestService(t, fa)
	s.SetBudgets(Budgets{WallClockTimeout: 100 * time.Millisecond, StallTimeout: 100 * time.Millisecond})
	w, err := s.Create(t.Context(), CreateInput{HarnessID: fa.HarnessID(), WorkspaceRoot: ws.RootPath, Alias: "timeout"})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Send(t.Context(), SendInput{WorkerID: w.ID, OperationID: "op_timeout", Prompt: "wait"})
	if err != nil {
		t.Fatal(err)
	}
	result, _, _, err := s.Wait(t.Context(), turn.ID, ws.ID, 5*time.Second)
	if err != nil || result.State != TurnInterrupted || result.ErrorCode != "wall_clock_timeout" {
		t.Fatalf("state=%s, code=%s, err=%v", result.State, result.ErrorCode, err)
	}
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if len(fa.interruptedIDs) != 1 || len(fa.killedKeys) != 0 {
		t.Fatalf("interrupts=%v, kills=%v", fa.interruptedIDs, fa.killedKeys)
	}
}
