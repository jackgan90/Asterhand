//go:build windows

package workspace

import (
	"context"
	"testing"
	"time"
)

func TestBatchRegistrationReplayAndInvalidSeal(t *testing.T) {
	s, scope := testTurnService(t)
	req := Register{ID: "first", Batch: "batch", Scope: scope, Tool: "read_file", InputFingerprint: "raw"}
	first, err := s.Register(req)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := s.Register(req)
	if err != nil || replay.Sequence != first.Sequence {
		t.Fatalf("replay changed sequence %d to %d, err=%v", first.Sequence, replay.Sequence, err)
	}
	req.ID, req.Order = "second", 1
	if _, err := s.Register(req); err != nil {
		t.Fatal(err)
	}
	checkBatchAccounting(t, s, 2, 2)

	item := SealItem{ID: "first", Tool: "read_file", Path: "a.txt", Fingerprint: "final"}
	err = s.SealBatch(SealBatch{Batch: req.Batch, Scope: scope, Items: []SealItem{item, item}})
	if Code(err) != "invalid_batch" {
		t.Fatalf("duplicate member: %v", err)
	}
	checkBatchAccounting(t, s, 2, 0)
	for _, id := range []string{"first", "second"} {
		op, err := s.Operation(id)
		if err != nil || op.State != "failed" || op.Phase != PhaseTerminal || op.Detail != "invalid_batch" {
			t.Fatalf("aborted member %s: %+v, err=%v", id, op, err)
		}
	}
	if err := s.ReleaseTurn(scope.Turn, true); err != nil {
		t.Fatal(err)
	}
}

func checkBatchAccounting(t *testing.T, s *Service, calls, pending int) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	if s.calls != calls || int(s.sched.nextTicket) != calls {
		t.Fatalf("calls=%d, tickets=%d, want %d", s.calls, s.sched.nextTicket, calls)
	}
	if len(s.registered) != pending || len(s.sched.entries) != pending || s.reservedActivityBytes != int64(pending)*MaxOperationBytes {
		t.Fatalf("registered=%d, queued=%d, reserved=%d, want %d pending", len(s.registered), len(s.sched.entries), s.reservedActivityBytes, pending)
	}
	if pending == 0 && len(s.sched.batches) != 0 {
		t.Fatalf("empty batches retained: %d", len(s.sched.batches))
	}
}

func TestBatchSealKeepsValidSiblingRunnable(t *testing.T) {
	s, scope := testTurnService(t, Mutation{Action: "write", Path: "seed.txt", Expected: MissingRevision, Content: "value"})
	req := Register{Batch: "batch", Scope: scope, Tool: "read_file", InputFingerprint: "raw"}
	for i, id := range []string{"bad", "good"} {
		req.ID, req.Order = id, i
		if _, err := s.Register(req); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SealBatch(SealBatch{Batch: req.Batch, Scope: scope, Items: []SealItem{
		{ID: "bad", Tool: req.Tool, Path: "seed.txt", Fingerprint: "bad-fp", NewBytes: -1},
		{ID: "good", Tool: req.Tool, Path: "seed.txt", Fingerprint: "good-fp"},
	}}); err != nil {
		t.Fatal(err)
	}
	if op, err := s.Operation("bad"); err != nil || op.State != "failed" || op.Detail != "batch_limit" {
		t.Fatalf("rejected item: %+v, err=%v", op, err)
	}
	req.ID, req.Order = "late", 2
	if _, err := s.Register(req); Code(err) != "invalid_batch" {
		t.Fatalf("late registration: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := s.Acquire(ctx, "good", "good-fp"); err != nil {
		t.Fatal(err)
	}
	if data, err := s.NativeRead("good", "seed.txt"); err != nil || string(data) != "value" {
		t.Fatalf("valid read: %q, err=%v", data, err)
	}
	if _, err := s.End("good", "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseTurn(scope.Turn, true); err != nil {
		t.Fatal(err)
	}
}
