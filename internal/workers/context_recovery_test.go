package workers

import (
	"fmt"
	"slices"
	"testing"

	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestContextReceiptAfterStartupRecovery(t *testing.T) {
	s, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{})
	src := seedSourceWorkerTurn(t, s, ws.RootPath, "initial objective", "decision")
	req := CreateInput{
		OperationID: "op_context_recovery", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	}
	w, err := s.Create(t.Context(), req)
	if err != nil || w.ContextSnapshot == nil || w.ContextSnapshot.Status != SnapshotPending {
		t.Fatalf("create: snapshot=%+v, err=%v", w.ContextSnapshot, err)
	}
	now := s.now().UTC()
	snapshotID := w.ContextSnapshot.SnapshotID
	turn := Turn{
		ID: "turn_context_recovery", WorkerID: w.ID, WorkspaceID: w.WorkspaceID, TurnSeq: 1,
		HarnessID: w.HarnessID, State: TurnPrepared, SessionEpoch: w.SessionEpoch, StartedAt: now, UpdatedAt: now,
	}
	w.State, w.ActiveTurnID, w.LastTurnSeq = WorkerRunning, turn.ID, turn.TurnSeq
	if _, _, err := s.store.SaveNewTurnWithSnapshotCheck(turn, &w, "continue", now); err != nil {
		t.Fatal(err)
	}
	pending, _, err := s.store.CommitSnapshotDispatched(w.ID, snapshotID, turn.ID, w.SessionEpoch, "candidate", ThreadHandle{}, now)
	if err != nil || pending.NativeSessionID != "" {
		t.Fatalf("before confirmation: session=%q, err=%v", pending.NativeSessionID, err)
	}
	if err := s.store.RecoverStartupDispatchedSnapshots(now); err != nil {
		t.Fatal(err)
	}
	// A receipt from another session epoch must not confirm this attempt.
	s.handleLateStartResultWithContext(turn.ID, w.ID, w.HarnessID, w.SessionEpoch+1, true, turnStartResult{nativeID: "other"})
	snap, err := s.store.GetContextSnapshot(w.ID)
	if err != nil || snap.Status != SnapshotDeliveryUncertain || snap.BodyPurged || snap.Body == "" {
		t.Fatalf("after stale receipt: status=%q purged=%t err=%v", snap.Status, snap.BodyPurged, err)
	}
	for _, id := range []string{"accepted", "duplicate"} {
		s.handleLateStartResultWithContext(turn.ID, w.ID, w.HarnessID, w.SessionEpoch, true, turnStartResult{nativeID: id})
	}
	got, err := s.store.GetTurn(turn.ID)
	if err != nil || got.NativeTurnID != "accepted" || got.State != TurnPrepared {
		t.Fatalf("receipt changed turn: native=%q state=%q err=%v", got.NativeTurnID, got.State, err)
	}
	replay, err := s.Create(t.Context(), req)
	if err != nil || replay.ID != w.ID || replay.NativeSessionID != "candidate" || replay.ContextSnapshot == nil ||
		replay.ContextSnapshot.SnapshotID != snapshotID || replay.ContextSnapshot.Status != SnapshotDelivered {
		t.Fatalf("create replay: id=%q session=%q snapshot=%+v err=%v", replay.ID, replay.NativeSessionID, replay.ContextSnapshot, err)
	}
}

func TestContextReaderLimitAndAnchor(t *testing.T) {
	s, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{})
	w := seedSourceWorkerTurn(t, s, ws.RootPath, "anchor", "first answer")
	now := s.now().UTC()
	for seq := 2; seq <= 5; seq++ {
		prompt := fmt.Sprintf("prompt-%d", seq)
		turn := Turn{
			ID: fmt.Sprintf("turn_reader_%d", seq), WorkerID: w.ID, WorkspaceID: ws.ID, TurnSeq: seq,
			State: TurnCompleted, PromptBytes: len(prompt), HasSecretInput: seq == 5,
			StartedAt: now, UpdatedAt: now, FinishedAt: &now,
		}
		if _, err := s.store.SaveNewTurn(turn, &w, prompt, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range [][]string{{"prompt-4"}, {"anchor", "prompt-4"}, {"anchor", "prompt-3", "prompt-4"}} {
		result, err := s.store.ReadCompletedTurnsForContext(t.Context(), w.ID, len(want))
		if err != nil {
			t.Fatal(err)
		}
		var prompts []string
		for _, row := range result.Rows {
			prompts = append(prompts, row.PromptText)
		}
		if !result.HasSecretSkipped || result.OmittedTurns != 4-len(want) || !slices.Equal(prompts, want) {
			t.Fatalf("limit=%d: got %q, skipped=%t omitted=%d, want %q", len(want), prompts, result.HasSecretSkipped, result.OmittedTurns, want)
		}
	}
}
