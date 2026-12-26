//go:build windows

package workspace

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/transport"
)

const fixtureFileID = "file_fixture_0001"

func attachmentTurn(t *testing.T, remote bool) (*Service, Scope) {
	t.Helper()
	s, scope := testService(t)
	scope.RoleID, scope.Conversation, scope.Turn = "default", "conv-fixture-0001", "turn-fixture-0001"
	if remote {
		scope.Source, scope.Grant = "peer-fixture", "grant-one"
	}
	if err := s.AcquireTurnScope(scope); err != nil {
		t.Fatal(err)
	}
	return s, scope
}

func sealAttachmentFixture(t *testing.T, s *Service, scope Scope, id string) bridgeRequest {
	t.Helper()
	req := registerHostSeal(t, s, scope, SealItem{ID: id, Tool: materializeAttachmentTool, Path: fixtureFileID, Fingerprint: id})
	req.Action, req.Run, req.Conversation, req.RoleID = "attachment/materialize", scope.Turn, scope.Conversation, scope.RoleID
	return req
}

func TestAttachmentSealedAccess(t *testing.T) {
	s, scope := attachmentTurn(t, false)
	for _, in := range []DescriptorInput{
		{}, {Path: "image_fixture_0001"}, {Path: "file_fixture_../other"},
		{Path: fixtureFileID, Targets: []Target{{Path: "outside.txt"}}}, {Path: fixtureFileID, NewBytes: 1},
	} {
		if _, err := PrepareTool(materializeAttachmentTool, in); Code(err) != "invalid_attachment" {
			t.Fatalf("accepted %+v: %v", in, err)
		}
	}
	if _, err := s.Begin(Begin{Tool: materializeAttachmentTool, Scope: scope, Path: fixtureFileID, ID: "legacy", Fingerprint: "f"}); Code(err) != "invalid_call" {
		t.Fatalf("legacy direct begin: %v", err)
	}
	if slices.Contains(s.Status().Capabilities, SemanticAttachmentMaterialize) {
		t.Fatal("advertised without source")
	}
	data := bytes.Repeat([]byte{0xff, 0x00}, MaxFileBytes/2+1)
	opened := 0
	s.ConfigureAttachmentSource(func(_ context.Context, role, conv, id string) (string, string, int64, io.ReadCloser, error) {
		opened++
		if role != scope.RoleID || conv != scope.Conversation || id != fixtureFileID {
			t.Fatalf("wrong identity %q %q %q", role, conv, id)
		}
		return "测试.bin", revision(data), int64(len(data)), io.NopCloser(bytes.NewReader(data)), nil
	})
	if !slices.Contains(s.Status().Capabilities, SemanticAttachmentMaterialize) {
		t.Fatal("source missing from capabilities")
	}
	bridge := transport.NewDirectTransport(wrapBridgeService(s))
	req := sealAttachmentFixture(t, s, scope, "good")
	reject := func(mut func(*bridgeRequest), want string) {
		t.Helper()
		r := req
		mut(&r)
		if _, err := bridge.Call(t.Context(), r); Code(err) != want {
			t.Fatalf("%+v: got %v, want %s", r, err, want)
		}
	}
	reject(func(*bridgeRequest) {}, "invalid_call")
	s.sched.activeExec.Store(1)
	wait, err := s.acquireBoundedPoll(t.Context(), req.ID, req.Fingerprint, 1)
	s.sched.activeExec.Store(0)
	if err != nil || wait["granted"] != false || wait["operation"].(Operation).WaitReason != "exec_active" {
		t.Fatalf("did not wait for background script: %+v %v", wait, err)
	}
	acquireWebFixture(t, s, req, req.Fingerprint)
	reject(func(r *bridgeRequest) { r.Run = "other" }, "invalid_turn")
	reject(func(r *bridgeRequest) { r.Conversation = "other" }, "invalid_turn")
	reject(func(r *bridgeRequest) { r.RoleID = "other" }, "invalid_turn")
	reject(func(r *bridgeRequest) { r.Path = "file_other_00001" }, "invalid_request")
	reject(func(r *bridgeRequest) { r.Targets = []Target{{Path: "other"}} }, "invalid_request")
	reject(func(r *bridgeRequest) { r.Bootstrap = true }, "invalid_request")
	value, err := bridge.Call(t.Context(), req)
	want := attachmentResult{Path: "attachments/" + fixtureFileID + "/测试.bin", Size: int64(len(data)), SHA256: revision(data)}
	if err != nil || value != want || opened != 1 {
		t.Fatalf("result %+v %v; source calls %d", value, err, opened)
	}
	if got, err := os.ReadFile(filepath.Join(s.root, want.Path)); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("copy differs: %v", err)
	}
	reject(func(*bridgeRequest) {}, "duplicate_execution")
	if err := s.CancelCall(req.ID, "cancelled"); err != nil {
		t.Fatal(err)
	}
	if op, err := s.End(req.ID, "cancelled", ""); err != nil || op.State != "completed" || len(op.Changes) != 0 {
		t.Fatalf("late cancellation after publication: %+v %v", op, err)
	}
	reject(func(*bridgeRequest) {}, "invalid_call")
}

func TestAttachmentPermissionBoundaries(t *testing.T) {
	disabled, local := testService(t)
	if err := disabled.Configure(false, local.Policy); err != nil {
		t.Fatal(err)
	}
	local.RoleID, local.Conversation, local.Turn = "default", "conv-fixture-0001", "turn-fixture-0001"
	if _, err := disabled.Register(Register{ID: "blocked", Batch: "blocked", Scope: local,
		Tool: materializeAttachmentTool, InputFingerprint: "test"}); Code(err) != "not_authorized" {
		t.Fatalf("registered with tools off: %v", err)
	}

	s, scope := attachmentTurn(t, true)
	execute := false
	s.SetTurnPolicy(func(peer, grant string) (bool, bool) {
		return peer == scope.Source && grant == scope.Grant, execute
	})
	bridge := transport.NewDirectTransport(wrapBridgeService(s))
	req := sealAttachmentFixture(t, s, scope, "chat-only")
	if _, err := s.Acquire(t.Context(), req.ID, req.Fingerprint); Code(err) != "not_authorized" {
		t.Fatalf("chat-only seal accepted: %v", err)
	}
	execute = true
	req = sealAttachmentFixture(t, s, scope, "remote")
	acquireWebFixture(t, s, req, req.Fingerprint)
	execute = false
	if _, err := bridge.Call(t.Context(), req); Code(err) != "not_authorized" {
		t.Fatalf("revoked grant accepted: %v", err)
	}
	execute = true
	s.ConfigureAttachmentSource(func(ctx context.Context, role, conv, id string) (string, string, int64, io.ReadCloser, error) {
		execute = false
		return "fixture.bin", revision(nil), 0, io.NopCloser(bytes.NewReader(nil)), nil
	})
	if _, err := bridge.Call(t.Context(), req); Code(err) != "not_authorized" {
		t.Fatalf("published after grant revocation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.root, "attachments")); !os.IsNotExist(err) {
		t.Fatalf("unauthorized output: %v", err)
	}
}

func TestAttachmentAuthorizedPeer(t *testing.T) {
	s, scope := attachmentTurn(t, true)
	s.SetTurnPolicy(func(peer, grant string) (bool, bool) {
		return peer == scope.Source, grant == scope.Grant
	})
	original := []byte{0, 0x80, 0xff}
	s.ConfigureAttachmentSource(func(_ context.Context, role, conv, id string) (string, string, int64, io.ReadCloser, error) {
		if role != scope.RoleID || conv != scope.Conversation || id != fixtureFileID {
			t.Fatalf("source binding %q %q %q", role, conv, id)
		}
		return "peer.bin", revision(original), int64(len(original)), io.NopCloser(bytes.NewReader(original)), nil
	})
	req := sealAttachmentFixture(t, s, scope, "peer-approved")
	acquireWebFixture(t, s, req, req.Fingerprint)
	bridge := transport.NewDirectTransport(wrapBridgeService(s))
	if _, err := bridge.Call(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if op, err := s.End(req.ID, "completed", ""); err != nil || op.State != "completed" {
		t.Fatalf("completion: %+v %v", op, err)
	}
	if got, err := os.ReadFile(filepath.Join(s.root, "attachments", fixtureFileID, "peer.bin")); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("authorized peer copy differs: %v", err)
	}
}

func TestAttachmentSourceAndEffectIsolation(t *testing.T) {
	s, scope := attachmentTurn(t, false)
	req := sealAttachmentFixture(t, s, scope, "unavailable")
	acquireWebFixture(t, s, req, req.Fingerprint)
	if _, err := s.materializeAttachment(t.Context(), req); Code(err) != "attachment_unavailable" {
		t.Fatalf("missing archive: %v", err)
	}
	s.ConfigureAttachmentSource(func(context.Context, string, string, string) (string, string, int64, io.ReadCloser, error) {
		return "", "", 0, nil, errors.New("private archive detail")
	})
	if _, err := s.materializeAttachment(t.Context(), req); Code(err) != "attachment_unavailable" || err.Error() != "workspace: attachment_unavailable" {
		t.Fatalf("source details escaped: %v", err)
	}
	if _, err := s.Write(req.ID, "unrelated.txt", []byte("bad"), false); Code(err) != "undeclared_effect" {
		t.Fatalf("arbitrary write: %v", err)
	}
	if _, err := s.End(req.ID, "failed", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Begin(Begin{ID: "wrong", Scope: scope, Tool: "list_dir", Fingerprint: "wrong"}); err != nil {
		t.Fatal(err)
	}
	req.ID = "wrong"
	if _, err := s.materializeAttachment(t.Context(), req); Code(err) != "invalid_call" {
		t.Fatalf("wrong tool accepted: %v", err)
	}
}

func TestAttachmentStopAndRestart(t *testing.T) {
	for _, mode := range []string{"release", "runtime", "crash"} {
		t.Run(mode, func(t *testing.T) {
			s, scope := attachmentTurn(t, false)
			started := make(chan struct{})
			s.ConfigureAttachmentSource(func(ctx context.Context, _, _, _ string) (string, string, int64, io.ReadCloser, error) {
				close(started)
				<-ctx.Done()
				return "", "", 0, nil, ctx.Err()
			})
			req := sealAttachmentFixture(t, s, scope, "interrupted")
			acquireWebFixture(t, s, req, req.Fingerprint)
			if mode == "crash" {
				s.simulateAbruptCrashForTest()
				reopened, err := Open(s.root, s.journal, s.id)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = reopened.RuntimeStopped() })
				s = reopened
			} else {
				done := make(chan error, 1)
				go func() { _, err := s.materializeAttachment(t.Context(), req); done <- err }()
				select {
				case <-started:
				case <-time.After(3 * time.Second):
					t.Fatal("did not start source read")
				}
				if mode == "runtime" {
					if err := s.RuntimeStopped(); err != nil {
						t.Fatal(err)
					}
				} else if err := s.ReleaseTurn(scope.Turn, true); err != nil {
					t.Fatal(err)
				}
				if err := <-done; Code(err) != "cancelled" {
					t.Fatalf("source read after stop: %v", err)
				}
			}
			if op, err := s.Operation(req.ID); err != nil || op.State != "cancelled" || s.blocked || s.Status().Busy {
				t.Fatalf("interrupted call: %+v %v", op, err)
			}
		})
	}
}
