//go:build windows

package contexts

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestCodexFileSwapAndSessionMetaReverify(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "repo-swap")
	otherWS := filepath.Join(t.TempDir(), "other-ws")
	_ = os.MkdirAll(ws, 0700)
	_ = os.MkdirAll(otherWS, 0700)
	dayDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "01")
	_ = os.MkdirAll(dayDir, 0700)

	origPath := filepath.Join(dayDir, "rollout-2026-12-01T00-00-00-tid_swap.jsonl")
	origBody := strings.Join([]string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "tid_swap", "cwd": ws, "history_mode": "paginated"}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "hello"}}}}}),
	}, "\n") + "\n"
	if err := os.WriteFile(origPath, []byte(origBody), 0600); err != nil {
		t.Fatal(err)
	}
	sessionsRoot := filepath.Join(home, ".codex", "sessions")
	rel := filepath.Join("2026", "12", "01", "rollout-2026-12-01T00-00-00-tid_swap.jsonl")
	meta, ok, err := readCodexSegmentHeader(sessionsRoot, rel, filepath.Base(rel))
	if err != nil || !ok {
		t.Fatalf("readCodexSegmentHeader failed: ok=%v err=%v", ok, err)
	}

	// Replace file on disk with a new file pointing to a different workspace!
	if err := os.Remove(origPath); err != nil {
		t.Fatal(err)
	}
	swappedBody := strings.Join([]string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "tid_swap", "cwd": otherWS, "history_mode": "paginated"}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "CROSS_WS_LEAK"}}}}}),
	}, "\n") + "\n"
	if err := os.WriteFile(origPath, []byte(swappedBody), 0600); err != nil {
		t.Fatal(err)
	}

	raw := RawConversation{SourceHarness: harnesses.HarnessCodex, WorkspaceRoot: ws}
	st := &codexParseState{raw: &raw}
	err = parseCodexSegment(context.Background(), sessionsRoot, ws, codexChainStep{meta: meta, isLeaf: true}, "", st)
	if err == nil {
		t.Fatal("expected parseCodexSegment to reject swapped file / mismatched cwd")
	}
	// Either file-identity change (source_lineage_incomplete) or re-verified cwd mismatch must reject!
	var code string
	if ae, ok := err.(interface{ Error() string }); ok {
		code = ae.Error()
	}
	if !strings.Contains(code, "source_lineage_incomplete") && !strings.Contains(code, "context_workspace_mismatch") {
		t.Fatalf("expected source_lineage_incomplete or context_workspace_mismatch, got %v", err)
	}
}

func TestClaudeMainChainCwdOwnershipAndSidechainIsolation(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "claude-main-ws")
	otherWS := filepath.Join(t.TempDir(), "claude-other-ws")
	_ = os.MkdirAll(ws, 0700)
	_ = os.MkdirAll(otherWS, 0700)
	projDir := filepath.Join(home, ".claude", "projects", encodeClaudeProjectDir(ws))
	_ = os.MkdirAll(projDir, 0700)

	// 1. First record is a sidechain with a DIFFERENT cwd; main chain has matching ws -> MUST SUCCEED!
	linesOK := []string{
		mustJSON(map[string]any{"type": "user", "uuid": "side1", "isSidechain": true, "cwd": otherWS, "message": map[string]any{"role": "user", "content": "SIDECHAIN_NOISE"}}),
		mustJSON(map[string]any{"type": "user", "uuid": "u1", "cwd": ws, "message": map[string]any{"role": "user", "content": "MAIN_USER_OK"}}),
		mustJSON(map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "cwd": ws, "message": map[string]any{"role": "assistant", "content": "MAIN_ASSISTANT_OK"}}),
		mustJSON(map[string]any{"type": "last-prompt", "leafUuid": "a1"}),
	}
	_ = os.WriteFile(filepath.Join(projDir, "sess-sidechain-ok.jsonl"), []byte(strings.Join(linesOK, "\n")+"\n"), 0600)
	snap, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessClaudeCode, SessionID: "sess-sidechain-ok", WorkspaceRoot: ws, UserHome: home,
	})
	if err != nil {
		t.Fatalf("expected valid main chain despite different sidechain cwd, got %v", err)
	}
	if !strings.Contains(snap.XMLBody, "MAIN_USER_OK") || strings.Contains(snap.XMLBody, "SIDECHAIN_NOISE") {
		t.Fatalf("unexpected extracted content: %s", snap.XMLBody)
	}

	// 2. First record is sidechain with MATCHING ws, but main chain node has DIFFERENT cwd -> MUST REJECT!
	linesBad := []string{
		mustJSON(map[string]any{"type": "user", "uuid": "side1", "isSidechain": true, "cwd": ws, "message": map[string]any{"role": "user", "content": "SIDECHAIN_DECOY"}}),
		mustJSON(map[string]any{"type": "user", "uuid": "u1", "cwd": otherWS, "message": map[string]any{"role": "user", "content": "WRONG_WS_MAIN"}}),
		mustJSON(map[string]any{"type": "last-prompt", "leafUuid": "u1"}),
	}
	_ = os.WriteFile(filepath.Join(projDir, "sess-main-bad.jsonl"), []byte(strings.Join(linesBad, "\n")+"\n"), 0600)
	_, err = Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessClaudeCode, SessionID: "sess-main-bad", WorkspaceRoot: ws, UserHome: home,
	})
	assertErrCode(t, err, "context_workspace_mismatch")
}

func TestCodexLegacyRollbackClearsPlanAndCompactionAndStrictOrdinal(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "codex-rb-ws")
	_ = os.MkdirAll(ws, 0700)
	dayDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "01")
	_ = os.MkdirAll(dayDir, 0700)

	// Legacy non-paginated rollout: Turn 1 kept, Turn 2 (message + update_plan + compacted summary) rolled back!
	legacy := []string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "tid_legacy_rb", "cwd": ws}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "KEEP_TURN_1"}}}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": "KEEP_REPLY_1"}}}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "ROLLED_BACK_TURN_2"}}}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call", "name": "update_plan", "arguments": `{"explanation":"ROLLED_BACK_PLAN","plan":[{"step":"secret step","status":"in_progress"}]}`}}),
		mustJSON(map[string]any{"type": "compacted", "payload": map[string]any{"message": "ROLLED_BACK_SUMMARY"}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "thread_rolled_back", "num_turns": 1}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "NEW_TURN_2"}}}}),
	}
	_ = os.WriteFile(filepath.Join(dayDir, "rollout-2026-12-01T00-00-00-tid_legacy_rb.jsonl"), []byte(strings.Join(legacy, "\n")+"\n"), 0600)

	snap, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessCodex, SessionID: "tid_legacy_rb", WorkspaceRoot: ws, UserHome: home,
	})
	if err != nil {
		t.Fatalf("legacy rollback extract failed: %v", err)
	}
	if !strings.Contains(snap.XMLBody, "KEEP_TURN_1") || !strings.Contains(snap.XMLBody, "NEW_TURN_2") {
		t.Fatalf("expected kept turns in XML: %s", snap.XMLBody)
	}
	for _, leaked := range []string{"ROLLED_BACK_TURN_2", "ROLLED_BACK_PLAN", "ROLLED_BACK_SUMMARY"} {
		if strings.Contains(snap.XMLBody, leaked) {
			t.Fatalf("rolled-back content %q leaked into XML:\n%s", leaked, snap.XMLBody)
		}
	}
	if snap.CompactionMode != CompactionNone || snap.SourceWindows != 1 {
		t.Fatalf("expected compaction mode/windows rolled back to none/1, got %s/%d", snap.CompactionMode, snap.SourceWindows)
	}

	// Strict history_base ordinal check: missing or under-counted end_ordinal_exclusive MUST fail!
	parentBody := mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "tid_ord_p", "cwd": ws, "history_mode": "paginated"}}) + "\n" +
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "P1"}}}}}) + "\n"
	_ = os.WriteFile(filepath.Join(dayDir, "rollout-2026-12-01T00-01-00-tid_ord_p.jsonl"), []byte(parentBody), 0600)
	childBadOrd := mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{
		"id": "tid_ord_c", "cwd": ws, "history_mode": "paginated",
		"history_base": map[string]any{"thread_id": "tid_ord_p", "end_ordinal_exclusive": 5, "end_byte_offset": int64(len(parentBody))},
	}}) + "\n"
	_ = os.WriteFile(filepath.Join(dayDir, "rollout-2026-12-01T00-02-00-tid_ord_c.jsonl"), []byte(childBadOrd), 0600)
	_, err = Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessCodex, SessionID: "tid_ord_c", WorkspaceRoot: ws, UserHome: home,
	})
	assertErrCode(t, err, "source_lineage_incomplete")
}

func TestClaudeInvalidExplicitLeafAndCompactBoundaryLogicalParent(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "claude-branch-ws")
	_ = os.MkdirAll(ws, 0700)
	projDir := filepath.Join(home, ".claude", "projects", encodeClaudeProjectDir(ws))
	_ = os.MkdirAll(projDir, 0700)

	// 1. Missing explicit last-prompt.leafUuid must FAIL CLOSED (no fallback to unique leaf!).
	missingLeaf := []string{
		mustJSON(map[string]any{"type": "user", "uuid": "u1", "cwd": ws, "message": map[string]any{"role": "user", "content": "ONLY_NODE"}}),
		mustJSON(map[string]any{"type": "last-prompt", "leafUuid": "missing_uuid_xyz"}),
	}
	_ = os.WriteFile(filepath.Join(projDir, "sess-missing-leaf.jsonl"), []byte(strings.Join(missingLeaf, "\n")+"\n"), 0600)
	_, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessClaudeCode, SessionID: "sess-missing-leaf", WorkspaceRoot: ws, UserHome: home,
	})
	assertErrCode(t, err, "source_branch_ambiguous")

	// 2. compact_boundary with BOTH parentUuid (wrong) and logicalParentUuid (correct) MUST prefer logicalParentUuid!
	bothParents := []string{
		mustJSON(map[string]any{"type": "user", "uuid": "u_real", "cwd": ws, "message": map[string]any{"role": "user", "content": "REAL_LOGICAL_PARENT"}}),
		mustJSON(map[string]any{"type": "user", "uuid": "u_phys", "cwd": ws, "message": map[string]any{"role": "user", "content": "WRONG_PHYSICAL_PARENT"}}),
		mustJSON(map[string]any{"type": "system", "subtype": "compact_boundary", "uuid": "cb1", "parentUuid": "u_phys", "logicalParentUuid": "u_real", "cwd": ws}),
		mustJSON(map[string]any{"type": "user", "uuid": "u_after", "parentUuid": "cb1", "cwd": ws, "message": map[string]any{"role": "user", "content": "AFTER_COMPACT"}}),
		mustJSON(map[string]any{"type": "last-prompt", "leafUuid": "u_after"}),
	}
	_ = os.WriteFile(filepath.Join(projDir, "sess-logical-parent.jsonl"), []byte(strings.Join(bothParents, "\n")+"\n"), 0600)
	snap, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessClaudeCode, SessionID: "sess-logical-parent", WorkspaceRoot: ws, UserHome: home,
	})
	if err != nil {
		t.Fatalf("compact_boundary logicalParentUuid extract failed: %v", err)
	}
	if !strings.Contains(snap.XMLBody, "REAL_LOGICAL_PARENT") || !strings.Contains(snap.XMLBody, "AFTER_COMPACT") {
		t.Fatalf("missing expected logical parent history: %s", snap.XMLBody)
	}
	if strings.Contains(snap.XMLBody, "WRONG_PHYSICAL_PARENT") {
		t.Fatalf("followed parentUuid instead of logicalParentUuid on compact_boundary: %s", snap.XMLBody)
	}
}

func TestCodexToolRedactionBeforeTruncationAndTruncatedPEM(t *testing.T) {
	// Long exec_command containing a PEM private key whose END footer is past byte 140.
	pemBody := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("MIIEvAIBADANBgkqhkiG9w0BAQEFAASCBKY", 6) + "\n-----END PRIVATE KEY-----"
	args := mustJSON(map[string]any{"cmd": "echo deploy && printf '" + pemBody + "'"})
	sum := summarizeCodexTool("exec_command", args)
	if strings.Contains(sum, "BEGIN PRIVATE KEY") || strings.Contains(sum, "MIIEvAIBADAN") {
		t.Fatalf("PEM key leaked into truncated exec_command summary: %q", sum)
	}
	if !strings.Contains(sum, "[REDACTED:pem_private_key]") {
		t.Fatalf("expected redacted marker in summary, got %q", sum)
	}

	// apply_patch must only expose file paths, never diff body secrets.
	patch := "*** Begin Patch\n*** Update File: internal/auth/key.go\n@@\n+const s = \"sk-ant-secretvalue123456789012345\"\n*** End Patch"
	pSum := summarizeCodexTool("apply_patch", patch)
	if pSum != "apply_patch(internal/auth/key.go)" {
		t.Fatalf("unexpected apply_patch summary: %q", pSum)
	}

	// Defense-in-depth: truncated/unterminated PEM private key is still redacted.
	truncPEM := "prefix -----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIPARTIALKEYMATERIALWITHOUTEND"
	red := RedactText(truncPEM)
	if strings.Contains(red, "BEGIN EC PRIVATE KEY") || strings.Contains(red, "MHcCAQEEI") {
		t.Fatalf("truncated PEM leaked: %q", red)
	}
	if red != "prefix [REDACTED:pem_private_key]" {
		t.Fatalf("unexpected truncated PEM redaction: %q", red)
	}
}

func TestContextTimeoutCancellationDuringFreezeAndRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := FreezeConversationContext(ctx, RawConversation{
		SourceHarness: harnesses.HarnessCodex,
		Turns:         []TurnEntry{{Role: "user", Text: "hello"}},
	}, DefaultMaxBytes)
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled from FreezeConversationContext, got %v", err)
	}
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func TestReadJSONLLinesStrictTotalBudgetNoOvershoot(t *testing.T) {
	// First line is 8 bytes; second line is 256 KiB; total cap is 1024 bytes.
	// budgetReader must cap actual raw reads from the underlying io.Reader to <= 1025 bytes (1024 + 1 probe byte).
	big := "{\"a\":1}\n" + strings.Repeat("x", 256<<10) + "\n"
	cr := &countingReader{r: strings.NewReader(big)}
	lines := 0
	readN, err := readJSONLLines(context.Background(), cr, MaxReadLineBytes, 1024, true, func(line []byte, _, _ int64) error {
		lines++
		return nil
	})
	assertErrCode(t, err, "source_lineage_incomplete")
	if lines != 1 {
		t.Fatalf("expected exactly 1 line before budget error, got %d", lines)
	}
	if cr.n > 1025 || readN != cr.n {
		t.Fatalf("underlying reader overshot strict budget: raw=%d reported=%d (max allowed 1025)", cr.n, readN)
	}

	// Exact fit (1024 bytes ending with newline) succeeds cleanly without false overflow.
	exact := strings.Repeat("a", 1023) + "\n"
	crExact := &countingReader{r: strings.NewReader(exact)}
	readExact, err := readJSONLLines(context.Background(), crExact, MaxReadLineBytes, 1024, false, func(line []byte, _, _ int64) error {
		return nil
	})
	if err != nil || readExact != 1024 || crExact.n != 1024 {
		t.Fatalf("exact budget fit failed: read=%d raw=%d err=%v", readExact, crExact.n, err)
	}
}

func TestCodexLegacyRollbackImageUserTurnAndEmptyHistoryBase(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "repo-rb")
	_ = os.MkdirAll(ws, 0700)
	dayDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "01")
	_ = os.MkdirAll(dayDir, 0700)

	// 1. Legacy rollout: text user turn 1 -> image-only user turn 2 (zero text) + shell tool call + plan + compaction -> rollback 1 turn.
	p1 := filepath.Join(dayDir, "rollout-2026-12-01T00-00-00-tid_img_rb.jsonl")
	body1 := strings.Join([]string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "tid_img_rb", "cwd": ws}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "KEEP_TURN_1"}}}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": "KEEP_ANS_1"}}}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_image", "image_url": "data:image/png;base64,AAAA"}}}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call", "name": "shell_command", "arguments": `{"cmd":"echo ROLLBACK_SHELL_TOOL_DO_NOT_KEEP"}`}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call", "name": "update_plan", "arguments": `{"explanation":"ROLLBACK_PLAN_DO_NOT_KEEP","plan":[{"step":"ghost","status":"pending"}]}`}}),
		mustJSON(map[string]any{"type": "compacted", "payload": map[string]any{"message": "ROLLBACK_SUMMARY_DO_NOT_KEEP"}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": "ROLLBACK_ANS_2"}}}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "thread_rolled_back", "num_turns": 1}}),
	}, "\n") + "\n"
	if err := os.WriteFile(p1, []byte(body1), 0600); err != nil {
		t.Fatal(err)
	}
	fs, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessCodex,
		SessionID:     "tid_img_rb",
		WorkspaceRoot: ws,
		MaxBytes:      16 << 10,
		UserHome:      home,
	})
	if err != nil {
		t.Fatalf("Extract image-turn rollback failed: %v", err)
	}
	if !strings.Contains(fs.XMLBody, "KEEP_TURN_1") || !strings.Contains(fs.XMLBody, "KEEP_ANS_1") {
		t.Fatalf("rollback incorrectly removed turn 1: %s", fs.XMLBody)
	}
	for _, forbidden := range []string{"ROLLBACK_SHELL_TOOL_DO_NOT_KEEP", "ROLLBACK_PLAN_DO_NOT_KEEP", "ROLLBACK_SUMMARY_DO_NOT_KEEP", "ROLLBACK_ANS_2"} {
		if strings.Contains(fs.XMLBody, forbidden) {
			t.Fatalf("rollback leaked %s from image-only user turn: %s", forbidden, fs.XMLBody)
		}
	}
	if fs.CompactionMode != CompactionNone || fs.SourceWindows != 1 {
		t.Fatalf("rollback failed to restore compaction/window state: mode=%s windows=%d", fs.CompactionMode, fs.SourceWindows)
	}

	// 2. Non-nil history_base with empty thread_id must fail closed (source_lineage_incomplete).
	p2 := filepath.Join(dayDir, "rollout-2026-12-01T00-00-01-tid_empty_base.jsonl")
	body2 := strings.Join([]string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{
			"id":           "tid_empty_base",
			"cwd":          ws,
			"history_mode": "paginated",
			"history_base": map[string]any{"thread_id": "", "end_ordinal_exclusive": 0, "end_byte_offset": 0},
		}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "orphan"}}}}}),
	}, "\n") + "\n"
	if err := os.WriteFile(p2, []byte(body2), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessCodex,
		SessionID:     "tid_empty_base",
		WorkspaceRoot: ws,
		MaxBytes:      16 << 10,
		UserHome:      home,
	})
	assertErrCode(t, err, "source_lineage_incomplete")
}

func TestCodexSummarizeToolStrictAllowlistNoRawFallback(t *testing.T) {
	cases := []struct {
		name string
		args string
		want string
	}{
		{"update_plan", "not-json SECRET_RAW_DO_NOT_LEAK", "update_plan"},
		{"update_plan", `{"secret":"SECRET_RAW_DO_NOT_LEAK"}`, "update_plan"},
		{"shell_command", `{"env":{"TOKEN":"SECRET_RAW_DO_NOT_LEAK"}}`, "shell_command"},
		{"exec_command", "malformed SECRET_RAW_DO_NOT_LEAK", "exec_command"},
		{"apply_patch", `{"extra":"*** Add File: SECRET_RAW_DO_NOT_LEAK"}`, "apply_patch"},
		{"apply_patch", " *** Update File: SECRET_RAW_DO_NOT_LEAK\n", "apply_patch"},
		{"apply_patch", "*** Begin Patch\n*** Update File: SECRET_RAW_DO_NOT_LEAK\n", "apply_patch"},
		{"apply_patch", "*** Begin Patch\n*** Begin Patch\n*** Update File: SECRET_RAW_DO_NOT_LEAK\n*** End Patch\n", "apply_patch"},
		{"apply_patch", "*** Begin Patch\n*** Update File: a.go\n*** End Patch\n*** Begin Patch\n*** Update File: SECRET_RAW_DO_NOT_LEAK\n*** End Patch\n", "apply_patch"},
		{"apply_patch", "*** End Patch\n*** Begin Patch\n*** Update File: SECRET_RAW_DO_NOT_LEAK\n*** End Patch\n", "apply_patch"},
		{"apply_patch", "*** Begin Patch\n*** Update File: pkg/real.go\n@@\n *** Update File: SECRET_RAW_DO_NOT_LEAK\n+*** Add File: SECRET_RAW_DO_NOT_LEAK\n*** End Patch\n", "apply_patch(pkg/real.go)"},
	}
	for _, tc := range cases {
		got := summarizeCodexTool(tc.name, tc.args)
		if got != tc.want || strings.Contains(got, "SECRET_RAW_DO_NOT_LEAK") {
			t.Fatalf("summarizeCodexTool(%q, %q) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}
