//go:build windows

package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testBeginTurnCall(t *testing.T, s *Service, scope Scope, id, batch string, order int, tool string, targets []Target, path string, newBytes int64) Operation {
	t.Helper()
	fp := "fp-" + id
	if _, err := s.Register(Register{
		ID: id, Batch: batch, Order: order, Scope: scope, Tool: tool,
		Targets: targets, Path: path, NewBytes: newBytes, InputFingerprint: fp,
	}); err != nil {
		t.Fatalf("Register(%s): %v", id, err)
	}
	if err := s.SealBatch(SealBatch{
		Batch: batch, Scope: scope,
		Items: []SealItem{{ID: id, Tool: tool, Targets: targets, Path: path, NewBytes: newBytes, Fingerprint: fp}},
	}); err != nil {
		t.Fatalf("SealBatch(%s): %v", id, err)
	}
	op, err := s.Acquire(context.Background(), id, fp)
	if err != nil {
		t.Fatalf("Acquire(%s): %v", id, err)
	}
	return op
}

func waitForReleaseTurnTrue(t *testing.T, s *Service, turn string) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if err := s.ReleaseTurn(turn, true); err == nil {
			return
		} else if Code(err) != "cleanup_pending" {
			t.Fatalf("unexpected ReleaseTurn error: %v", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for ReleaseTurn(%s, true)", turn)
}

func startDetachedScriptForTest(t *testing.T, s *Service, scope Scope, id, cmd string, yieldMs int) string {
	t.Helper()
	testBeginTurnCall(t, s, scope, id, "b-"+id, 0, "exec_command", nil, "script", 0)
	y := yieldMs
	res, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: id, Command: cmd, YieldMs: &y,
	})
	if err != nil || res.Status != "running" || res.SessionID == "" {
		t.Fatalf("StartExec detached(%s): %+v err=%v", id, res, err)
	}
	if op, err := s.Operation(res.SessionID); err != nil || op.State != "started" {
		t.Fatalf("expected persisted started op %s, got %+v err=%v", res.SessionID, op, err)
	}
	if _, err := s.End(id, "completed", ""); err != nil {
		t.Fatal(err)
	}
	return res.SessionID
}

func TestExecRoundTripAndPublishGenStaleRestore(t *testing.T) {
	s, scope := testTurnService(t)
	testBeginTurnCall(t, s, scope, "w-seed", "b-seed", 0, "write_file", []Target{{Path: "note.txt"}}, "", 64)
	if _, err := s.Write("w-seed", "note.txt", []byte("line1\n"), false); err != nil {
		t.Fatal(err)
	}
	wOp, err := s.End("w-seed", "completed", "")
	if err != nil || wOp.State != "completed" {
		t.Fatalf("End(w-seed): %+v err=%v", wOp, err)
	}

	s.mu.Lock()
	genBefore := s.publishGen
	s.mu.Unlock()

	testBeginTurnCall(t, s, scope, "ex-1", "b-ex1", 0, "exec_command", nil, "script", 0)
	cmd := `$b=[System.Text.Encoding]::GetEncoding(54936).GetBytes("中文测试-GBK` + "`n" + `"); ` +
		`[System.Console]::OpenStandardOutput().Write($b,0,$b.Length); ` +
		`Add-Content -LiteralPath 'note.txt' -Value 'line2-from-script' -Encoding UTF8; ` +
		`[System.IO.File]::WriteAllText((Join-Path $PWD 'created.txt'), 'hello-created', [System.Text.UTF8Encoding]::new($false))`
	res, err := s.StartExec(context.Background(), ExecStartRequest{CallID: "ex-1", Command: cmd})
	if err != nil {
		t.Fatalf("StartExec: %v", err)
	}
	if res.Status != "completed" || res.ExitCode != 0 || !strings.Contains(res.Output, "中文测试-GBK") {
		t.Fatalf("unexpected exec result: %+v", res)
	}
	if _, err := s.End("ex-1", "completed", ""); err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	genAfter := s.publishGen
	s.mu.Unlock()
	if genAfter <= genBefore {
		t.Fatalf("expected publishGen to advance (%d -> %d)", genBefore, genAfter)
	}
	if frag, err := s.Read("note.txt", "", 0); err != nil || !strings.Contains(string(frag.Data), "line2-from-script") {
		t.Fatalf("expected script append in note.txt, got %q err=%v", string(frag.Data), err)
	}
	if frag, err := s.Read("created.txt", "", 0); err != nil || string(frag.Data) != "hello-created" {
		t.Fatalf("expected created.txt, got %q err=%v", string(frag.Data), err)
	}
	waitForReleaseTurnTrue(t, s, scope.Turn)
	if _, err := s.Restore("rest-stale", Scope{Policy: scope.Policy}, wOp.ID, "note.txt", revision([]byte("line1\n"))); Code(err) != "revision_conflict" {
		t.Fatalf("expected revision_conflict on stale Restore after exec edit, got %v", err)
	}
}

func TestExecDACLFailureBlocksAndResolveRecovers(t *testing.T) {
	s, scope := testTurnService(t)
	origDACL := reinheritHandleDACL
	reinheritHandleDACL = func(*os.File) error { return errors.New("injected acl error") }
	defer func() { reinheritHandleDACL = origDACL }()

	testBeginTurnCall(t, s, scope, "w-acl", "b-acl", 0, "write_file", []Target{{Path: "acl.txt"}}, "", 32)
	if _, err := s.Write("w-acl", "acl.txt", []byte("blocked"), false); Code(err) != "acl_reinherit_failed" {
		t.Fatalf("expected acl_reinherit_failed, got %v", err)
	}
	opACL, endErr := s.End("w-acl", "failed", "acl_reinherit_failed")
	if endErr != nil || opACL.State != "unknown" {
		t.Fatalf("expected op state unknown on DACL failure, got %+v err=%v", opACL, endErr)
	}
	if st := s.Status(); st.Ready || st.Reason != "reconciliation_required" {
		t.Fatalf("expected blocked status after DACL failure, got %+v", st)
	}
	waitForReleaseTurnTrue(t, s, scope.Turn)
	if _, err := s.ResolveRequest("req-acl-1", "w-acl", "verified on disk"); err != nil {
		t.Fatalf("ResolveRequest failed: %v", err)
	}
	if st := s.Status(); !st.Ready {
		t.Fatalf("expected Ready after ResolveRequest, got %+v", st)
	}
}

func TestExecForegroundBatchSerialization(t *testing.T) {
	s, scope := testTurnService(t)
	if _, err := s.Register(Register{
		ID: "fb-write", Batch: "b-fg", Order: 0, Scope: scope, Tool: "write_file",
		Targets: []Target{{Path: "fg.txt"}}, NewBytes: 32, InputFingerprint: "fp-fb-write",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Register(Register{
		ID: "fb-exec", Batch: "b-fg", Order: 1, Scope: scope, Tool: "exec_command",
		Path: "cmd", InputFingerprint: "fp-fb-exec",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SealBatch(SealBatch{
		Batch: "b-fg", Scope: scope,
		Items: []SealItem{
			{ID: "fb-write", Tool: "write_file", Targets: []Target{{Path: "fg.txt"}}, NewBytes: 32, Fingerprint: "fp-fb-write"},
			{ID: "fb-exec", Tool: "exec_command", Path: "cmd", Fingerprint: "fp-fb-exec"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Acquire(context.Background(), "fb-write", "fp-fb-write"); err != nil {
		t.Fatal(err)
	}
	execGranted := make(chan error, 1)
	go func() {
		_, err := s.Acquire(context.Background(), "fb-exec", "fp-fb-exec")
		execGranted <- err
	}()
	select {
	case err := <-execGranted:
		t.Fatalf("fb-exec granted prematurely while fb-write held lock: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	if _, err := s.Write("fb-write", "fg.txt", []byte("written"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.End("fb-write", "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := <-execGranted; err != nil {
		t.Fatalf("fb-exec failed: %v", err)
	}
	if _, err := s.End("fb-exec", "completed", ""); err != nil {
		t.Fatal(err)
	}
	waitForReleaseTurnTrue(t, s, scope.Turn)
}

func TestExecUnsafeLinksDetectionAndSafeTraversal(t *testing.T) {
	s, scope := testTurnService(t, Mutation{Action: "write", Path: "sub/real.txt", Expected: MissingRevision, Content: "inside"})
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret-outside.txt"), []byte("SECRET-OUTSIDE"), 0600); err != nil {
		t.Fatal(err)
	}

	testBeginTurnCall(t, s, scope, "ex-link", "b-link", 0, "exec_command", nil, "mklink", 0)
	cmd := fmt.Sprintf(`cmd /c mklink /J junc "%s"`, outside)
	res, err := s.StartExec(context.Background(), ExecStartRequest{CallID: "ex-link", Command: cmd})
	if err != nil {
		t.Fatalf("StartExec mklink: %v", err)
	}
	if res.ExitCode != 0 || res.Warning != "unsafe_links_detected" {
		t.Fatalf("expected mklink junction + Warning=unsafe_links_detected, got %+v", res)
	}
	if _, err := s.End("ex-link", "completed", ""); err != nil {
		t.Fatal(err)
	}

	entries, err := s.ReadDirectory("")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Path == "junc" {
			t.Fatalf("ReadDirectory exposed reparse junction %+v", entry)
		}
	}
	testBeginTurnCall(t, s, scope, "srch-safe", "b-srch", 0, "search_files", nil, "", 0)
	srch, err := s.SearchWithCallContext(context.Background(), "srch-safe", "", "SECRET-OUTSIDE", "", true, true)
	if err != nil || len(srch.Items) != 0 {
		t.Fatalf("Search traversed outside via junction! items=%+v err=%v", srch.Items, err)
	}
	if _, err := s.End("srch-safe", "completed", ""); err != nil {
		t.Fatal(err)
	}
	waitForReleaseTurnTrue(t, s, scope.Turn)
	_ = os.Remove(filepath.Join(s.root, "junc"))
}

func TestGoExecFallbackRedactsInlineSecrets(t *testing.T) {
	s, scope := testTurnService(t)
	defer func() {
		s.CancelTurn(scope.Turn)
		waitForReleaseTurnTrue(t, s, scope.Turn)
	}()

	cmd := `Start-Sleep -Milliseconds 150; Write-Output "--token tok123 --api-key=sk-live -u alice:secret99 https://bob:pw88@example.com/hook"`
	testBeginTurnCall(t, s, scope, "redact-cmd", "b-redact", 0, "exec_command", nil, "", 0)
	y := 10
	res, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "redact-cmd", Command: cmd, YieldMs: &y,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.End("redact-cmd", "completed", ""); err != nil {
		t.Fatal(err)
	}
	if res.Status != "running" || res.SessionID == "" {
		t.Fatalf("expected detached running session, got %+v", res)
	}
	var op Operation
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		op, err = s.Operation(res.SessionID)
		if err == nil && op.State == "completed" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if err != nil || op.State != "completed" {
		t.Fatalf("expected detached operation completed, got op=%+v err=%v", op, err)
	}
	for _, secret := range []string{"tok123", "sk-live", "secret99", "pw88"} {
		if strings.Contains(op.Summary, secret) {
			t.Fatalf("secret %q leaked into Operation.Summary: %q", secret, op.Summary)
		}
	}
	for _, want := range []string{"--token [REDACTED]", "--api-key=[REDACTED]", "-u alice:[REDACTED]", "https://bob:[REDACTED]@example.com/hook"} {
		if !strings.Contains(op.Summary, want) {
			t.Fatalf("expected %q in redacted summary %q", want, op.Summary)
		}
	}
}

func TestExecSensitivePathDeniedPropagatesErrorCode(t *testing.T) {
	homeRoot := t.TempDir()
	rtDir := filepath.Join(homeRoot, "conversations", "rt-1")
	wsDir := filepath.Join(rtDir, "workspace")
	s, err := Open(wsDir, filepath.Join(rtDir, "file-versions"), "workspace-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Configure(true, "policy-one"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.RuntimeStopped() })
	s.SetHomeRoot(homeRoot)
	scope := Scope{Conversation: "conv-exec-err", Turn: "turn-exec-err", Policy: "policy-one"}
	if err := s.AcquireTurnScope(scope); err != nil {
		t.Fatal(err)
	}
	defer waitForReleaseTurnTrue(t, s, scope.Turn)

	denyCases := []struct {
		id   string
		req  ExecStartRequest
		want string
	}{
		{"deny-home", ExecStartRequest{CallID: "deny-home", Command: `Get-ChildItem "` + homeRoot + `"`}, "sensitive_path_denied"},
		{"deny-convs", ExecStartRequest{CallID: "deny-convs", Command: `Get-ChildItem "` + filepath.Join(homeRoot, "conversations") + `"`}, "sensitive_path_denied"},
		{"deny-env", ExecStartRequest{CallID: "deny-env", Command: `Write-Output "hi"`, Env: map[string]string{"NODE_OPTIONS": "--inspect"}}, "dangerous_env_denied"},
	}
	for _, tc := range denyCases {
		testBeginTurnCall(t, s, scope, tc.id, "b-"+tc.id, 0, "exec_command", nil, "script", 0)
		_, err := s.StartExec(context.Background(), tc.req)
		if got := Code(err); got != tc.want {
			t.Fatalf("%s: Code(err) = %q (%v), want %q", tc.id, got, err, tc.want)
		}
		_, _ = s.End(tc.id, "failed", tc.want)
	}

	okFile := filepath.Join(wsDir, "ok.txt")
	if err := os.WriteFile(okFile, []byte("ok-in-ws\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testBeginTurnCall(t, s, scope, "allow-ws-file", "b-allow", 0, "exec_command", nil, "script", 0)
	res, err := s.StartExec(context.Background(), ExecStartRequest{CallID: "allow-ws-file", Command: `Get-Content "` + okFile + `"`})
	if err != nil || res.Status != "completed" || !strings.Contains(res.Output, "ok-in-ws") {
		t.Fatalf("allow-ws-file: res=%+v err=%v", res, err)
	}
	if _, err := s.End("allow-ws-file", "completed", ""); err != nil {
		t.Fatal(err)
	}

	tSrv, err := Serve(s)
	if err != nil {
		t.Fatal(err)
	}
	defer tSrv.Close()
	testBeginTurnCall(t, s, scope, "http-deny", "b-http", 0, "exec_command", nil, "script", 0)
	body, _ := json.Marshal(map[string]any{"action": "exec/start", "id": "http-deny", "command": `Get-ChildItem "` + homeRoot + `"`})
	req, err := http.NewRequest(http.MethodPost, tSrv.URL, bytes.NewReader(body))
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
	var payload map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || payload["error"] != "sensitive_path_denied" {
		t.Fatalf("HTTP exec/start: status=%d payload=%+v", resp.StatusCode, payload)
	}
	_, _ = s.End("http-deny", "failed", payload["error"])
}
