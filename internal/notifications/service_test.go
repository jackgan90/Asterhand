package notifications

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/notifications/wire"
)

type stubPresenter struct {
	snaps  chan Snapshot
	events chan Event
}

func (p *stubPresenter) Apply(_ context.Context, snap Snapshot) error {
	p.snaps <- snap
	return nil
}

func (p *stubPresenter) Events() <-chan Event { return p.events }
func (p *stubPresenter) Close() error         { return nil }

func TestWorkerActionCallbackRunsAfterMutexUnlock(t *testing.T) {
	presenter := &stubPresenter{
		snaps:  make(chan Snapshot, 8),
		events: make(chan Event, 4),
	}
	svc := New(presenter, nil)
	defer func() { _ = svc.Close() }()

	done := make(chan WorkerActionEvent, 1)
	svc.SetWorkerActionHandler(func(act WorkerActionEvent) {
		// Re-entering methods that lock s.mu verifies the handler is invoked
		// strictly after s.mu is unlocked in Service.run().
		_ = svc.Status()
		svc.SetWorkerInteractions(nil)
		done <- act
	})

	svc.SetWorkerInteractions([]WorkerInteraction{{
		RequestID: "req-1",
		Kind:      "approval",
		WorkerID:  "worker-1",
		HarnessID: "codex",
		TurnID:    "turn-1",
		Summary:   "Run tests",
	}})

	select {
	case snap := <-presenter.snaps:
		if len(snap.Interactions) != 1 || snap.Interactions[0].RequestID != "req-1" {
			t.Fatalf("unexpected initial snapshot: %+v", snap)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for initial interaction snapshot")
	}

	want := WorkerActionEvent{
		RequestID: "req-1",
		Decision:  "allow",
		Text:      "approved",
		Answers:   map[string][]string{"q1": {"yes"}},
	}
	presenter.events <- Event{Kind: "worker_action", WorkerAction: &want}

	select {
	case got := <-done:
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("worker action = %+v, want %+v", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker action callback deadlocked or did not fire")
	}

	select {
	case snap := <-presenter.snaps:
		if len(snap.Interactions) != 0 {
			t.Fatalf("expected cleared interactions after re-entrant update, got %+v", snap.Interactions)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for cleared interaction snapshot")
	}
}

func TestWireSnapshotAndCardJSONCompatibility(t *testing.T) {
	// Verify type aliases are identical to wire package types.
	var _ *wire.Completion = (*Completion)(nil)
	var _ *wire.Card = (*Card)(nil)
	var _ *wire.WorkerOption = (*WorkerOption)(nil)
	var _ *wire.WorkerQuestion = (*WorkerQuestion)(nil)
	var _ *wire.WorkerInteraction = (*WorkerInteraction)(nil)
	var _ *wire.WorkerActionEvent = (*WorkerActionEvent)(nil)
	var _ *wire.Snapshot = (*Snapshot)(nil)
	var _ *wire.Event = (*Event)(nil)

	cardType := reflect.TypeOf(wire.Card{})
	for i := range cardType.NumField() {
		if !cardType.Field(i).IsExported() {
			t.Fatalf("wire.Card must not contain unexported runtime field %q", cardType.Field(i).Name)
		}
	}

	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	q := &Queue{}
	q.Event(Event{Kind: "environment", Capacity: MaxVisible, DurationMS: 3000}, now)
	q.Enqueue(Completion{
		CommandID: "cmd-1",
		RunID:     "run-1",
		Name:      "build",
		Result:    "succeeded",
		Reason:    "ok",
		Started:   now,
		Ended:     now.Add(2 * time.Second),
		Elapsed:   2.0,
	}, now)
	q.Advance(now.Add(AdmissionGap))

	snap := q.Snapshot([]WorkerInteraction{{
		RequestID:        "req-42",
		Kind:             "input",
		WorkerID:         "worker-1",
		WorkerAlias:      "builder",
		WorkspaceRoot:    "/repo",
		HarnessID:        "codex",
		TurnID:           "turn-7",
		ToolName:         "shell",
		Summary:          "Provide input",
		Command:          "go test ./...",
		Paths:            []string{"a.go"},
		Reason:           "needs confirmation",
		RiskLevel:        "medium",
		HardRedline:      true,
		OutsideWorkspace: true,
		AllowSessionOK:   true,
		EscalationNote:   "note",
		ExplicitRequired: true,
		Questions: []WorkerQuestion{{
			ID:       "q1",
			Header:   "Mode",
			Question: "Select mode",
			Multi:    true,
			IsOther:  true,
			IsSecret: true,
			Required: true,
			Options:  []WorkerOption{{Label: "Fast", Description: "Quick check"}},
		}},
	}}, "star", "en-US")

	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var decoded wire.Snapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if !reflect.DeepEqual(decoded, snap) {
		t.Fatalf("round-trip snapshot mismatch:\ngot:  %+v\nwant: %+v", decoded, snap)
	}

	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal map: %v", err)
	}
	for _, key := range []string{"revision", "cards", "interactions", "theme", "locale"} {
		if _, ok := obj[key]; !ok {
			t.Fatalf("missing snapshot JSON key %q in %s", key, raw)
		}
	}
	cards := obj["cards"].([]any)
	cardObj := cards[0].(map[string]any)
	for _, key := range []string{"command_id", "run_id", "name", "result", "reason", "started_at", "ended_at", "elapsed_seconds", "id", "phase"} {
		if _, ok := cardObj[key]; !ok {
			t.Fatalf("missing card JSON key %q in %s", key, raw)
		}
	}
	for _, forbidden := range []string{"remaining", "exited"} {
		if _, exists := cardObj[forbidden]; exists {
			t.Fatalf("unexpected runtime field %q in wire card JSON: %s", forbidden, raw)
		}
	}
}

func TestWireEventJSONCompatibility(t *testing.T) {
	ev := wire.Event{
		Kind:       "worker_action",
		ID:         7,
		Paused:     true,
		Capacity:   3,
		DurationMS: 3000,
		WorkerAction: &wire.WorkerActionEvent{
			RequestID: "req-42",
			Decision:  "submit",
			Text:      "ok",
			Answers:   map[string][]string{"q1": {"Fast"}},
		},
	}
	evRaw, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	var decodedEv wire.Event
	if err := json.Unmarshal(evRaw, &decodedEv); err != nil {
		t.Fatalf("unmarshal event: %v", err)
	}
	if !reflect.DeepEqual(decodedEv, ev) {
		t.Fatalf("round-trip event mismatch:\ngot:  %+v\nwant: %+v", decodedEv, ev)
	}
}
