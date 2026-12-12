//go:build windows

package workspace

import (
	"testing"
	"time"
)

func TestExecQuotaPreservesCompletedSession(t *testing.T) {
	s, scope := testTurnService(t)
	defer waitForReleaseTurnTrue(t, s, scope.Turn)
	first := startDetachedScriptForTest(t, s, scope, "earlier", "Start-Sleep -Milliseconds 200; Write-Output done", 0)
	deadline := time.Now().Add(6 * time.Second)
	for {
		op, err := s.Operation(first)
		if err == nil && op.Phase == PhaseTerminal {
			if op.State != "completed" {
				t.Fatalf("first session: %s %s", op.State, op.Detail)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("first session did not settle: %s err=%v", op.Phase, err)
		}
		time.Sleep(25 * time.Millisecond)
	}

	s.exec.mu.Lock()
	s.exec.testTempBytes = 512
	s.exec.mu.Unlock()
	testBeginTurnCall(t, s, scope, "later", "b-later", 0, "exec_command", nil, "script", 0)
	_, err := s.StartExec(t.Context(), ExecStartRequest{
		CallID: "later", Command: `[System.IO.File]::WriteAllBytes((Join-Path $env:TEMP 'bloat.bin'), (New-Object byte[] 2048)); Start-Sleep -Seconds 12`,
	})
	if Code(err) != "sandbox_temp_limit" {
		t.Fatalf("expected quota failure for later session, got %v", err)
	}
	if _, err := s.End("later", "failed", Code(err)); err != nil {
		t.Fatal(err)
	}

	testBeginTurnCall(t, s, scope, "check", "b-check", 0, "process_control", nil, "status", 0)
	for _, action := range []string{"status", "log"} {
		res, err := s.ControlExec(ExecControlRequest{CallID: "check", SessionID: first, Action: action})
		if err != nil || res.Status != "completed" || res.Reason != "" {
			t.Errorf("%s: status=%q reason=%q err=%v", action, res.Status, res.Reason, err)
		}
	}
	zero := 0
	res, err := s.PollExec(t.Context(), ExecPollRequest{CallID: "check", SessionID: first, WaitMs: &zero})
	if err != nil || res.Status != "completed" || res.Reason != "" {
		t.Errorf("poll: status=%q reason=%q err=%v", res.Status, res.Reason, err)
	}
	list, err := s.ControlExec(ExecControlRequest{CallID: "check", Action: "list"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range list.Sessions {
		if item.SessionID == first {
			found = true
			if item.Status != "completed" {
				t.Errorf("list: earlier session status=%q", item.Status)
			}
		}
	}
	if !found {
		t.Errorf("list omitted earlier session")
	}
	if _, err := s.End("check", "completed", ""); err != nil {
		t.Fatal(err)
	}
	if op, err := s.Operation(first); err != nil || op.State != "completed" {
		t.Errorf("activity after later stop: state=%q err=%v", op.State, err)
	}
}
