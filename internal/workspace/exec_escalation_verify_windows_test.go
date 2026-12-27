//go:build windows

package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	wsexec "github.com/jackgan90/Asterhand/internal/workspace/exec"
	"golang.org/x/sys/windows"
)

func TestExecEscalationReauditFinalVerifyLockAndPostVerifyRulePublish(t *testing.T) {
	s, _, _, scope := openEscalationTestService(t)
	extDir := t.TempDir()
	extScript := filepath.Join(extDir, "ext_job.ps1")
	if err := os.WriteFile(extScript, []byte("Write-Output 'verified-original'\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var persisted []config.TrustRule
	var writeAttempts atomic.Int32
	s.SetTrustCallbacks(func(rules []config.TrustRule) error {
		writeAttempts.Add(1)
		persisted = append(persisted, rules...)
		return nil
	}, nil)

	counter := &countingEscalationBackend{inner: s.exec.Backend()}
	s.exec.SetBackend(counter)

	// 1. Modifying external script after claim before spawn aborts spawn and writes 0 rules.
	s.exec.SetAfterClaimHook(func(string) {
		if err := os.WriteFile(extScript, []byte("Write-Output 'tampered-after-claim'\r\n"), 0o600); err != nil {
			t.Errorf("tamper script after claim: %v", err)
		}
	})

	testBeginTurnCall(t, s, scope, "c-re-tamper", "b-re-tamper", 0, "exec_command", nil, "tamper", 0)
	resT, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-re-tamper", Command: `powershell -File "` + extScript + `"`,
		Escalated: true, EscalationReason: "Run ext script", ExternalPaths: []string{extDir},
	})
	if err != nil || resT.Status != "approval_required" {
		t.Fatalf("StartExec: res=%+v err=%v", resT, err)
	}
	if err := s.ApproveTool(scope.Conversation, resT.ApprovalID, "allow_always"); err != nil {
		t.Fatal(err)
	}
	waitMs := 2500
	if _, err := s.WaitApproval(context.Background(), ExecApprovalWaitRequest{
		CallID: "c-re-tamper", ApprovalID: resT.ApprovalID, WaitMs: &waitMs,
	}); Code(err) != "approval_tampered" {
		t.Fatalf("expected approval_tampered, got %v", err)
	}
	_, _ = s.End("c-re-tamper", "failed", "approval_tampered")
	if counter.starts.Load() != 0 || writeAttempts.Load() != 0 || len(persisted) != 0 || len(s.Status().AllowedItems) != 0 {
		t.Fatalf("tampered spawn leaked starts=%d writes=%d persisted=%+v", counter.starts.Load(), writeAttempts.Load(), persisted)
	}

	// 2. FILE_SHARE_READ lock prevents overwrite during Backend.Start and persistTrustFn, then releases cleanly.
	testAuditScriptLockedDuringSpawn(t, s, counter.inner, extDir, extScript, scope)
}

func testAuditScriptLockedDuringSpawn(t *testing.T, s *Service, baseBackend sandbox.Backend, extDir, extScript string, scope Scope) {
	t.Helper()
	if err := os.WriteFile(extScript, []byte("Write-Output 'verified-original'\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.exec.SetAfterClaimHook(nil)

	var startWriteErr, persistWriteErr error
	spy := &interceptSpawnBackend{
		inner: baseBackend,
		onStart: func(sandbox.SpawnSpec) {
			startWriteErr = os.WriteFile(extScript, []byte("Write-Output 'hijacked-at-start'\r\n"), 0o600)
		},
	}
	s.exec.SetBackend(spy)
	s.SetTrustCallbacks(func([]config.TrustRule) error {
		persistWriteErr = os.WriteFile(extScript, []byte("Write-Output 'hijacked-at-persist'\r\n"), 0o600)
		return nil
	}, nil)

	// The sandbox already launched PowerShell. TestPowerShellScriptLock
	// exercises the two explicit host syntaxes without nesting shells here.
	command := "& '" + strings.ReplaceAll(extScript, "'", "''") + "'"
	immediate := 0
	for _, tc := range []struct {
		cid     string
		yieldMs *int
	}{
		{"c-re-lock-direct", nil},
		{"c-re-lock-detached", &immediate},
	} {
		t.Logf("verify script lock for %s", tc.cid)
		startWriteErr = nil
		persistWriteErr = nil
		res := runApprovedFlow(t, s, scope, tc.cid, "allow_always", ExecStartRequest{
			CallID: tc.cid, Command: command, YieldMs: tc.yieldMs,
			Escalated: true, EscalationReason: "Run locked script", ExternalPaths: []string{extDir},
		})
		if tc.yieldMs != nil && res.Status != "running" {
			t.Fatalf("%s expected immediate detach, got %+v", tc.cid, res)
		}
		if res.Status == "running" {
			waitUnpolledExecCompleted(t, s, res.SessionID, 5*time.Second)
			id := tc.cid + "-result"
			testBeginTurnCall(t, s, scope, id, "b-"+id, 0, "process_control", nil, "log", 0)
			final, err := s.ControlExec(ExecControlRequest{CallID: id, Action: "log", SessionID: res.SessionID, Offset: 0})
			if err != nil || final.SessionID != res.SessionID {
				t.Fatalf("%s read original session %s: %+v err=%v", tc.cid, res.SessionID, final, err)
			}
			if _, err := s.End(id, "completed", ""); err != nil {
				t.Fatal(err)
			}
			res = final
		}
		if res.Status != "completed" || res.ExitCode != 0 || !res.Escalated || !res.UserApproved || !strings.Contains(res.Output, "verified-original") {
			t.Fatalf("%s unexpected locked run result: %+v", tc.cid, res)
		}
		if !errors.Is(startWriteErr, windows.ERROR_SHARING_VIOLATION) || !errors.Is(persistWriteErr, windows.ERROR_SHARING_VIOLATION) {
			t.Fatalf("%s expected sharing-violation write errors while locked: startErr=%v persistErr=%v", tc.cid, startWriteErr, persistWriteErr)
		}
		if err := os.WriteFile(extScript, []byte("Write-Output 'verified-original'\r\n"), 0o600); err != nil {
			t.Fatalf("%s expected script lock released after session exit, got %v", tc.cid, err)
		}
	}
}

func TestExecEscalationReauditCancelAfterClaimBeforeSpawn(t *testing.T) {
	s, _, _, scope := openEscalationTestService(t)
	counter := &countingEscalationBackend{inner: s.exec.Backend()}
	s.exec.SetBackend(counter)
	extDir := t.TempDir()

	var persisted []config.TrustRule
	s.SetTrustCallbacks(func(rules []config.TrustRule) error {
		persisted = append(persisted, rules...)
		return nil
	}, nil)

	testBeginTurnCall(t, s, scope, "c-re-cancel", "b-re-cancel", 0, "exec_command", nil, "cancel", 0)
	res, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-re-cancel", Command: `Get-ChildItem "` + extDir + `"`,
		Escalated: true, EscalationReason: "Cancel handoff test", ExternalPaths: []string{extDir},
	})
	if err != nil || res.Status != "approval_required" {
		t.Fatalf("StartExec: res=%+v err=%v", res, err)
	}

	s.exec.SetAfterClaimHook(func(callID string) {
		_ = s.CancelCall(callID, "cancelled")
	})

	if err := s.ApproveTool(scope.Conversation, res.ApprovalID, "allow_always"); err != nil {
		t.Fatal(err)
	}
	waitMs := 2500
	if _, err := s.WaitApproval(context.Background(), ExecApprovalWaitRequest{
		CallID: "c-re-cancel", ApprovalID: res.ApprovalID, WaitMs: &waitMs,
	}); Code(err) != "cancelled" {
		t.Fatalf("expected cancelled when CancelCall fires after claim, got %v", err)
	}
	_, _ = s.End("c-re-cancel", "cancelled", "cancelled")
	if counter.starts.Load() != 0 || len(persisted) != 0 {
		t.Fatalf("expected 0 backend starts and 0 rules, got starts=%d persisted=%+v", counter.starts.Load(), persisted)
	}
	settled, err := s.exec.TurnSettled(scope.Turn)
	if err != nil || !settled {
		t.Fatalf("expected TurnSettled=true after cancel handoff, settled=%v err=%v", settled, err)
	}
}

func TestExecEscalationRound2RulePersistFailurePreservesExecResult(t *testing.T) {
	s, _, _, scope := openEscalationTestService(t)
	extDir := t.TempDir()
	marker := filepath.Join(extDir, "marker.txt")

	s.SetTrustCallbacks(func([]config.TrustRule) error {
		return fail("simulated_config_write_error")
	}, nil)

	res := runApprovedFlow(t, s, scope, "c-r2-persist-err", "allow_always", ExecStartRequest{
		CallID:           "c-r2-persist-err",
		Command:          `Set-Content -LiteralPath "` + marker + `" -Value "created"; Write-Output "side-effect-done"`,
		Escalated:        true,
		EscalationReason: "Create output marker",
		ExternalPaths:    []string{extDir},
	})
	if res.Status != "completed" || !strings.Contains(res.Output, "side-effect-done") {
		t.Fatalf("expected completed execution output preserved, got %+v", res)
	}
	if data, err := os.ReadFile(marker); err != nil || !strings.Contains(string(data), "created") {
		t.Fatalf("expected side-effect marker present, data=%q err=%v", string(data), err)
	}
	if res.RulePersistError != "simulated_config_write_error" {
		t.Fatalf("expected RulePersistError=simulated_config_write_error, got %+v", res)
	}
	if !strings.Contains(res.Warning, "trust_persist_failed:simulated_config_write_error") {
		t.Fatalf("expected trust_persist_failed warning, got %+v", res)
	}
	if items := s.Status().AllowedItems; len(items) != 0 {
		t.Fatalf("expected no failed rule in AllowedItems, got %+v", items)
	}
}

type round2CancelBackend struct {
	inner   sandbox.Backend
	onStart func(ctx context.Context, spec sandbox.SpawnSpec) sandbox.SpawnSpec
}

func (b *round2CancelBackend) Supported() bool              { return b.inner.Supported() }
func (b *round2CancelBackend) Prepare(ws, tmp string) error { return b.inner.Prepare(ws, tmp) }
func (b *round2CancelBackend) CleanupTemp(tmp string) error {
	return b.inner.CleanupTemp(tmp)
}
func (b *round2CancelBackend) Start(ctx context.Context, spec sandbox.SpawnSpec) (sandbox.SessionProcess, error) {
	if b.onStart != nil {
		spec = b.onStart(ctx, spec)
	}
	return b.inner.Start(ctx, spec)
}

func TestExecEscalationRound2CancelSerializedWithBackendStartAndResume(t *testing.T) {
	s, _, _, scope := openEscalationTestService(t)
	base := s.exec.Backend()
	extDir := t.TempDir()
	neverA := filepath.Join(extDir, "never_a.txt")
	neverB := filepath.Join(extDir, "never_b.txt")

	// A. Cancel at Backend.Start entry stops before native CreateProcess starts.
	var ctxWasCanceled atomic.Bool
	s.exec.SetBackend(&round2CancelBackend{
		inner: base,
		onStart: func(ctx context.Context, spec sandbox.SpawnSpec) sandbox.SpawnSpec {
			_ = s.CancelCall("c-r2-cancel-start", "cancelled")
			ctxWasCanceled.Store(ctx.Err() != nil)
			return spec
		},
	})
	runCancelProbeCase(t, s, scope, "c-r2-cancel-start", extDir, neverA)
	if !ctxWasCanceled.Load() {
		t.Fatal("expected launch context canceled synchronously inside CancelCall before Backend.Start")
	}
	if _, err := os.Stat(neverA); !os.IsNotExist(err) {
		t.Fatalf("process ran despite cancel at Start entry: stat=%v", err)
	}

	// B. Cancel inside AdmitResume while process is suspended blocks ResumeThread.
	var resumedCount atomic.Int32
	s.exec.SetBackend(&round2CancelBackend{
		inner: base,
		onStart: func(_ context.Context, spec sandbox.SpawnSpec) sandbox.SpawnSpec {
			orig := spec.AdmitResume
			spec.AdmitResume = func(resume func() error) error {
				_ = s.CancelCall("c-r2-cancel-resume", "cancelled")
				return orig(func() error {
					resumedCount.Add(1)
					return resume()
				})
			}
			return spec
		},
	})
	runCancelProbeCase(t, s, scope, "c-r2-cancel-resume", extDir, neverB)
	if resumedCount.Load() != 0 {
		t.Fatalf("expected ResumeThread never called when canceled at gate, count=%d", resumedCount.Load())
	}
	if _, err := os.Stat(neverB); !os.IsNotExist(err) {
		t.Fatalf("suspended process executed despite AdmitResume gate: stat=%v", err)
	}
}

func runCancelProbeCase(t *testing.T, s *Service, scope Scope, cid, extDir, marker string) {
	t.Helper()
	testBeginTurnCall(t, s, scope, cid, "b-"+cid, 0, "exec_command", nil, "cancel", 0)
	res, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: cid, Command: `Set-Content -LiteralPath "` + marker + `" -Value "ran"`,
		Escalated: true, EscalationReason: "Cancel race test", ExternalPaths: []string{extDir},
	})
	if err != nil || res.Status != "approval_required" {
		t.Fatalf("StartExec(%s): res=%+v err=%v", cid, res, err)
	}
	if err := s.ApproveTool(scope.Conversation, res.ApprovalID, "allow_once"); err != nil {
		t.Fatal(err)
	}
	waitMs := 2500
	if _, err := s.WaitApproval(context.Background(), ExecApprovalWaitRequest{
		CallID: cid, ApprovalID: res.ApprovalID, WaitMs: &waitMs,
	}); Code(err) != "cancelled" {
		t.Fatalf("WaitApproval(%s): expected cancelled, got %v", cid, err)
	}
	_, _ = s.End(cid, "cancelled", "cancelled")
	if settled, sErr := s.exec.TurnSettled(scope.Turn); sErr != nil || !settled {
		t.Fatalf("TurnSettled(%s): settled=%v err=%v", cid, settled, sErr)
	}
}

func TestExecEscalationRound5LiveAuditFixesAndTurnCallLimit(t *testing.T) {
	s, _, _, scope := openEscalationTestService(t)
	if got := s.Status().Limits["turn_calls"]; got != 500 {
		t.Fatalf("expected turn_calls limit 500, got %d", got)
	}

	// Issue 1 + Issue 4: Tier 1 external write error sets escalation_available and leaves escalated=false.
	extDir := t.TempDir()
	outPath := filepath.Join(extDir, "t1-probe.txt")
	for _, tc := range []struct{ cid, cmd string }{
		{"c-r5-t1-set", `Set-Content -LiteralPath "` + outPath + `" -Value "x" -ErrorAction Stop`},
		{"c-r5-t1-out", `"x" | Out-File -FilePath "` + outPath + `" -Encoding utf8`},
	} {
		testBeginTurnCall(t, s, scope, tc.cid, "b-"+tc.cid, 0, "exec_command", nil, "t1", 0)
		res, err := s.StartExec(context.Background(), ExecStartRequest{CallID: tc.cid, Command: tc.cmd})
		_, _ = s.End(tc.cid, "completed", "")
		if err != nil || res.Escalated || res.UserApproved || res.ApprovalMode != "" || !res.EscalationAvailable {
			t.Fatalf("%s unexpected Tier 1 result: res=%+v err=%v", tc.cid, res, err)
		}
	}
	testBeginTurnCall(t, s, scope, "c-r5-t1-ws", "b-r5-t1-ws", 0, "exec_command", nil, "t1-ws", 0)
	wsRes, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-r5-t1-ws", Command: `Set-Content -LiteralPath "missing-dir\inner.txt" -Value "x" -ErrorAction Stop`,
	})
	_, _ = s.End("c-r5-t1-ws", "completed", "")
	if err != nil || wsRes.EscalationAvailable {
		t.Fatalf("workspace-local error must not advertise escalation_available: res=%+v err=%v", wsRes, err)
	}

	verifyRound5EscalationResultMeta(t, s, scope, extDir)
	verifyRound5CmdSystemAndUserProfileSubdir(t, s, scope)
	verifyRound5TurnCallLimit500(t)
}

func verifyRound5EscalationResultMeta(t *testing.T, s *Service, scope Scope, extDir string) {
	t.Helper()
	// Approved once: returns UserApproved=true, ApprovalMode=once, ApprovalDecision=allow_once.
	rOnce := runApprovedFlow(t, s, scope, "c-r5-once", "allow_once", ExecStartRequest{
		CallID: "c-r5-once", Command: `Write-Output "once-ok"`,
		Escalated: true, EscalationReason: "Once test", ExternalPaths: []string{extDir},
	})
	if rOnce.Status != "completed" || !rOnce.Escalated || !rOnce.UserApproved || rOnce.ApprovalMode != "once" || rOnce.ApprovalDecision != "allow_once" {
		t.Fatalf("unexpected allow_once metadata: %+v", rOnce)
	}

	// Approved session_allow -> user_approved=true; follow-up -> user_approved=false, approval_mode=session_allow.
	rSess := runApprovedFlow(t, s, scope, "c-r5-sess1", "allow_session", ExecStartRequest{
		CallID: "c-r5-sess1", Command: `Write-Output "sess-1"`,
		Escalated: true, EscalationReason: "Session test", ExternalPaths: []string{extDir},
	})
	if !rSess.Escalated || !rSess.UserApproved || rSess.ApprovalMode != "session_allow" || rSess.ApprovalDecision != "allow_session" {
		t.Fatalf("unexpected allow_session initial metadata: %+v", rSess)
	}
	zeroYield := 0
	testBeginTurnCall(t, s, scope, "c-r5-sess2", "b-r5-sess2", 0, "exec_command", nil, "sess2", 0)
	rAuto, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-r5-sess2", Command: `Write-Output "sess-2"`, YieldMs: &zeroYield,
		Escalated: true, EscalationReason: "Session auto", ExternalPaths: []string{extDir},
	})
	_, _ = s.End("c-r5-sess2", "completed", "")
	if err != nil || !rAuto.Escalated || rAuto.UserApproved || rAuto.ApprovalMode != "session_allow" || rAuto.ApprovalDecision != "" {
		t.Fatalf("unexpected auto session_allow metadata: res=%+v err=%v", rAuto, err)
	}
	if rAuto.Status == "running" {
		testBeginTurnCall(t, s, scope, "c-r5-poll", "b-r5-poll", 0, "process_control", nil, "poll", 0)
		defer func() { _, _ = s.End("c-r5-poll", "completed", "") }()
		waitPoll := 2000
		polled, pErr := s.PollExec(context.Background(), ExecPollRequest{CallID: "c-r5-poll", SessionID: rAuto.SessionID, WaitMs: &waitPoll})
		if pErr != nil || !polled.Escalated || polled.UserApproved || polled.ApprovalMode != "session_allow" {
			t.Fatalf("unexpected polled metadata: polled=%+v err=%v", polled, pErr)
		}
		listed, lErr := s.ControlExec(ExecControlRequest{CallID: "c-r5-poll", Action: "list"})
		var autoSummary *ExecSessionSummary
		for i := range listed.Sessions {
			if listed.Sessions[i].SessionID == rAuto.SessionID {
				autoSummary = &listed.Sessions[i]
				break
			}
		}
		if lErr != nil || autoSummary == nil || !autoSummary.Escalated || autoSummary.ApprovalMode != "session_allow" {
			t.Fatalf("unexpected listed summary metadata for %s: listed=%+v err=%v", rAuto.SessionID, listed, lErr)
		}
	}

	// Denied by user: ApprovalMode=denied, ApprovalDecision=deny.
	otherDir := t.TempDir()
	rDeny := runApprovedFlow(t, s, scope, "c-r5-deny", "deny", ExecStartRequest{
		CallID: "c-r5-deny", Command: `Write-Output "no"`,
		Escalated: true, EscalationReason: "Deny test", ExternalPaths: []string{otherDir},
	})
	if rDeny.Status != "denied_by_user" || !rDeny.Escalated || rDeny.UserApproved || rDeny.ApprovalMode != "denied" || rDeny.ApprovalDecision != "deny" || !rDeny.EscalationDenied {
		t.Fatalf("unexpected deny metadata: %+v", rDeny)
	}

	// Turbo auto: ApprovalMode=turbo_auto, UserApproved=false.
	s.ConfigureTrust(config.ExecutionModeTurbo, "rev-r5-turbo", nil)
	testBeginTurnCall(t, s, scope, "c-r5-turbo", "b-r5-turbo", 0, "exec_command", nil, "turbo", 0)
	rTurbo, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-r5-turbo", Command: `Write-Output "turbo"`, Escalated: true, EscalationReason: "Turbo test", ExternalPaths: []string{otherDir},
	})
	_, _ = s.End("c-r5-turbo", "completed", "")
	s.ConfigureTrust(config.ExecutionModeStandard, "rev-r5-std", nil)
	if err != nil || rTurbo.Status != "completed" || !rTurbo.Escalated || rTurbo.UserApproved || rTurbo.ApprovalMode != "turbo_auto" {
		t.Fatalf("unexpected turbo metadata: res=%+v err=%v", rTurbo, err)
	}
}

func verifyRound5CmdSystemAndUserProfileSubdir(t *testing.T, s *Service, scope Scope) {
	t.Helper()
	// Issue 2: cmd /c "..." without externalPaths routes to workspace_escalated approval, not broad_scope_denied.
	testBeginTurnCall(t, s, scope, "c-r5-cmd", "b-r5-cmd", 0, "exec_command", nil, "cmd", 0)
	resCmd, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-r5-cmd", Command: `cmd /c "ver & hostname"`, Escalated: true, EscalationReason: "Run system cmd check",
	})
	if err != nil || resCmd.Status != "approval_required" {
		_ = s.CancelCall("c-r5-cmd", "cancelled")
		_, _ = s.End("c-r5-cmd", "cancelled", "cancelled")
		t.Fatalf("cmd /c without externalPaths expected approval_required, got res=%+v err=%v", resCmd, err)
	}
	opCmd, _ := s.Operation("c-r5-cmd")
	if opCmd.Approval == nil || opCmd.Approval.Kind != "workspace_escalated" || opCmd.Approval.CanAlways {
		_ = s.CancelCall("c-r5-cmd", "cancelled")
		_, _ = s.End("c-r5-cmd", "cancelled", "cancelled")
		t.Fatalf("expected workspace_escalated with CanAlways=false, got %+v", opCmd.Approval)
	}
	if appErr := s.ApproveTool(scope.Conversation, resCmd.ApprovalID, "allow_once"); appErr != nil {
		_ = s.CancelCall("c-r5-cmd", "cancelled")
		_, _ = s.End("c-r5-cmd", "cancelled", "cancelled")
		t.Fatalf("ApproveTool(cmd): %v", appErr)
	}
	waitMs := 5000
	cmdDone, wErr := s.WaitApproval(context.Background(), ExecApprovalWaitRequest{CallID: "c-r5-cmd", ApprovalID: resCmd.ApprovalID, WaitMs: &waitMs})
	_, _ = s.End("c-r5-cmd", "completed", "")
	if wErr != nil || cmdDone.Status != "completed" || !cmdDone.UserApproved || cmdDone.ApprovalMode != "once" {
		t.Fatalf("cmd /c approved execution failed: res=%+v err=%v", cmdDone, wErr)
	}

	// Issue 3: non-existent child subdir under USERPROFILE prompts for narrowed subdir rather than broad_scope_denied.
	fakeHome := t.TempDir()
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("HOME", fakeHome)
	if _, err := s.StartExec(context.Background(), ExecStartRequest{}); err == nil {
		t.Fatal("expected empty request error")
	}
	testBeginTurnCall(t, s, scope, "c-r5-home-root", "b-r5-home-root", 0, "exec_command", nil, "hr", 0)
	_, errRoot := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-r5-home-root", Command: `Write-Output "x"`, Escalated: true, EscalationReason: "Root", ExternalPaths: []string{fakeHome},
	})
	_, _ = s.End("c-r5-home-root", "failed", Code(errRoot))
	if Code(errRoot) != "broad_scope_denied" {
		t.Fatalf("bare USERPROFILE must fail with broad_scope_denied, got %v", errRoot)
	}
	testBeginTurnCall(t, s, scope, "c-r5-home-loose", "b-r5-home-loose", 0, "exec_command", nil, "hl", 0)
	_, errLoose := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-r5-home-loose", Command: `Set-Content -LiteralPath "` + filepath.Join(fakeHome, "loose.txt") + `" -Value "x"`,
		Escalated: true, EscalationReason: "Loose file", ExternalPaths: []string{filepath.Join(fakeHome, "loose.txt")},
	})
	_, _ = s.End("c-r5-home-loose", "failed", Code(errLoose))
	if Code(errLoose) != "broad_scope_denied" {
		t.Fatalf("loose file directly in USERPROFILE root must fail with broad_scope_denied, got %v", errLoose)
	}
	subDir := filepath.Join(fakeHome, "openclaw-escalation-test")
	testBeginTurnCall(t, s, scope, "c-r5-home-sub", "b-r5-home-sub", 0, "exec_command", nil, "hs", 0)
	subRes, errSub := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-r5-home-sub", Command: `New-Item -ItemType Directory -Force -Path "` + subDir + `"`,
		Escalated: true, EscalationReason: "Create named subdir", ExternalPaths: []string{subDir},
	})
	opSub, _ := s.Operation("c-r5-home-sub")
	_ = s.CancelCall("c-r5-home-sub", "cancelled")
	_, _ = s.End("c-r5-home-sub", "cancelled", "cancelled")
	resolvedHome, err := filepath.EvalSymlinks(fakeHome)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(resolvedHome, filepath.Base(subDir))
	if errSub != nil || subRes.Status != "approval_required" || opSub.Approval == nil || !wsexec.PathsEqualOS(opSub.Approval.Target, want) || !opSub.Approval.CanAlways {
		t.Fatalf("non-existent subdir under USERPROFILE should ask narrowed target=%q, res=%+v op=%+v err=%v", want, subRes, opSub.Approval, errSub)
	}
}

func verifyRound5TurnCallLimit500(t *testing.T) {
	t.Helper()
	s, _, _, limitScope := openEscalationTestService(t)
	for i := 0; i < 500; i++ {
		cid := fmt.Sprintf("c-lim-%03d", i)
		if _, err := s.Begin(Begin{
			ID: cid, Scope: limitScope, Tool: "memory_get", Path: "MEMORY.md", Fingerprint: "f-" + cid,
		}); err != nil {
			t.Fatalf("call %d unexpectedly failed before limit 500: %v", i, err)
		}
		_, _ = s.End(cid, "completed", "")
	}
	if _, err := s.Begin(Begin{
		ID: "c-lim-500", Scope: limitScope, Tool: "memory_get", Path: "MEMORY.md", Fingerprint: "f-500",
	}); Code(err) != "call_limit" {
		t.Fatalf("expected call_limit on 501st call, got %v", err)
	}
}
