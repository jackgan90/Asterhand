//go:build windows

package workspace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/platformbridge"
	"github.com/jackgan90/Asterhand/internal/workspace/transport"
)

type testPlatformBridge struct {
	calls atomic.Int32
	fn    func(context.Context, PlatformRequest) (PlatformResult, error)
}

func (b *testPlatformBridge) Capabilities() PlatformCapabilities {
	return PlatformCapabilities{Commands: true, Workers: true, Nodes: true}
}
func (b *testPlatformBridge) Call(ctx context.Context, r PlatformRequest) (PlatformResult, error) {
	b.calls.Add(1)
	if b.fn != nil {
		return b.fn(ctx, r)
	}
	return PlatformResult{Value: map[string]any{"run_id": "run-fixture"}, Outcome: PlatformCommitted}, nil
}

func registerPlatformFixture(t *testing.T, s *Service, scope Scope, id, tool, args string) bridgeRequest {
	t.Helper()
	_, action, digest, _, err := platformbridge.NormalizeArgs(tool, []byte(args))
	if err != nil {
		t.Fatal(err)
	}
	r := bridgeRequest{ID: id, Tool: tool, Run: scope.Turn, Conversation: scope.Conversation, PlatformAction: action, PlatformDigest: digest, PlatformArgs: []byte(args)}
	batch := "batch-" + id
	if _, err := s.Register(Register{ID: id, Batch: batch, Scope: scope, Tool: tool, InputFingerprint: digest}); err != nil {
		t.Fatal(err)
	}
	if err := s.SealBatch(SealBatch{Batch: batch, Scope: scope, Items: []SealItem{{ID: id, Tool: tool, Fingerprint: digest, PlatformAction: action, PlatformDigest: digest}}}); err != nil {
		t.Fatal(err)
	}
	return r
}

func acquirePlatformFixture(t *testing.T, s *Service, r bridgeRequest) {
	t.Helper()
	if _, err := s.Acquire(context.Background(), r.ID, r.PlatformDigest); err != nil {
		t.Fatal(err)
	}
}

func TestPlatformWorkerWriteConflictHint(t *testing.T) {
	s, scope := testTurnService(t)
	s.ConfigurePlatformBridge(&testPlatformBridge{fn: func(context.Context, PlatformRequest) (PlatformResult, error) {
		return PlatformResult{Outcome: PlatformFailed}, &Error{Code: "worktree_busy", Hint: "dev_node_C"}
	}})
	req := registerPlatformFixture(t, s, scope, "busy-worker-fixture", "coding_worker_send", `{"worker_id":"worker","prompt":"test"}`)
	acquirePlatformFixture(t, s, req)
	_, err := s.callPlatform(context.Background(), req)
	var busy *Error
	if !errors.As(err, &busy) || busy.Code != "worktree_busy" || busy.Hint != "dev_node_C" {
		t.Fatalf("missing worktree owner: %#v", err)
	}
	op, err := s.End(req.ID, "failed", "worktree_busy")
	if err != nil || op.State != "failed" {
		t.Fatalf("expected a rejected send: %+v %v", op, err)
	}
}

func TestPlatformSealingAndCommittedEnd(t *testing.T) {
	s, scope := testTurnService(t)
	b := &testPlatformBridge{}
	s.ConfigurePlatformBridge(b)
	if _, err := s.BeginContext(context.Background(), Begin{Tool: "local_command_run"}); Code(err) != "invalid_call" {
		t.Fatal(err)
	}
	id := "sealed-command-0001"
	req := registerPlatformFixture(t, s, scope, id, "local_command_run", `{"command_id":"command"}`)
	if _, err := s.callPlatform(context.Background(), req); Code(err) != "invalid_call" {
		t.Fatal(err)
	}
	acquirePlatformFixture(t, s, req)
	bad := req
	bad.PlatformArgs = []byte(`{"command_id":"wrong"}`)
	if _, err := s.callPlatform(context.Background(), bad); Code(err) != "fingerprint_mismatch" {
		t.Fatal(err)
	}
	bad = req
	bad.PlatformAction = "stop"
	if _, err := s.callPlatform(context.Background(), bad); Code(err) != "fingerprint_mismatch" {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.callPlatform(cancelled, req); Code(err) != "cancelled" {
		t.Fatal(err)
	}
	if b.calls.Load() != 0 {
		t.Fatal("rejected call reached the bridge")
	}
	if _, err := s.callPlatform(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := s.callPlatform(context.Background(), req); Code(err) != "duplicate_execution" {
		t.Fatal(err)
	}
	if err := s.CancelCall(id, "cancelled"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		op, err := s.End(id, "cancelled", "cancelled")
		if err != nil || op.State != "completed" || b.calls.Load() != 1 {
			t.Fatalf("%+v %v", op, err)
		}
	}
}

func TestPlatformResponseLimitPreservesOnlyCommittedSideEffects(t *testing.T) {
	s, scope := testTurnService(t)
	s.ConfigurePlatformBridge(&testPlatformBridge{fn: func(context.Context, PlatformRequest) (PlatformResult, error) {
		return PlatformResult{Outcome: PlatformCommitted, Value: strings.Repeat("x", PlatformResultBytes)}, nil
	}})
	for _, tc := range []struct{ tool, args, state, detail string }{
		{"nodes_list", `{}`, "failed", "response_limit"},
		{"local_command_run", `{"command_id":"command"}`, "completed", ""},
	} {
		req := registerPlatformFixture(t, s, scope, "oversize-"+tc.tool, tc.tool, tc.args)
		acquirePlatformFixture(t, s, req)
		if _, err := s.callPlatform(context.Background(), req); Code(err) != "response_limit" {
			t.Fatal(err)
		}
		op, err := s.End(req.ID, "failed", "response_limit")
		if err != nil || op.State != tc.state || op.Detail != tc.detail {
			t.Fatalf("%+v, %v", op, err)
		}
	}
}

func TestPlatformShutdownAdmissionStaysClosedAcrossTurns(t *testing.T) {
	s, scope := testTurnService(t)
	s.BeginPlatformShutdown()
	if err := s.ReleaseTurn(scope.Turn, true); err != nil {
		t.Fatal(err)
	}
	scope.Turn = "new-turn"
	if err := s.AcquireTurnScope(scope); err != nil {
		t.Fatal(err)
	}
	_, err := s.Register(Register{ID: "platform", Batch: "batch", Scope: scope, Tool: "nodes_list", InputFingerprint: "fixture"})
	if Code(err) != "cancelled" {
		t.Fatalf("new turn reopened platform admission: %v", err)
	}
}

func TestPlatformDrainTracksCancelledPreparation(t *testing.T) {
	s, scope := testTurnService(t)
	req := registerPlatformFixture(t, s, scope, "preparing-platform", "nodes_list", `{}`)
	entered, release := make(chan struct{}), make(chan struct{})
	s.SetEndHook(func(id, stage string) {
		if id == req.ID && stage == "platform_before_publish" {
			close(entered)
			<-release
		}
	})
	finished := make(chan error, 1)
	go func() { _, err := s.Acquire(context.Background(), req.ID, req.PlatformDigest); finished <- err }()
	<-entered
	if err := s.CancelCall(req.ID, "cancelled"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := s.DrainPlatform(ctx); !errors.Is(err, context.DeadlineExceeded) {
		close(release)
		t.Fatal(err)
	}
	close(release)
	if err := <-finished; Code(err) != "cancelled" {
		t.Fatal(err)
	}
	if err := s.DrainPlatform(context.Background()); err != nil {
		t.Fatal(err)
	}
	op, err := s.Operation(req.ID)
	if err != nil || op.State != "cancelled" || s.sched.platformCalls != 0 || s.platformPreparing != 0 {
		t.Fatalf("%+v %v", op, err)
	}
}

func TestPlatformDrainWaitsForDomainAndKeepsCommit(t *testing.T) {
	s, scope := testTurnService(t)
	entered, observedCancel, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s.ConfigurePlatformBridge(&testPlatformBridge{fn: func(ctx context.Context, r PlatformRequest) (PlatformResult, error) {
		close(entered)
		<-ctx.Done()
		close(observedCancel)
		<-release
		return PlatformResult{Outcome: PlatformCommitted, Value: map[string]string{"run_id": "late"}}, nil
	}})
	req := registerPlatformFixture(t, s, scope, "blocked-platform", "local_command_run", `{"command_id":"cmd"}`)
	acquirePlatformFixture(t, s, req)
	done := make(chan error, 1)
	go func() { _, err := s.callPlatform(context.Background(), req); done <- err }()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := s.DrainPlatform(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		close(release)
		t.Fatal(err)
	}
	<-observedCancel
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := s.RuntimeStopped(); err != nil {
		t.Fatal(err)
	}
	op, err := s.Operation(req.ID)
	if err != nil || op.State != "completed" || s.blocked {
		t.Fatalf("%+v %v", op, err)
	}
}

func TestPlatformLimitAndBridgePoolIsolation(t *testing.T) {
	s, scope := testTurnService(t)
	var admitted []bridgeRequest
	for i := range MaxPlatformCalls {
		r := registerPlatformFixture(t, s, scope, fmt.Sprintf("platform-%d", i), "nodes_list", `{}`)
		acquirePlatformFixture(t, s, r)
		admitted = append(admitted, r)
	}
	r := registerPlatformFixture(t, s, scope, "platform-queue", "nodes_list", `{}`)
	s.sched.mu.Lock()
	ok, reason := s.sched.canGrantLocked(s.sched.entries[r.ID])
	s.sched.mu.Unlock()
	if ok || reason != "platform_limit" {
		t.Fatalf("%v %s", ok, reason)
	}
	for _, tool := range []string{"read_file", "web_search", "read_pdf"} {
		plan, err := PrepareTool(tool, makePairInput(s.Root(), tool, "same"))
		if err != nil {
			t.Fatal(err)
		}
		s.sched.mu.Lock()
		ok, reason = s.sched.canGrantLocked(&schedEntry{id: tool, sealed: true, tool: tool, plan: plan})
		s.sched.mu.Unlock()
		if !ok {
			t.Fatalf("%s waited: %s", tool, reason)
		}
	}
	tr := transport.NewPoolTransport(1, 1, 1)
	release, ok := tr.AcquirePool("platform/call")
	if !ok {
		t.Fatal("platform pool")
	}
	defer release()
	if _, ok := tr.AcquirePool("platform/call"); ok {
		t.Fatal("platform pool overflow")
	}
	for _, action := range []string{"read", "cancel"} {
		free, ok := tr.AcquirePool(action)
		if !ok {
			t.Fatal(action)
		}
		free()
	}
	if err := s.CancelCall(admitted[0].ID, "cancelled"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.End(admitted[0].ID, "cancelled", "cancelled"); err != nil {
		t.Fatal(err)
	}
	acquirePlatformFixture(t, s, r)
	if err := s.ReleaseTurn(scope.Turn, true); err != nil {
		t.Fatal(err)
	}
	if s.sched.platformCalls != 0 {
		t.Fatal(s.sched.platformCalls)
	}
}

func TestPlatformUnknownRetentionAndFileReconciliation(t *testing.T) {
	s, scope := testTurnService(t)
	now := time.Now().UTC()
	for _, op := range []Operation{
		{ID: "retired", Scope: scope, Tool: "node_task_submit", State: "unknown", Started: now},
		{ID: "platform-old", Scope: scope, Tool: "coding_worker_send", State: "unknown", Started: now.Add(-31 * 24 * time.Hour), Finished: now.Add(-31 * 24 * time.Hour)},
		{ID: "platform-new", Scope: scope, Tool: "coding_worker_send", State: "started", Started: now},
		{ID: "read-interrupted", Scope: scope, Tool: "nodes_list", State: "started", Started: now},
		{ID: "workspace-old", Scope: scope, Tool: "write_file", State: "unknown", Started: now.Add(-31 * 24 * time.Hour)},
	} {
		if _, err := s.persist(op); err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := Open(s.root, s.journal, s.id)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.blocked {
		t.Fatal("file mutation did not require reconciliation")
	}
	if _, err := reopened.Operation("retired"); Code(err) != "not_found" {
		t.Fatal("retired task journal retained", err)
	}
	if op, _ := reopened.Operation("platform-new"); op.State != "unknown" || op.Detail != "runtime_stopped" {
		t.Fatal(op)
	}
	if op, _ := reopened.Operation("read-interrupted"); op.State != "cancelled" {
		t.Fatal(op)
	}
	if _, err := reopened.Resolve("workspace-old", "reviewed file effects"); err != nil {
		t.Fatal(err)
	}
	if reopened.blocked {
		t.Fatal("platform unknown blocked workspace")
	}
	reopened.mu.Lock()
	err = reopened.pruneLocked()
	reopened.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Operation("platform-old"); Code(err) != "not_found" {
		t.Fatal(err)
	}
}

func TestPlatformRuntimeStopDistinguishesReadAndControlActions(t *testing.T) {
	s, scope := testTurnService(t)
	for _, c := range []struct{ id, args string }{
		{"status-only", `{"command_id":"cmd","run_id":"run","include_logs":false}`},
		{"stop-control", `{"command_id":"cmd","run_id":"run","action":"stop"}`},
	} {
		r := registerPlatformFixture(t, s, scope, c.id, "local_command_run_status", c.args)
		acquirePlatformFixture(t, s, r)
	}
	if err := s.RuntimeStopped(); err != nil {
		t.Fatal(err)
	}
	for id, state := range map[string]string{"status-only": "cancelled", "stop-control": "unknown"} {
		op, err := s.Operation(id)
		if err != nil || op.State != state || op.Detail != "runtime_stopped" {
			t.Fatalf("%+v %v", op, err)
		}
	}
	if s.blocked {
		t.Fatal("platform operation blocked the workspace")
	}
}
