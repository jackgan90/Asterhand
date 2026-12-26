package workspace

import (
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/workspace/transport"
)

func remotePolicyFixture(t *testing.T) (*Service, Scope, *atomic.Bool) {
	t.Helper()
	s, _, _, scope := openEscalationTestService(t)
	scope.Source, scope.Grant = "A.pair", "first"
	s.mu.Lock()
	s.scope = scope
	s.mu.Unlock()
	execute := &atomic.Bool{}
	execute.Store(true)
	s.SetTurnPolicy(func(source, grant string) (bool, bool) {
		return source == scope.Source, grant == scope.Grant && execute.Load()
	})
	return s, scope, execute
}

func TestChatOnlyMemoryDocumentParent(t *testing.T) {
	s, scope, execute := remotePolicyFixture(t)
	execute.Store(false)
	const id = "write-memory"
	doc := "memory/english/week1.md"
	testBeginTurnCall(t, s, scope, id, "batch-memory", 0, "write_file", []Target{{Path: doc}}, "", 32)
	defer s.End(id, "completed", "")
	for _, name := range []string{"memory", "memory/english"} {
		if err := s.permitBridge(bridgeRequest{ID: id, Action: "mkdir", Path: name}); err != nil {
			t.Fatal(name, err)
		}
		if err := s.Mkdir(id, name); err != nil {
			t.Fatal(name, err)
		}
	}
	for _, name := range []string{"memory/french", "memory/english/week1.md", "other"} {
		if s.permitBridge(bridgeRequest{ID: id, Action: "mkdir", Path: name}) == nil {
			t.Fatal(name)
		}
	}
	if _, err := s.Write(id, doc, []byte("progress"), false); err != nil {
		t.Fatal(err)
	}
}

func TestPeerDowngradeRechecksSealedPlan(t *testing.T) {
	s, scope, execute := remotePolicyFixture(t)
	for _, tool := range []string{"read_file", "write_file"} {
		execute.Store(true)
		id, batch := "call-"+tool, "batch-"+tool
		item := SealItem{ID: id, Tool: tool, Fingerprint: "fp-" + tool}
		if tool == "write_file" {
			item.Targets = []Target{{Path: "project.md"}}
		} else {
			item.Path = "project.md"
		}
		if _, err := s.Register(Register{ID: id, Batch: batch, Scope: scope, Tool: tool, InputFingerprint: item.Fingerprint}); err != nil {
			t.Fatal(err)
		}
		if err := s.SealBatch(SealBatch{Batch: batch, Scope: scope, Items: []SealItem{item}}); err != nil {
			t.Fatal(err)
		}
		execute.Store(false)
		if err := s.permitBridge(bridgeRequest{ID: id, Action: "acquire"}); Code(err) != "not_authorized" {
			t.Fatalf("acquire after downgrade: %v", err)
		}
		if tool == "read_file" {
			req := bridgeRequest{ID: id, Action: "acquire", Run: scope.Turn, Conversation: scope.Conversation, Fingerprint: item.Fingerprint}
			if _, err := transport.NewDirectTransport(wrapBridgeService(s)).Call(t.Context(), req); Code(err) != "not_authorized" {
				t.Fatalf("bridge after downgrade: %v", err)
			}
			s.sched.mu.Lock()
			_, queued := s.sched.entries[id]
			s.sched.mu.Unlock()
			if queued {
				t.Fatal("denied poll left the registration queued")
			}
		}
		if _, err := s.Acquire(t.Context(), id, item.Fingerprint); Code(err) != "not_authorized" {
			t.Fatalf("scheduler admitted %s: %v", tool, err)
		}
	}
}

func TestPeerPlatformRechecksAfterGrant(t *testing.T) {
	s, scope, execute := remotePolicyFixture(t)
	b := &testPlatformBridge{}
	s.ConfigurePlatformBridge(b)
	req := registerPlatformFixture(t, s, scope, "peer-command", "local_command_run", `{"command_id":"command"}`)
	acquirePlatformFixture(t, s, req)
	execute.Store(false)
	if _, err := s.callPlatform(t.Context(), req); Code(err) != "not_authorized" || b.calls.Load() != 0 {
		t.Fatalf("platform call after downgrade: %v, calls=%d", err, b.calls.Load())
	}
	if _, err := s.End(req.ID, "failed", "not_authorized"); err != nil {
		t.Fatal(err)
	}
}

func TestPeerApprovalRevisionAtDecisionAndLaunch(t *testing.T) {
	for _, phase := range []string{"pending", "decision", "claimed"} {
		t.Run(phase, func(t *testing.T) {
			s, scope, execute := remotePolicyFixture(t)
			counter := &countingEscalationBackend{inner: s.exec.Backend()}
			s.exec.SetBackend(counter)
			var writes atomic.Int32
			s.SetTrustCallbacks(func([]config.TrustRule) error { writes.Add(1); return nil }, nil)
			out := filepath.Join(t.TempDir(), "sample.txt")
			id := "approval-" + phase
			testBeginTurnCall(t, s, scope, id, "batch-"+phase, 0, "exec_command", nil, "export", 0)
			defer s.End(id, "cancelled", "cancelled")
			res, err := s.StartExec(t.Context(), ExecStartRequest{CallID: id, Command: `Set-Content -LiteralPath "` + out + `" -Value "ok"`, Escalated: true, EscalationReason: "Save report", ExternalPaths: []string{out}})
			if err != nil || res.Status != "approval_required" {
				t.Fatalf("start: %+v %v", res, err)
			}
			if phase == "claimed" {
				s.exec.SetAfterClaimHook(func(string) { execute.Store(false) })
				if err := s.ApproveTool(scope.Conversation, res.ApprovalID, "allow_always"); err != nil {
					t.Fatal(err)
				}
				if _, err = s.WaitApproval(t.Context(), ExecApprovalWaitRequest{CallID: id, ApprovalID: res.ApprovalID}); Code(err) != "not_authorized" {
					t.Fatalf("already claimed: %v", err)
				}
			} else {
				execute.Store(false)
				if phase == "pending" {
					before, err := s.Operation(id)
					if err != nil || before.Approval == nil || before.Approval.ID != res.ApprovalID {
						t.Fatalf("missing original approval: %v", err)
					}
					s.InvalidatePeerApprovals(scope.Source, scope.Grant)
					if len(s.PendingApprovals(scope.Conversation, scope.Turn)) != 0 {
						t.Fatal("approval still visible")
					}
					before.Approval.Status = "cancelled"
					after, err := s.Operation(id)
					if err != nil || after.ApprovalMode != "cancelled" || !reflect.DeepEqual(before.Approval, after.Approval) {
						t.Fatal("cancellation lost the approval card metadata", err)
					}
				}
				if err := s.ApproveTool(scope.Conversation, res.ApprovalID, "allow_session"); Code(err) != "not_authorized" {
					t.Fatalf("old approval: %v", err)
				}
			}
			if counter.starts.Load() != 0 || writes.Load() != 0 || s.sched.awaitingApproval.Load() != 0 {
				t.Fatal("stale grant committed work, trust, or blocked the scheduler")
			}
		})
	}
}
