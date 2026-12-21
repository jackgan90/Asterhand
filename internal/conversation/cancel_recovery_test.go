package conversation

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

type cancelRecoveryRuntime struct {
	*fixtureRuntime
	stops   atomic.Int32
	readErr error
}

func (r *cancelRecoveryRuntime) Observe(ctx context.Context, b Binding, run string, started time.Time) (Observation, error) {
	if r.readErr != nil {
		return Observation{}, r.readErr
	}
	return r.fixtureRuntime.Observe(ctx, b, run, started)
}

func (r *cancelRecoveryRuntime) Cancel(context.Context, Binding, string) error {
	r.stops.Add(1)
	return nil
}

// Seed the catalog as left by a previous version. There is no live worker,
// saved assistant message or pending user text to submit on restart.
func oldRunningTurn(t *testing.T) (*store.Store, turnRecord) {
	t.Helper()
	service, records := newFixtureService(t, &fixtureRuntime{})
	id := createFixture(t, service)
	item, err := service.catalog.conversation(id)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-2 * TurnTimeout)
	run := model.ID()
	record := turnRecord{
		Version: catalogVersion, Target: service.Target(), Binding: item.Binding, RuntimeRequest: run, Unsettled: true,
		Turn: Turn{ID: run, Operation: model.ID(), Conversation: id, Delivery: "accepted",
			Run: "running", Persistence: "pending", StartedAt: start, UpdatedAt: start},
	}
	if err := service.catalog.saveTurn(record); err != nil {
		t.Fatal(err)
	}
	return records, record
}

func TestStartupRecoversCancelledPendingInputWithoutReplay(t *testing.T) {
	records, old := oldRunningTurn(t)
	r := &cancelRecoveryRuntime{fixtureRuntime: &fixtureRuntime{
		observation: Observation{Accepted: true, Stopped: true, Run: "cancelled"},
	}}
	s := New(old.Target.Node, records, r)
	defer s.Close()
	if !s.RoleBusy(DefaultRole) {
		t.Fatal("fixture did not restore the active turn")
	}
	settled := make(chan string, 1)
	s.SetTurnSettledHandler(func(role string) { settled <- role })
	s.Start()
	select {
	case role := <-settled:
		if role != DefaultRole || s.RoleBusy(role) {
			t.Fatal("the restored role is still busy")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("startup did not recover without opening the conversation")
	}
	got, err := s.catalog.turn(old.Turn.Operation)
	if err != nil || got.Unsettled || got.Turn.Run != "cancelled" || got.Turn.Delivery != "accepted" ||
		got.Turn.Persistence != "unknown" || got.Turn.ID != old.Turn.ID {
		t.Fatalf("incorrect saved result: %+v, %v", got.Turn, err)
	}
	if r.stops.Load() != 0 || r.sends != 0 {
		t.Fatalf("recovery issued %d stops, %d submissions", r.stops.Load(), r.sends)
	}
	s.SetTurnSettledHandler(nil)
	s.Close()
	next := New(old.Target.Node, records, r)
	defer next.Close()
	if next.RoleBusy(DefaultRole) {
		t.Fatal("another restart reopened a cancelled turn")
	}
	r.observation = Observation{Accepted: true, Stopped: true, Run: "completed", Saved: true}
	queueCallOK(t, next, queuedRequest(old.Turn.Conversation, "follow-up"))
	awaitQueue(t, next, func(q *QueueState) bool { return q.Active == nil && len(q.Entries) == 0 })
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sends != 1 {
		t.Fatalf("follow-up submissions = %d", r.sends)
	}
}

func TestTimeoutDoesNotStopOnEveryPoll(t *testing.T) {
	records, old := oldRunningTurn(t)
	r := &cancelRecoveryRuntime{fixtureRuntime: &fixtureRuntime{observation: Observation{Accepted: true, Run: "running"}}}
	s := New(old.Target.Node, records, r)
	defer s.Close()
	for range 20 {
		if _, _, err := s.reconcile(context.Background(), old.Turn.Operation); err != nil {
			t.Fatal(err)
		}
	}
	if r.stops.Load() != 1 || !s.RoleBusy(DefaultRole) {
		t.Fatalf("timeout sent %d stops or released the turn before confirmation", r.stops.Load())
	}
	saved, err := s.catalog.turn(old.Turn.Operation)
	if err != nil || saved.TimeoutStops != 1 || saved.TimeoutStopAt.IsZero() {
		t.Fatalf("timeout attempt was not persisted: %+v, %v", saved, err)
	}
}

func TestTimeoutStopStillRunsWhenObservationFails(t *testing.T) {
	records, old := oldRunningTurn(t)
	r := &cancelRecoveryRuntime{fixtureRuntime: &fixtureRuntime{}, readErr: errors.New("history unavailable")}
	s := New(old.Target.Node, records, r)
	defer s.Close()
	for range 5 {
		turn, _, err := s.reconcile(t.Context(), "")
		if err != r.readErr || turn.Run != "running" {
			t.Fatalf("query error or active status lost: %+v %v", turn, err)
		}
	}
	if r.stops.Load() != 1 || !s.RoleBusy(DefaultRole) {
		t.Fatalf("expected one bounded stop even when reads fail, got %d", r.stops.Load())
	}
}

type failingTimeoutStore struct{ *store.Store }

func (db failingTimeoutStore) Put(kind, id string, value any) error {
	if kind == "chat-turn" {
		return errors.New("fixture write failure")
	}
	return db.Store.Put(kind, id, value)
}

func TestTimeoutStopRequiresDurableAttempt(t *testing.T) {
	records, old := oldRunningTurn(t)
	r := &cancelRecoveryRuntime{fixtureRuntime: &fixtureRuntime{observation: Observation{Accepted: true, Run: "running"}}}
	s := New(old.Target.Node, records, r)
	defer s.Close()
	s.catalog.store = failingTimeoutStore{records}
	if _, _, err := s.reconcile(t.Context(), ""); err == nil || r.stops.Load() != 0 {
		t.Fatalf("issued a stop without recording it: %d, %v", r.stops.Load(), err)
	}
	s.catalog.store = records
	if _, _, err := s.reconcile(t.Context(), ""); err != nil || r.stops.Load() != 1 {
		t.Fatalf("write retry did not issue the first stop: %d, %v", r.stops.Load(), err)
	}
}

func TestTimeoutStopSchedule(t *testing.T) {
	now := time.Now().UTC()
	record := turnRecord{Unsettled: true, Turn: Turn{StartedAt: now}}
	deadline := now.Add(TurnTimeout)
	for _, test := range []struct {
		offset time.Duration
		due    bool
	}{
		{-time.Second, false}, {0, true}, {4 * time.Second, false}, {5 * time.Second, true},
		{34 * time.Second, false}, {35 * time.Second, true}, {24 * time.Hour, false},
	} {
		if record.reserveTimeoutStop(deadline.Add(test.offset)) != test.due {
			t.Fatalf("expected stop=%v at offset %v", test.due, test.offset)
		}
	}
}

func TestTimeoutBudgetSurvivesRestartAndAllowsManualStop(t *testing.T) {
	records, old := oldRunningTurn(t)
	old.TimeoutStops = 2
	old.TimeoutStopAt = time.Now().Add(-time.Minute)
	if err := records.Put("chat-turn", old.Turn.Operation, old); err != nil {
		t.Fatal(err)
	}
	r := &cancelRecoveryRuntime{fixtureRuntime: &fixtureRuntime{observation: Observation{Accepted: true, Run: "running"}}}
	s := New(old.Target.Node, records, r)
	defer s.Close()
	if _, _, err := s.reconcile(t.Context(), ""); err != nil || r.stops.Load() != 1 {
		t.Fatalf("last automatic stop: %d, %v", r.stops.Load(), err)
	}
	s.Close()
	before := r.stops.Load() // Shutdown requests its own explicit stop.
	next := New(old.Target.Node, records, r)
	defer next.Close()
	if _, _, err := next.reconcile(t.Context(), ""); err != nil || r.stops.Load() != before {
		t.Fatalf("recovery restarted timeout stops: %d, %v", r.stops.Load(), err)
	}
	_, err := next.Call(t.Context(), Request{Action: "cancel", Target: old.Target,
		Conversation: old.Turn.Conversation, Operation: old.Turn.Operation})
	if err != nil || r.stops.Load() != before+1 || !next.RoleBusy(DefaultRole) {
		t.Fatalf("manual stop: %d, %v", r.stops.Load(), err)
	}
	r.observation = Observation{Accepted: true, Run: "cancelled", Stopped: true}
	if _, _, err := next.reconcile(t.Context(), ""); err != nil || next.RoleBusy(DefaultRole) {
		t.Fatalf("did not settle after confirmation: %v", err)
	}
}
