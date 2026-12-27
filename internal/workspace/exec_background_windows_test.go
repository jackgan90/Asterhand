//go:build windows

package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
)

func assertConcurrentToolsDuringDetached(t *testing.T, s *Service, scope Scope, sessionID string) {
	t.Helper()
	testBeginTurnCall(t, s, scope, "bg-read", "b-ro", 0, "read_file", nil, "seed.txt", 0)
	if data, err := s.NativeRead("bg-read", "seed.txt"); err != nil || string(data) != "seed-body" {
		t.Fatalf("concurrent NativeRead failed: %q err=%v", string(data), err)
	}
	if _, err := s.End("bg-read", "completed", ""); err != nil {
		t.Fatal(err)
	}

	testBeginTurnCall(t, s, scope, "bg-search", "b-srch", 0, "search_files", nil, "", 0)
	if matches, err := s.SearchWithCallContext(context.Background(), "bg-search", "", "seed-body", "", true, true); err != nil || len(matches.Items) == 0 {
		t.Fatalf("concurrent SearchWithCallContext failed: %+v err=%v", matches, err)
	}
	if _, err := s.End("bg-search", "completed", ""); err != nil {
		t.Fatal(err)
	}

	testBeginTurnCall(t, s, scope, "bg-ctl", "b-ctl", 0, "process_control", nil, "list", 0)
	listed, err := s.ControlExec(ExecControlRequest{CallID: "bg-ctl", Action: "list"})
	if err != nil || len(listed.Sessions) != 1 || listed.Sessions[0].SessionID != sessionID {
		t.Fatalf("ControlExec(list): %+v err=%v", listed, err)
	}
	if stRes, err := s.ControlExec(ExecControlRequest{CallID: "bg-ctl", Action: "status", SessionID: sessionID}); err != nil || stRes.SessionID != sessionID {
		t.Fatalf("ControlExec(status): %+v err=%v", stRes, err)
	}
	if logRes, err := s.ControlExec(ExecControlRequest{CallID: "bg-ctl", Action: "log", SessionID: sessionID}); err != nil || logRes.SessionID != sessionID {
		t.Fatalf("ControlExec(log): %+v err=%v", logRes, err)
	}
	waitZero := 0
	if _, err := s.PollExec(context.Background(), ExecPollRequest{CallID: "bg-ctl", SessionID: sessionID, WaitMs: &waitZero}); err != nil {
		t.Fatalf("PollExec: %v", err)
	}
	if _, err := s.End("bg-ctl", "completed", ""); err != nil {
		t.Fatal(err)
	}

	testBeginTurnCall(t, s, scope, "ex-2", "b-ex2", 0, "exec_command", nil, "echo", 0)
	res2, err := s.StartExec(context.Background(), ExecStartRequest{CallID: "ex-2", Command: "cmd /c echo concurrent-exec"})
	if err != nil || res2.Status != "completed" || !strings.Contains(res2.Output, "concurrent-exec") {
		t.Fatalf("2nd concurrent exec_command failed: %+v err=%v", res2, err)
	}
	if _, err := s.End("ex-2", "completed", ""); err != nil {
		t.Fatal(err)
	}
}

func TestExecDetachedConcurrencyAndExecActiveBarrier(t *testing.T) {
	s, scope := testTurnService(t, Mutation{Action: "write", Path: "seed.txt", Expected: MissingRevision, Content: "seed-body"})
	sessionID := startDetachedScriptForTest(t, s, scope, "ex-bg", `Write-Output 'bg-started'; Start-Sleep -Milliseconds 1200; Write-Output 'bg-done'`, 80)

	assertConcurrentToolsDuringDetached(t, s, scope, sessionID)

	if _, err := s.Register(Register{
		ID: "w-barrier", Batch: "b-wb", Order: 0, Scope: scope, Tool: "write_file",
		Targets: []Target{{Path: "after-bg.txt"}}, NewBytes: 16, InputFingerprint: "fp-wb",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SealBatch(SealBatch{
		Batch: "b-wb", Scope: scope,
		Items: []SealItem{{ID: "w-barrier", Tool: "write_file", Targets: []Target{{Path: "after-bg.txt"}}, NewBytes: 16, Fingerprint: "fp-wb"}},
	}); err != nil {
		t.Fatal(err)
	}
	wbDone := make(chan error, 1)
	go func() {
		_, err := s.Acquire(context.Background(), "w-barrier", "fp-wb")
		wbDone <- err
	}()
	deadline := time.Now().Add(1000 * time.Millisecond)
	sawExecActive := false
	for time.Now().Before(deadline) {
		if op, err := s.Operation("w-barrier"); err == nil && op.WaitReason == "exec_active" {
			sawExecActive = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawExecActive {
		t.Fatal("expected w-barrier waitReason=exec_active while detached exec running")
	}
	if err := <-wbDone; err != nil {
		t.Fatalf("w-barrier Begin failed after bg exec exited: %v", err)
	}
	if _, err := s.Write("w-barrier", "after-bg.txt", []byte("unblocked"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.End("w-barrier", "completed", ""); err != nil {
		t.Fatal(err)
	}
	waitForReleaseTurnTrue(t, s, scope.Turn)
}

// Observe the process and journal independently. PollExec and ControlExec can
// release a process slot themselves, which would mask a broken exit watcher.
func waitUnpolledExecCompleted(t *testing.T, s *Service, sessionID string, settle time.Duration) {
	t.Helper()
	proc := s.exec.SessionProcess(sessionID)
	if proc == nil {
		t.Fatalf("missing process for detached session %q", sessionID)
	}
	select {
	case <-proc.Done():
	case <-time.After(30 * time.Second):
		diag, err := sandbox.InspectWindowsSession(proc)
		t.Fatalf("detached session %s did not finish in 30s: %+v inspectErr=%v", sessionID, diag, err)
	}
	if info := proc.ExitInfo(); !info.Exited || info.ExitCode != 0 || info.Reason != "" {
		diag, err := sandbox.InspectWindowsSession(proc)
		t.Fatalf("detached process %s failed: %+v diagnostics=%+v inspectErr=%v", sessionID, info, diag, err)
	}
	deadline := time.Now().Add(settle)
	for {
		op, err := s.Operation(sessionID)
		if err == nil && op.Phase == PhaseTerminal && op.State == "completed" {
			return
		}
		if err != nil || op.Phase == PhaseTerminal || time.Now().After(deadline) {
			diag, inspectErr := sandbox.InspectWindowsSession(proc)
			t.Fatalf("expected completed journal entry after %s exited: phase=%s state=%s err=%v diagnostics=%+v inspectErr=%v", sessionID, op.Phase, op.State, err, diag, inspectErr)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestExecDetachedUnpolledCrashAndRuntimeStopped(t *testing.T) {
	s, scope := testTurnService(t)
	sessionID := startDetachedScriptForTest(t, s, scope, "ex-u", `Start-Sleep -Milliseconds 250; Write-Output 'done-unpolled'`, 50)
	waitUnpolledExecCompleted(t, s, sessionID, 5*time.Second)
	assertDetachedMarker(t, s, sessionID, "done-unpolled")
	acts, _ := s.Activities("", scope.Turn, 0)
	foundAct := false
	for _, a := range acts {
		if a.ID == sessionID && a.State == "completed" {
			foundAct = true
		}
	}
	if !foundAct {
		t.Fatalf("expected detached session %s in Activities, got %+v", sessionID, acts)
	}
	waitForReleaseTurnTrue(t, s, scope.Turn)
	s.mu.Lock()
	resBytes := s.reservedActivityBytes
	s.mu.Unlock()
	if resBytes != 0 {
		t.Fatalf("expected reservedActivityBytes == 0 after detached exit, got %d", resBytes)
	}

	// Open() recovery from persisted "started" es_*.json -> "unknown" + s.blocked = true.
	crashOp := Operation{
		ID: "es_crashtest01", Scope: Scope{Conversation: "c-crash", Turn: "t-crash", Policy: scope.Policy},
		Tool: "exec_command", Summary: "crashed background script", Fingerprint: "exec:es_crashtest01",
		Sequence: 999, Started: time.Now().UTC(), State: "started", Phase: PhaseRunning, Changes: []Change{},
	}
	raw, _ := json.Marshal(crashOp)
	if err := os.WriteFile(filepath.Join(s.journal, crashOp.ID+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.root, s.journal, s.id)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Configure(true, scope.Policy); err != nil {
		t.Fatal(err)
	}
	if op, err := reopened.Operation(crashOp.ID); err != nil || op.State != "unknown" {
		t.Fatalf("expected Open to mark started es_* unknown, got %+v err=%v", op, err)
	}
	if st := reopened.Status(); st.Ready || st.Reason != "reconciliation_required" {
		t.Fatalf("expected blocked after crash Open, got %+v", st)
	}
	if _, err := reopened.ResolveRequest("req-crash-1", crashOp.ID, "verified no side effects"); err != nil {
		t.Fatalf("ResolveRequest: %v", err)
	}
	if !reopened.Status().Ready {
		t.Fatalf("expected Ready after ResolveRequest, got %+v", reopened.Status())
	}

	// RuntimeStopped() with empty callsByID while detached es_* runs -> "unknown" + s.blocked = true.
	s2, scope2 := testTurnService(t)
	rtID := startDetachedScriptForTest(t, s2, scope2, "ex-rt", `Start-Sleep -Seconds 30`, 50)
	s2.mu.Lock()
	activeCalls := len(s2.callsByID)
	s2.mu.Unlock()
	if activeCalls != 0 {
		t.Fatalf("expected callsByID empty before RuntimeStopped, got %d", activeCalls)
	}
	if err := s2.RuntimeStopped(); err != nil {
		t.Fatalf("RuntimeStopped: %v", err)
	}
	if op, err := s2.Operation(rtID); err != nil || op.State != "unknown" {
		t.Fatalf("expected detached session marked unknown after RuntimeStopped, got %+v err=%v", op, err)
	}
	if st := s2.Status(); st.Ready || st.Reason != "reconciliation_required" {
		t.Fatalf("expected blocked after RuntimeStopped on detached session, got %+v", st)
	}
}

func assertDetachedMarker(t *testing.T, s *Service, sessionID, marker string) {
	t.Helper()
	proc := s.exec.SessionProcess(sessionID)
	if proc == nil || !strings.Contains(proc.OutputSnapshot(0, 1024).Output, marker) {
		t.Fatalf("session %s did not emit %q before exit", sessionID, marker)
	}
}

func TestDetachedExitCleansSandboxTempBeforeTurnRelease(t *testing.T) {
	s, scope := testTurnService(t)
	defer func() {
		s.CancelTurn(scope.Turn)
		waitForReleaseTurnTrue(t, s, scope.Turn)
	}()

	cmd := `$file = Join-Path $env:TEMP 'bg-junk.tmp'
Set-Content -LiteralPath $file -Value 'temp-data' -ErrorAction Stop
if ((Get-Content -LiteralPath $file -ErrorAction Stop) -ne 'temp-data') { exit 2 }
Start-Sleep -Milliseconds 150
Write-Output 'bg-done'`
	sessionID := startDetachedScriptForTest(t, s, scope, "bg-temp-clean", cmd, 10)
	waitUnpolledExecCompleted(t, s, sessionID, 8*time.Second)
	assertDetachedMarker(t, s, sessionID, "bg-done")
	tmpDir := s.exec.TempRoot()
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("ReadDir(tempRoot): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected sandbox-temp cleaned when sole detached session exited, found %d entries", len(entries))
	}
}

func TestExecDetachedSurvivesHTTPStartRequestEnd(t *testing.T) {
	s, scope := testTurnService(t)
	defer waitForReleaseTurnTrue(t, s, scope.Turn)
	tSrv, err := Serve(s)
	if err != nil {
		t.Fatal(err)
	}
	defer tSrv.Close()

	postExecJSON := func(payload map[string]any) ExecResult {
		t.Helper()
		raw, _ := json.Marshal(payload)
		req, err := http.NewRequest(http.MethodPost, tSrv.URL, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tSrv.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Value ExecResult `json:"value"`
			Error string     `json:"error"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK || out.Error != "" {
			t.Fatalf("HTTP %v: status=%d err=%q", payload["action"], resp.StatusCode, out.Error)
		}
		return out.Value
	}

	verifyDetach := func(tag string, yieldMs int, cmd, wantOut string) {
		startID := "http-bg-" + tag
		testBeginTurnCall(t, s, scope, startID, "b-"+startID, 0, "exec_command", nil, "script", 0)
		started := postExecJSON(map[string]any{"action": "exec/start", "id": startID, "yield_ms": yieldMs, "command": cmd})
		if started.Status != "running" || started.SessionID == "" {
			t.Fatalf("%s start: %+v", tag, started)
		}
		if _, err := s.End(startID, "completed", ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		var polled ExecResult
		var outBuf strings.Builder
		for attempt := 0; attempt < 5; attempt++ {
			pollID := fmt.Sprintf("http-poll-%s-%d", tag, attempt)
			testBeginTurnCall(t, s, scope, pollID, "b-"+pollID, 0, "process_control", nil, "process", 0)
			polled = postExecJSON(map[string]any{"action": "exec/poll", "id": pollID, "session_id": started.SessionID, "wait_ms": 5000})
			outBuf.WriteString(polled.Output)
			if _, err := s.End(pollID, "completed", ""); err != nil {
				t.Fatal(err)
			}
			if polled.Status != "running" {
				break
			}
		}
		if polled.Status != "completed" || !strings.Contains(outBuf.String(), wantOut) {
			t.Fatalf("%s poll: %+v out=%q", tag, polled, outBuf.String())
		}
	}

	verifyDetach("zero", 0, "Start-Sleep -Milliseconds 300; Set-Content -LiteralPath bg0.txt -Value 'bg0-ok'; Write-Output 'bg0-done'", "bg0-done")
	if data, err := os.ReadFile(filepath.Join(s.Root(), "bg0.txt")); err != nil || !strings.Contains(string(data), "bg0-ok") {
		t.Fatalf("Case A bg0.txt: %q err=%v", data, err)
	}
	verifyDetach("yield", 80, "Start-Sleep -Milliseconds 350; Write-Output 'yield-done'", "yield-done")

	testBeginTurnCall(t, s, scope, "fg-ctx-cancel", "b-fg-cancel", 0, "exec_command", nil, "script", 0)
	fgCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if _, err = s.StartExec(fgCtx, ExecStartRequest{CallID: "fg-ctx-cancel", Command: "Start-Sleep -Seconds 10"}); Code(err) != "cancelled" {
		t.Fatalf("Case C cancel: got err=%v (code=%q), want cancelled", err, Code(err))
	}
	_, _ = s.End("fg-ctx-cancel", "cancelled", "cancelled")
}
