//go:build windows

package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExecSandboxTempQuotaWatchdog(t *testing.T) {
	s, scope := testTurnService(t)
	s.exec.mu.Lock()
	s.exec.testTempBytes = 512
	s.exec.mu.Unlock()

	bgID := startDetachedScriptForTest(t, s, scope, "qt-1",
		`[System.IO.File]::WriteAllBytes((Join-Path $env:TEMP 'bloat.bin'), (New-Object byte[] 2048)); Start-Sleep -Seconds 30`, 50)

	testBeginTurnCall(t, s, scope, "qt-2", "b-qt2", 0, "exec_command", nil, "innocent", 0)
	start := time.Now()
	_, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "qt-2", Command: `Start-Sleep -Seconds 30`,
	})
	if Code(err) != "sandbox_temp_limit" || time.Since(start) > 5*time.Second {
		t.Fatalf("expected qt-2 killed by sandbox_temp_limit within ~2-3s, got err=%v in %v", err, time.Since(start))
	}
	if _, err := s.End("qt-2", "failed", Code(err)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		op, err := s.Operation(bgID)
		if err == nil && op.Phase == PhaseTerminal {
			if op.State != "failed" || op.Detail != "sandbox_temp_limit" {
				t.Fatalf("expected bg session killed with sandbox_temp_limit, got %+v", op)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background session did not reach terminal phase: phase=%q, err=%v", op.Phase, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	waitForReleaseTurnTrue(t, s, scope.Turn)
}

func TestExecWorkspaceQuotaOverQuotaLatchAndRecovery(t *testing.T) {
	s, scope := testTurnService(t, Mutation{Action: "write", Path: "shrink.txt", Expected: MissingRevision, Content: "0123456789"})
	testBeginTurnCall(t, s, scope, "qw-1", "b-qw1", 0, "exec_command", nil, "ws-bloat", 0)
	start := time.Now()
	cmd := `$b=[byte[]]::new(2097100); [Array]::Fill($b, [byte]97); ` +
		`0..127 | ForEach-Object { [System.IO.File]::WriteAllBytes((Join-Path $PWD "big_$_.txt"), $b) }; ` +
		`$e=[byte[]]::new(120000); [Array]::Fill($e, [byte]97); ` +
		`[System.IO.File]::WriteAllBytes((Join-Path $PWD 'big_extra.txt'), $e); Start-Sleep -Seconds 30`
	_, err := s.StartExec(context.Background(), ExecStartRequest{CallID: "qw-1", Command: cmd})
	if Code(err) != "workspace_limit" || time.Since(start) > 5*time.Second {
		t.Fatalf("expected qw-1 killed with workspace_limit, got %v in %v", err, time.Since(start))
	}
	if _, err := s.End("qw-1", "failed", "workspace_limit"); err != nil {
		t.Fatal(err)
	}
	assertOverQuotaRecovery(t, s, scope)
}

func assertOverQuotaRecovery(t *testing.T, s *Service, scope Scope) {
	t.Helper()
	testBeginTurnCall(t, s, scope, "qw-exec", "b-qwe", 0, "exec_command", nil, "blocked-exec", 0)
	if _, err := s.StartExec(context.Background(), ExecStartRequest{CallID: "qw-exec", Command: "cmd /c echo no"}); Code(err) != "workspace_limit" {
		t.Fatalf("expected overQuota to block new exec_command, got %v", err)
	}
	if _, err := s.End("qw-exec", "failed", "workspace_limit"); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Register(Register{
		ID: "qw-grow", Batch: "b-qwg", Order: 0, Scope: scope, Tool: "write_file",
		Targets: []Target{{Path: "shrink.txt"}}, NewBytes: 64, InputFingerprint: "fp-qwg",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SealBatch(SealBatch{
		Batch: "b-qwg", Scope: scope,
		Items: []SealItem{{ID: "qw-grow", Tool: "write_file", Targets: []Target{{Path: "shrink.txt"}}, NewBytes: 64, Fingerprint: "fp-qwg"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Acquire(context.Background(), "qw-grow", "fp-qwg"); Code(err) != "workspace_limit" {
		t.Fatalf("expected overQuota to block positive-growth write Acquire, got %v", err)
	}

	// Shrinking overwrite (NewBytes == 0) is allowed even while overQuota is latched.
	testBeginTurnCall(t, s, scope, "qw-sh", "b-qwsh", 0, "write_file", []Target{{Path: "shrink.txt"}}, "", 0)
	if _, err := s.Write("qw-sh", "shrink.txt", []byte(""), false); err != nil {
		t.Fatalf("expected shrinking overwrite allowed during overQuota, got %v", err)
	}
	if _, err := s.End("qw-sh", "completed", ""); err != nil {
		t.Fatal(err)
	}

	testBeginTurnCall(t, s, scope, "qw-rm", "b-qwrm", 0, "apply_file_patch", []Target{{Path: "big_extra.txt", Remove: true}}, "", 0)
	if err := s.Remove("qw-rm", "big_extra.txt"); err != nil {
		t.Fatalf("expected Remove(big_extra.txt) allowed during overQuota, got %v", err)
	}
	if _, err := s.End("qw-rm", "completed", ""); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	stillOver := s.overQuota
	s.mu.Unlock()
	if stillOver {
		t.Fatal("expected overQuota cleared after removing big_extra.txt")
	}
	testBeginTurnCall(t, s, scope, "qw-w2", "b-qww2", 0, "write_file", []Target{{Path: "recovered.txt"}}, "", 16)
	if _, err := s.Write("qw-w2", "recovered.txt", []byte("after-clear"), false); err != nil {
		t.Fatalf("expected positive-growth write allowed after clearing quota, got %v", err)
	}
	if _, err := s.End("qw-w2", "completed", ""); err != nil {
		t.Fatal(err)
	}
	waitForReleaseTurnTrue(t, s, scope.Turn)

	scope2 := Scope{Conversation: scope.Conversation, Turn: "turn-fixture-0002", Policy: scope.Policy}
	if err := s.AcquireTurnScope(scope2); err != nil {
		t.Fatal(err)
	}
	testBeginTurnCall(t, s, scope2, "qw-ok", "b-qwok", 0, "exec_command", nil, "after-clear", 0)
	if res, err := s.StartExec(context.Background(), ExecStartRequest{CallID: "qw-ok", Command: "cmd /c echo ok"}); err != nil || res.Status != "completed" {
		t.Fatalf("expected exec_command allowed in next turn after clearing quota, got %+v err=%v", res, err)
	}
	if _, err := s.End("qw-ok", "completed", ""); err != nil {
		t.Fatal(err)
	}
	waitForReleaseTurnTrue(t, s, scope2.Turn)
}

func TestExecFourTierStopAndReleaseCleanupFailure(t *testing.T) {
	s, scope := testTurnService(t)
	for i := 0; i < 80; i++ {
		if err := os.WriteFile(filepath.Join(s.root, fmt.Sprintf("f%03d.txt", i)), []byte("needle line\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	testBeginTurnCall(t, s, scope, "srch-cancel", "b-sc", 0, "search_files", nil, "", 0)
	ctxCanceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	t0 := time.Now()
	if _, err := s.SearchWithCallContext(ctxCanceled, "srch-cancel", "", "needle", "", true, true); Code(err) != "cancelled" || time.Since(t0) > 200*time.Millisecond {
		t.Fatalf("expected immediate cancelled on SearchWithCallContext, got err=%v in %v", err, time.Since(t0))
	}
	if _, err := s.End("srch-cancel", "cancelled", "cancelled"); err != nil {
		t.Fatal(err)
	}

	testBeginTurnCall(t, s, scope, "fg-cancel", "b-fgc", 0, "exec_command", nil, "sleep", 0)
	fgErr := make(chan error, 1)
	go func() {
		_, err := s.StartExec(context.Background(), ExecStartRequest{
			CallID: "fg-cancel", Command: `powershell -NoProfile -Command "Start-Sleep -Seconds 20"`,
		})
		fgErr <- err
	}()
	time.Sleep(150 * time.Millisecond)
	t0 = time.Now()
	if err := s.CancelCall("fg-cancel", "cancelled"); err != nil {
		t.Fatal(err)
	}
	if err := <-fgErr; Code(err) != "cancelled" || time.Since(t0) > 2*time.Second {
		t.Fatalf("expected fg-cancel in <2s, got %v in %v", err, time.Since(t0))
	}
	if _, err := s.End("fg-cancel", "cancelled", "cancelled"); err != nil {
		t.Fatal(err)
	}

	markerFile := filepath.Join(s.root, "grandchild-alive.txt")
	bgCmd := `powershell -NoProfile -Command "$p = Start-Process -FilePath 'powershell.exe' -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 30; Set-Content grandchild-alive.txt yes' -PassThru; Start-Sleep -Seconds 30"`
	bgID := startDetachedScriptForTest(t, s, scope, "tree-bg", bgCmd, 50)

	if err := s.ReleaseTurn(scope.Turn, false); Code(err) != "cleanup_pending" {
		t.Fatalf("expected cleanup_pending on ReleaseTurn(turn, false), got %v", err)
	}
	if op, err := s.Operation(bgID); err != nil || op.State != "started" {
		t.Fatalf("ReleaseTurn(false) should not kill detached session, got %+v err=%v", op, err)
	}

	t0 = time.Now()
	s.CancelTurn(scope.Turn)
	waitForReleaseTurnTrue(t, s, scope.Turn)
	if time.Since(t0) > 2500*time.Millisecond {
		t.Fatalf("expected CancelTurn+ReleaseTurn in <2.5s, took %v", time.Since(t0))
	}
	if _, err := os.Stat(markerFile); !os.IsNotExist(err) {
		t.Fatal("grandchild survived CancelTurn!")
	}

	// Cleanup failure during ReleaseTurn(turn, true) releases s.turn AND sets s.blocked = true.
	s2, scope2 := testTurnService(t)
	s2.exec.mu.Lock()
	lockPath := filepath.Join(s2.exec.tempRoot, "locked.tmp")
	s2.exec.mu.Unlock()
	if err := os.WriteFile(lockPath, []byte("lock"), 0600); err != nil {
		t.Fatal(err)
	}
	lockedHandle, err := os.Open(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lockedHandle.Close()

	if err := s2.ReleaseTurn(scope2.Turn, true); err != nil {
		t.Fatalf("ReleaseTurn(true) with cleanup failure should still release turn, got %v", err)
	}
	_ = lockedHandle.Close()
	if s2.busyLocked() {
		t.Fatal("expected turn released even on cleanup failure")
	}
	if st := s2.Status(); st.Ready || st.Reason != "reconciliation_required" {
		t.Fatalf("expected blocked status after ReleaseTurn cleanup failure, got %+v", st)
	}
}

func TestKillExecSessionIDRequiresActiveCallAndBlockedGate(t *testing.T) {
	s, scope := testTurnService(t)
	defer func() {
		s.CancelTurn(scope.Turn)
		waitForReleaseTurnTrue(t, s, scope.Turn)
	}()

	bgCmd := `powershell -NoProfile -Command "Start-Sleep -Seconds 20"`
	sessionID := startDetachedScriptForTest(t, s, scope, "kill-auth-bg", bgCmd, 20)

	if _, err := s.KillExec(ExecKillRequest{CallID: "", SessionID: sessionID}); Code(err) != "invalid_call" {
		t.Fatalf("empty CallID KillExec = %v, want invalid_call", err)
	}
	testBeginTurnCall(t, s, scope, "wrong-read", "b-wr", 0, "read_file", []Target{{Path: "ok.txt"}}, "", 0)
	if _, err := s.KillExec(ExecKillRequest{CallID: "wrong-read", SessionID: sessionID}); Code(err) != "invalid_call" {
		t.Fatalf("mismatched tool KillExec = %v, want invalid_call", err)
	}
	_, _ = s.End("wrong-read", "completed", "")

	testBeginTurnCall(t, s, scope, "canceled-ctl", "b-cc", 0, "process_control", nil, "kill", 0)
	_ = s.CancelCall("canceled-ctl", "cancelled")
	if _, err := s.KillExec(ExecKillRequest{CallID: "canceled-ctl", SessionID: sessionID}); Code(err) != "cancelled" {
		t.Fatalf("cancelled CallID KillExec = %v, want cancelled", err)
	}
	_, _ = s.End("canceled-ctl", "cancelled", "cancelled")

	testBeginTurnCall(t, s, scope, "valid-ctl", "b-vc", 0, "process_control", nil, "kill", 0)
	s.mu.Lock()
	s.blocked = true
	s.mu.Unlock()
	if _, err := s.KillExec(ExecKillRequest{CallID: "valid-ctl", SessionID: sessionID}); Code(err) != "reconciliation_required" {
		t.Fatalf("blocked service KillExec = %v, want reconciliation_required", err)
	}
	s.mu.Lock()
	s.blocked = false
	s.mu.Unlock()

	if res, err := s.KillExec(ExecKillRequest{CallID: "valid-ctl", SessionID: sessionID}); err != nil || (res.Status != "cancelled" && res.Status != "failed") {
		t.Fatalf("authorized KillExec failed: res=%+v err=%v", res, err)
	}
	if _, err := s.End("valid-ctl", "completed", ""); err != nil {
		t.Fatal(err)
	}
}

func TestExecSessionLimitCountsActiveNotCumulative(t *testing.T) {
	s, scope := testTurnService(t)
	defer func() {
		s.CancelTurn(scope.Turn)
		waitForReleaseTurnTrue(t, s, scope.Turn)
	}()

	// Part A: More than MaxExecSessionsPerTurn sequential short commands in one turn must all succeed.
	for i := 0; i < MaxExecSessionsPerTurn+2; i++ {
		callID := fmt.Sprintf("seq-%d", i)
		testBeginTurnCall(t, s, scope, callID, "b-"+callID, 0, "exec_command", nil, "seq", 0)
		res, err := s.StartExec(context.Background(), ExecStartRequest{
			CallID: callID, Command: fmt.Sprintf(`Write-Output "seq-%d"`, i),
		})
		if err != nil {
			t.Fatalf("sequential StartExec #%d failed unexpectedly: %v", i, err)
		}
		if res.Status != "completed" || !strings.Contains(res.Output, fmt.Sprintf("seq-%d", i)) {
			t.Fatalf("sequential StartExec #%d unexpected result: %+v", i, res)
		}
		if _, err := s.End(callID, "completed", ""); err != nil {
			t.Fatal(err)
		}
	}

	// Part B: MaxExecSessionsPerTurn (8) concurrent active sessions must succeed; 9th must hit exec_session_limit.
	bgIDs := make([]string, 0, MaxExecSessionsPerTurn)
	for i := 0; i < MaxExecSessionsPerTurn; i++ {
		id := fmt.Sprintf("bg-slot-%d", i)
		bgIDs = append(bgIDs, startDetachedScriptForTest(t, s, scope, id, `Start-Sleep -Seconds 30`, 10))
	}
	testBeginTurnCall(t, s, scope, "bg-over", "b-bg-over", 0, "exec_command", nil, "overflow", 0)
	if _, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "bg-over", Command: `Write-Output "should-fail"`,
	}); Code(err) != "exec_session_limit" {
		t.Fatalf("9th concurrent StartExec = %v, want exec_session_limit", err)
	}
	if _, err := s.End("bg-over", "failed", "exec_session_limit"); err != nil {
		t.Fatal(err)
	}

	// Part C: Killing one background session must immediately free its slot for the next exec_command.
	testBeginTurnCall(t, s, scope, "kill-one", "b-kill-one", 0, "process_control", nil, "kill", 0)
	if res, err := s.KillExec(ExecKillRequest{CallID: "kill-one", SessionID: bgIDs[0]}); err != nil || (res.Status != "cancelled" && res.Status != "failed") {
		t.Fatalf("KillExec slot[0] failed: res=%+v err=%v", res, err)
	}
	if _, err := s.End("kill-one", "completed", ""); err != nil {
		t.Fatal(err)
	}

	testBeginTurnCall(t, s, scope, "reuse-slot", "b-reuse", 0, "exec_command", nil, "reuse", 0)
	res, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "reuse-slot", Command: `Write-Output "slot-reused"`,
	})
	if err != nil {
		t.Fatalf("StartExec after KillExec slot release failed: %v", err)
	}
	if res.Status != "completed" || !strings.Contains(res.Output, "slot-reused") {
		t.Fatalf("unexpected reuse-slot result: %+v", res)
	}
	if _, err := s.End("reuse-slot", "completed", ""); err != nil {
		t.Fatal(err)
	}
}
