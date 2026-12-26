package localcommands

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/operations"
)

type stubOpJournal struct {
	receipts    map[string]operations.Receipt
	finishErr   error
	finishCalls int
}

func newStubOpJournal(receipts ...operations.Receipt) *stubOpJournal {
	j := &stubOpJournal{receipts: map[string]operations.Receipt{}}
	for _, r := range receipts {
		j.receipts[r.Key()] = r
	}
	return j
}

func (j *stubOpJournal) Begin(operations.Identity, time.Time) (operations.Receipt, bool, error) {
	return operations.Receipt{}, false, errors.New("unused")
}

func (j *stubOpJournal) Lookup(actor, node, id string) (operations.Receipt, error) {
	key := (operations.Identity{Actor: actor, Node: node, ID: id}).Key()
	r, ok := j.receipts[key]
	if !ok {
		return operations.Receipt{}, operations.ErrMissing
	}
	return r, nil
}

func (j *stubOpJournal) Finish(r operations.Receipt, _ time.Time) error {
	j.finishCalls++
	if j.finishErr != nil {
		return j.finishErr
	}
	j.receipts[r.Key()] = r
	return nil
}

func (j *stubOpJournal) Pending() ([]operations.Receipt, error) { return nil, nil }

func TestRegistryCompletePublicationSemantics(t *testing.T) {
	now := time.Now()
	id := operations.Identity{
		Actor: "cli", Node: "node-1", ID: operations.NewID(now),
		Name: "commands_save", Digest: "digest-1",
	}

	home := t.TempDir()
	r := Open(home)
	c := testCommand(t, "pub_cmd")

	// Simulate an interrupted publication where catalog.json was saved before Finish succeeded.
	failing := newStubOpJournal(operations.Receipt{Identity: id, State: "prepared"})
	failing.finishErr = errors.New("journal offline")
	if err := r.SetJournal(failing); err != nil {
		t.Fatal(err)
	}
	ref, err := r.SaveOperation(c, "", id)
	if !errors.Is(err, failing.finishErr) || ref.ID == "" || ref.Revision == "" {
		t.Fatalf("expected interrupted SaveOperation with ref, got ref=%+v err=%v", ref, err)
	}

	// Reopening without journal must preserve domain error when publication is pending.
	reopened := Open(home)
	if err := reopened.SetJournal(nil); Failure(err).Error.Code != "unavailable" || Failure(err).Error.MessageKey != "err.localcmd.config_unreadable" {
		t.Fatalf("expected unavailable/config_unreadable for nil journal, got %v", err)
	}

	// Missing receipt within retention must fail with ErrMissing.
	if err := reopened.SetJournal(newStubOpJournal()); !errors.Is(err, operations.ErrMissing) {
		t.Fatalf("expected ErrMissing for unexpired missing receipt, got %v", err)
	}

	// Identity conflict must fail with ErrConflict.
	mismatched := id
	mismatched.Digest = "other-digest"
	conflictJournal := newStubOpJournal(operations.Receipt{Identity: mismatched, State: "prepared"})
	if err := reopened.SetJournal(conflictJournal); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	if conflictJournal.finishCalls != 0 {
		t.Fatalf("expected 0 Finish calls on conflict, got %d", conflictJournal.finishCalls)
	}

	// Already-terminal receipt must not be rewritten.
	terminalResult := json.RawMessage(`{"command_id":"existing"}`)
	terminalJournal := newStubOpJournal(operations.Receipt{
		Identity: id, State: "completed", Accepted: true, Result: terminalResult,
	})
	if err := reopened.SetJournal(terminalJournal); err != nil {
		t.Fatalf("unexpected error for terminal receipt: %v", err)
	}
	if terminalJournal.finishCalls != 0 || string(terminalJournal.receipts[id.Key()].Result) != string(terminalResult) {
		t.Fatalf("terminal receipt was rewritten: calls=%d result=%s", terminalJournal.finishCalls, terminalJournal.receipts[id.Key()].Result)
	}

	// Non-terminal receipt completes once and preserves CommandReference result.
	recoveryJournal := newStubOpJournal(operations.Receipt{Identity: id, State: "unknown"})
	if err := reopened.SetJournal(recoveryJournal); err != nil {
		t.Fatalf("recovery SetJournal failed: %v", err)
	}
	if recoveryJournal.finishCalls != 1 {
		t.Fatalf("expected 1 Finish call, got %d", recoveryJournal.finishCalls)
	}
	var gotRef CommandReference
	if err := json.Unmarshal(recoveryJournal.receipts[id.Key()].Result, &gotRef); err != nil {
		t.Fatalf("unmarshal CommandReference: %v", err)
	}
	if gotRef != ref || recoveryJournal.receipts[id.Key()].State != "completed" || !recoveryJournal.receipts[id.Key()].Accepted {
		t.Fatalf("unexpected recovered receipt: %+v ref=%+v want=%+v", recoveryJournal.receipts[id.Key()], gotRef, ref)
	}
	// Second SetJournal must observe terminal state and skip Finish.
	if err := reopened.SetJournal(recoveryJournal); err != nil {
		t.Fatalf("second SetJournal failed: %v", err)
	}
	if recoveryJournal.finishCalls != 1 {
		t.Fatalf("expected no duplicate Finish call, got %d", recoveryJournal.finishCalls)
	}

	// Expired missing receipt is ignored.
	expiredID := operations.Identity{
		Actor: "cli", Node: "node-1", ID: operations.NewID(now.Add(-operations.Retention - time.Hour)),
		Name: "commands_save", Digest: "expired-digest",
	}
	expiredHome := t.TempDir()
	expiredReg := Open(expiredHome)
	expiredJournal := newStubOpJournal(operations.Receipt{Identity: expiredID, State: "prepared"})
	expiredJournal.finishErr = errors.New("interrupted")
	if err := expiredReg.SetJournal(expiredJournal); err != nil {
		t.Fatal(err)
	}
	if _, err := expiredReg.SaveOperation(testCommand(t, "expired_cmd"), "", expiredID); !errors.Is(err, expiredJournal.finishErr) {
		t.Fatalf("expected interrupted SaveOperation, got %v", err)
	}
	expiredReopened := Open(expiredHome)
	emptyJournal := newStubOpJournal()
	if err := expiredReopened.SetJournal(emptyJournal); err != nil {
		t.Fatalf("expected expired missing receipt to be ignored, got %v", err)
	}
	if emptyJournal.finishCalls != 0 {
		t.Fatalf("expected 0 Finish calls for expired receipt, got %d", emptyJournal.finishCalls)
	}
}

func TestRunManagerReconcilePublicationsSemantics(t *testing.T) {
	now := time.Now()
	_, m, b, _, cmd := managedFixture(t)

	id := operations.Identity{
		Actor: "cli", Node: "node-1", ID: operations.NewID(now),
		Name: "commands_run", Digest: "run-digest-1",
	}
	// Simulate an interrupted StartOperation where the run was published before Finish succeeded.
	failing := newStubOpJournal(operations.Receipt{Identity: id, State: "prepared"})
	failing.finishErr = errors.New("journal offline")
	if err := m.ReconcilePublications(failing); err != nil {
		t.Fatal(err)
	}
	rec, err := m.StartOperation(cmd, &id)
	if !errors.Is(err, failing.finishErr) || rec == nil || rec.ID == "" {
		t.Fatalf("expected interrupted StartOperation with run record, got rec=%+v err=%v", rec, err)
	}
	exec := <-b.created
	defer exec.complete()

	// Nil journal returns ErrMissing when an operation marker is present.
	if err := m.ReconcilePublications(nil); !errors.Is(err, operations.ErrMissing) {
		t.Fatalf("expected ErrMissing for nil journal, got %v", err)
	}

	// Missing receipt within retention fails with ErrMissing.
	if err := m.ReconcilePublications(newStubOpJournal()); !errors.Is(err, operations.ErrMissing) {
		t.Fatalf("expected ErrMissing for unexpired missing run receipt, got %v", err)
	}

	// Identity conflict fails with ErrConflict without calling Finish.
	conflictID := id
	conflictID.Digest = "other-run-digest"
	conflictJournal := newStubOpJournal(operations.Receipt{Identity: conflictID, State: "prepared"})
	if err := m.ReconcilePublications(conflictJournal); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	if conflictJournal.finishCalls != 0 {
		t.Fatalf("expected 0 Finish calls on conflict, got %d", conflictJournal.finishCalls)
	}

	// Already-terminal receipt is not rewritten.
	terminalResult := json.RawMessage(`{"command_id":"kept","run_id":"kept"}`)
	terminalJournal := newStubOpJournal(operations.Receipt{
		Identity: id, State: "rejected", Accepted: false, Result: terminalResult,
	})
	if err := m.ReconcilePublications(terminalJournal); err != nil {
		t.Fatalf("unexpected error on terminal run receipt: %v", err)
	}
	if terminalJournal.finishCalls != 0 || string(terminalJournal.receipts[id.Key()].Result) != string(terminalResult) {
		t.Fatalf("terminal run receipt was modified: calls=%d result=%s", terminalJournal.finishCalls, terminalJournal.receipts[id.Key()].Result)
	}

	// Non-terminal receipt completes once and preserves RunReference{CommandID, RunID}.
	recoveryJournal := newStubOpJournal(operations.Receipt{Identity: id, State: "prepared"})
	if err := m.ReconcilePublications(recoveryJournal); err != nil {
		t.Fatalf("ReconcilePublications recovery failed: %v", err)
	}
	if recoveryJournal.finishCalls != 1 {
		t.Fatalf("expected 1 Finish call, got %d", recoveryJournal.finishCalls)
	}
	saved := recoveryJournal.receipts[id.Key()]
	if saved.State != "completed" || !saved.Accepted {
		t.Fatalf("expected completed+accepted receipt, got %+v", saved)
	}
	var gotRef RunReference
	if err := json.Unmarshal(saved.Result, &gotRef); err != nil {
		t.Fatalf("unmarshal RunReference: %v", err)
	}
	wantRef := RunReference{CommandID: cmd.ID, RunID: rec.ID}
	if gotRef != wantRef {
		t.Fatalf("RunReference mismatch: got %+v, want %+v", gotRef, wantRef)
	}

	// Re-reconciling must not call Finish again.
	if err := m.ReconcilePublications(recoveryJournal); err != nil {
		t.Fatalf("second ReconcilePublications failed: %v", err)
	}
	if recoveryJournal.finishCalls != 1 {
		t.Fatalf("expected no duplicate Finish call, got %d", recoveryJournal.finishCalls)
	}

	// Expired missing receipt on a run is ignored.
	expiredID := operations.Identity{
		Actor: "cli", Node: "node-1", ID: operations.NewID(now.Add(-operations.Retention - time.Hour)),
		Name: "commands_run", Digest: "expired-run",
	}
	m.mu.Lock()
	m.runs[rec.ID].record.Operation = &expiredID
	m.mu.Unlock()
	emptyJournal := newStubOpJournal()
	if err := m.ReconcilePublications(emptyJournal); err != nil {
		t.Fatalf("expected expired missing run receipt to be ignored, got %v", err)
	}
	if emptyJournal.finishCalls != 0 {
		t.Fatalf("expected 0 Finish calls for expired run receipt, got %d", emptyJournal.finishCalls)
	}
}
