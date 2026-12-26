package operations

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type stubJournal struct {
	receipts    map[string]Receipt
	lookupErr   error
	finishErr   error
	finishCalls int
	lastNow     time.Time
}

func newStubJournal(receipts ...Receipt) *stubJournal {
	j := &stubJournal{receipts: map[string]Receipt{}}
	for _, r := range receipts {
		j.receipts[r.Key()] = r
	}
	return j
}

func (j *stubJournal) Begin(Identity, time.Time) (Receipt, bool, error) {
	return Receipt{}, false, errors.New("unused")
}

func (j *stubJournal) Lookup(actor, node, id string) (Receipt, error) {
	if j.lookupErr != nil {
		return Receipt{}, j.lookupErr
	}
	key := (Identity{Actor: actor, Node: node, ID: id}).Key()
	r, ok := j.receipts[key]
	if !ok {
		return Receipt{}, ErrMissing
	}
	return r, nil
}

func (j *stubJournal) Finish(r Receipt, now time.Time) error {
	j.finishCalls++
	j.lastNow = now
	if j.finishErr != nil {
		return j.finishErr
	}
	j.receipts[r.Key()] = r
	return nil
}

func (j *stubJournal) Pending() ([]Receipt, error) { return nil, nil }

func TestCompletePublicationRecoverySemantics(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	result := json.RawMessage(`{"revision":"rev_1"}`)

	t.Run("nil journal returns ErrMissing", func(t *testing.T) {
		id := Identity{Actor: "cli", Node: "node-a", ID: NewID(now), Name: "config_save", Digest: "d1"}
		if err := CompletePublication(nil, id, result, now); !errors.Is(err, ErrMissing) {
			t.Fatalf("got %v, want ErrMissing", err)
		}
	})

	t.Run("missing receipt within retention fails", func(t *testing.T) {
		// Exact Retention boundary is still within retention.
		id := Identity{Actor: "cli", Node: "node-a", ID: NewID(now.Add(-Retention)), Name: "config_save", Digest: "d1"}
		j := newStubJournal()
		if err := CompletePublication(j, id, result, now); !errors.Is(err, ErrMissing) {
			t.Fatalf("got %v, want ErrMissing", err)
		}
		if j.finishCalls != 0 {
			t.Fatalf("expected 0 Finish calls, got %d", j.finishCalls)
		}
	})

	t.Run("missing receipt with invalid ID fails", func(t *testing.T) {
		id := Identity{Actor: "cli", Node: "node-a", ID: "not-a-valid-id", Name: "config_save", Digest: "d1"}
		j := newStubJournal()
		if err := CompletePublication(j, id, result, now); !errors.Is(err, ErrMissing) {
			t.Fatalf("got %v, want ErrMissing", err)
		}
		if j.finishCalls != 0 {
			t.Fatalf("expected 0 Finish calls, got %d", j.finishCalls)
		}
	})

	t.Run("expired missing receipt is ignored", func(t *testing.T) {
		id := Identity{Actor: "cli", Node: "node-a", ID: NewID(now.Add(-Retention - time.Second)), Name: "config_save", Digest: "d1"}
		j := newStubJournal()
		if err := CompletePublication(j, id, result, now); err != nil {
			t.Fatalf("expected nil for expired missing receipt, got %v", err)
		}
		if j.finishCalls != 0 {
			t.Fatalf("expected 0 Finish calls, got %d", j.finishCalls)
		}
	})

	t.Run("non-missing lookup error is propagated", func(t *testing.T) {
		id := Identity{Actor: "cli", Node: "node-a", ID: NewID(now.Add(-Retention - time.Hour)), Name: "config_save", Digest: "d1"}
		j := newStubJournal()
		j.lookupErr = errors.New("db locked")
		if err := CompletePublication(j, id, result, now); !errors.Is(err, j.lookupErr) {
			t.Fatalf("got %v, want %v", err, j.lookupErr)
		}
		if j.finishCalls != 0 {
			t.Fatalf("expected 0 Finish calls, got %d", j.finishCalls)
		}
	})

	t.Run("identity conflict is rejected", func(t *testing.T) {
		id := Identity{Actor: "cli", Node: "node-a", ID: NewID(now), Name: "config_save", Digest: "digest_a"}
		stored := id
		stored.Digest = "digest_b"
		j := newStubJournal(Receipt{Identity: stored, State: "prepared"})
		if err := CompletePublication(j, id, result, now); !errors.Is(err, ErrConflict) {
			t.Fatalf("got %v, want ErrConflict", err)
		}
		if j.finishCalls != 0 {
			t.Fatalf("expected 0 Finish calls, got %d", j.finishCalls)
		}
	})

	t.Run("terminal receipts are not rewritten", func(t *testing.T) {
		for _, state := range []string{"completed", "rejected"} {
			id := Identity{Actor: "cli", Node: "node-a", ID: NewID(now), Name: "config_save", Digest: "d1"}
			existingResult := json.RawMessage(`{"existing":true}`)
			j := newStubJournal(Receipt{Identity: id, State: state, Accepted: state == "completed", Result: existingResult})
			if err := CompletePublication(j, id, result, now); err != nil {
				t.Fatalf("state=%s: unexpected error %v", state, err)
			}
			if j.finishCalls != 0 {
				t.Fatalf("state=%s: expected 0 Finish calls, got %d", state, j.finishCalls)
			}
			got := j.receipts[id.Key()]
			if got.State != state || string(got.Result) != string(existingResult) {
				t.Fatalf("state=%s: receipt was mutated: %+v", state, got)
			}
		}
	})

	t.Run("non-terminal receipt completes once", func(t *testing.T) {
		id := Identity{Actor: "cli", Node: "node-a", ID: NewID(now), Name: "config_save", Digest: "d1"}
		j := newStubJournal(Receipt{Identity: id, State: "unknown", Accepted: false})
		if err := CompletePublication(j, id, result, now); err != nil {
			t.Fatalf("first CompletePublication failed: %v", err)
		}
		if j.finishCalls != 1 || !j.lastNow.Equal(now) {
			t.Fatalf("expected 1 Finish call at %v, got calls=%d now=%v", now, j.finishCalls, j.lastNow)
		}
		got := j.receipts[id.Key()]
		if got.State != "completed" || !got.Accepted || string(got.Result) != string(result) {
			t.Fatalf("unexpected completed receipt: %+v", got)
		}
		// Calling again must observe terminal state and skip Finish.
		if err := CompletePublication(j, id, json.RawMessage(`{"other":true}`), now.Add(time.Minute)); err != nil {
			t.Fatalf("second CompletePublication failed: %v", err)
		}
		if j.finishCalls != 1 {
			t.Fatalf("expected second call to skip Finish, got %d calls", j.finishCalls)
		}
		if string(j.receipts[id.Key()].Result) != string(result) {
			t.Fatalf("second call overwrote result: %s", j.receipts[id.Key()].Result)
		}
	})
}
