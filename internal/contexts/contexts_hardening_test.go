//go:build windows

package contexts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	_ "modernc.org/sqlite"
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
	var totalBytes, ord int64
	win := 0
	var cps []codexTurnCheckpoint
	turnHasAsst := false
	err = parseCodexSegment(context.Background(), sessionsRoot, ws, codexChainStep{meta: meta, isLeaf: true}, "", &raw, &totalBytes, &win, &ord, &cps, &turnHasAsst)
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

func TestSQLiteHotJournalHeaderAndSafeMirrorCleanup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=PERSIST; CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY, workspace_uris TEXT, parent_conversation_id TEXT); INSERT INTO conversation_summaries VALUES('conv-persist', '["file:///F:/Repo"]', '');`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// Write a zeroed 512-byte PERSIST rollback journal (inactive) -> MUST NOT block mirror!
	jPath := dbPath + "-journal"
	if err := os.WriteFile(jPath, make([]byte, 512), 0600); err != nil {
		t.Fatal(err)
	}
	uris, _, found, err := queryAntigravitySummaryRow(context.Background(), dir, "conv-persist")
	if err != nil || !found || !strings.Contains(uris, "F:/Repo") {
		t.Fatalf("zeroed PERSIST journal should not block idle read: found=%v uris=%q err=%v", found, uris, err)
	}

	// Write a non-zero hot SQLite journal header magic -> MUST be treated as hot and fail source_index_unavailable!
	hotHdr := make([]byte, 512)
	copy(hotHdr[:8], []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7})
	if err := os.WriteFile(jPath, hotHdr, 0600); err != nil {
		t.Fatal(err)
	}
	_, _, _, err = queryAntigravitySummaryRow(context.Background(), dir, "conv-persist")
	assertErrCode(t, err, "source_index_unavailable")

	// Safe mirror cleanup: live PID dir preserved, confirmed dead PID dir removed via pinned handle!
	root := t.TempDir()
	liveDir := filepath.Join(root, mirrorDirPrefix+strconv.Itoa(os.Getpid())+"-live")
	deadDir := filepath.Join(root, mirrorDirPrefix+"99999999-dead")
	_ = os.MkdirAll(liveDir, 0700)
	_ = os.MkdirAll(deadDir, 0700)
	_ = os.WriteFile(filepath.Join(deadDir, "db.sqlite"), []byte("stale"), 0600)
	parents, err := openPinnedDir(root)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(parents)
	cleanupPinnedMirrorRootHandle(parents[len(parents)-1])
	if _, err := os.Stat(liveDir); err != nil {
		t.Fatalf("live PID mirror dir must NOT be deleted: %v", err)
	}
	if _, err := os.Stat(deadDir); !os.IsNotExist(err) {
		t.Fatalf("dead PID mirror dir should be cleaned up, stat err=%v", err)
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

func TestPrivateMirrorRootOwnerCheckedAndNeverSweepsSharedTemp(t *testing.T) {
	root, err := ensurePinnedMirrorRoot()
	if err != nil {
		t.Fatalf("ensurePinnedMirrorRoot failed: %v", err)
	}
	if !strings.HasSuffix(strings.ToLower(root.path), strings.ToLower(filepath.Join("Asterhand", "ctxmirrors"))) {
		root.Close()
		t.Fatalf("unexpected mirror root: %q", root.path)
	}
	// While pinnedMirrorRoot is open without FILE_SHARE_DELETE, renaming ctxmirrors MUST fail!
	if rErr := os.Rename(root.path, root.path+"_moved"); rErr == nil {
		_ = os.Rename(root.path+"_moved", root.path)
		root.Close()
		t.Fatal("expected Windows sharing violation preventing rename of pinned ctxmirrors")
	}
	root.Close()

	// Planting a Windows directory junction at <base>\Asterhand\ctxmirrors MUST be rejected before any write/cleanup!
	fakeBase := t.TempDir()
	junctionTarget := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fakeBase, "Asterhand"), 0700); err != nil {
		t.Fatal(err)
	}
	juncPath := filepath.Join(fakeBase, "Asterhand", "ctxmirrors")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", juncPath, junctionTarget).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
	prevBase := testMirrorBaseDir
	testMirrorBaseDir = fakeBase
	defer func() { testMirrorBaseDir = prevBase }()
	if _, err := ensurePinnedMirrorRoot(); err == nil {
		t.Fatal("expected ensurePinnedMirrorRoot to reject directory junction at ctxmirrors")
	}
	testMirrorBaseDir = prevBase

	// Plant a matching directory name in shared os.TempDir() and verify CleanupStaleMirrorDirs NEVER touches it.
	sharedDir := filepath.Join(os.TempDir(), mirrorDirPrefix+"99999998-sharedkeep")
	if err := os.MkdirAll(sharedDir, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sharedDir)
	CleanupStaleMirrorDirs()
	if _, err := os.Stat(sharedDir); err != nil {
		t.Fatalf("CleanupStaleMirrorDirs must NEVER delete directories from shared os.TempDir(): %v", err)
	}
}

// TestPF15HelperSubprocess is invoked by TestPF15CrossProcessLockProofAndSHMSwap
// as an independent OS process to prove cross-process SQLite lock behavior.
func TestPF15HelperSubprocess(t *testing.T) {
	mode := os.Getenv("ASTERHAND_PF15_HELPER_MODE")
	dbPath := os.Getenv("ASTERHAND_PF15_HELPER_DB")
	if mode == "" || dbPath == "" {
		return
	}
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(50)")
	if err != nil {
		t.Fatalf("helper open: %v", err)
	}
	defer db.Close()
	switch mode {
	case "read":
		var uris string
		if err := db.QueryRow(`SELECT workspace_uris FROM conversation_summaries WHERE conversation_id='conv-pf15-xproc'`).Scan(&uris); err != nil {
			t.Fatalf("concurrent reader failed: %v", err)
		}
		if !strings.Contains(uris, "F:/PF15XProc") {
			t.Fatalf("unexpected uris: %q", uris)
		}
	case "write":
		_, err := db.Exec(`INSERT OR REPLACE INTO conversation_summaries VALUES('conv-writer', '["file:///F:/W"]', '')`)
		if err == nil {
			t.Fatal("expected independent subprocess writer to be blocked by PF-15 shared WAL lock, but write succeeded!")
		}
		msg := strings.ToLower(err.Error())
		if !strings.Contains(msg, "sqlite_busy") && !strings.Contains(msg, "database is locked") {
			t.Fatalf("expected explicit SQLITE_BUSY / database is locked error, got: %v", err)
		}
	case "checkpoint":
		var busy, logPages, ckptPages int
		err := db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logPages, &ckptPages)
		if err != nil {
			msg := strings.ToLower(err.Error())
			if !strings.Contains(msg, "sqlite_busy") && !strings.Contains(msg, "database is locked") {
				t.Fatalf("expected SQLITE_BUSY or busy=1 on wal_checkpoint(TRUNCATE), got unexpected err: %v", err)
			}
		} else if busy != 1 {
			t.Fatalf("expected independent subprocess wal_checkpoint(TRUNCATE) blocked with busy=1, got busy=%d log=%d ckpt=%d", busy, logPages, ckptPages)
		}
	case "hold_write_tx":
		// Hold a real cross-process SQLite IMMEDIATE write transaction until stdin closes.
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO conversation_summaries VALUES('conv-xproc-tx', '["file:///F:/Locked"]', '')`); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert in tx: %v", err)
		}
		_, _ = os.Stdout.WriteString("READY\n")
		_, _ = io.ReadAll(os.Stdin)
		_ = tx.Rollback()
	default:
		t.Fatalf("unknown helper mode: %s", mode)
	}
}

func TestPF15CrossProcessLockProofAndSHMSwap(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY, workspace_uris TEXT, parent_conversation_id TEXT); INSERT INTO conversation_summaries VALUES('conv-pf15-xproc', '["file:///F:/PF15XProc"]', '');`); err != nil {
		t.Fatal(err)
	}

	hashFiles := func(paths ...string) map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, p := range paths {
			b, rErr := os.ReadFile(p)
			if rErr != nil {
				t.Fatalf("hashFiles failed reading %s: %v", p, rErr)
			}
			fi, sErr := os.Stat(p)
			if sErr != nil {
				t.Fatalf("hashFiles failed stat %s: %v", p, sErr)
			}
			sum := sha256.Sum256(b)
			out[filepath.Base(p)] = hex.EncodeToString(sum[:]) + ":" + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
		}
		return out
	}
	allHostPaths := []string{dbPath, dbPath + "-wal", dbPath + "-shm"}
	dataHostPaths := []string{dbPath, dbPath + "-wal"}

	runHelper := func(mode string) error {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPF15HelperSubprocess$", "-test.v")
		cmd.Env = append(os.Environ(),
			"ASTERHAND_PF15_HELPER_MODE="+mode,
			"ASTERHAND_PF15_HELPER_DB="+dbPath,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return &helperExecErr{mode: mode, out: string(out), err: err}
		}
		return nil
	}

	// 1. Pure PF-15 mirror with zero external SQLite clients: .db, -wal, AND -shm must be 100% SHA-256 + mtime invariant.
	beforePure := hashFiles(allHostPaths...)
	uris, _, found, err := queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15-xproc")
	if err != nil || !found || !strings.Contains(uris, "F:/PF15XProc") {
		t.Fatalf("pure PF-15 mirror failed: found=%v uris=%q err=%v", found, uris, err)
	}
	afterPure := hashFiles(allHostPaths...)
	if len(afterPure) != len(beforePure) {
		t.Fatalf("host file set mutated during pure PF-15 mirror: before=%v after=%v", beforePure, afterPure)
	}
	for k, v := range beforePure {
		if afterPure[k] != v {
			t.Fatalf("host file %s mutated during pure PF-15 mirror: before=%s after=%s", k, v, afterPure[k])
		}
	}

	// 2. While PF-15 holds DB SHARED + SHM DMS + WAL locks, spawn independent OS processes:
	//    - independent SQLite reader succeeds concurrently
	//    - independent SQLite writer is blocked (SQLITE_BUSY)
	//    - independent wal_checkpoint(TRUNCATE) is blocked (busy=1 or SQLITE_BUSY)
	//    - .db and -wal remain 100% SHA-256 + mtime invariant
	beforeData := hashFiles(dataHostPaths...)
	hookRan := false
	var helperErrs []error
	testOnMirrorCopyLocked = func() {
		hookRan = true
		for _, mode := range []string{"read", "write", "checkpoint"} {
			if err := runHelper(mode); err != nil {
				helperErrs = append(helperErrs, err)
			}
		}
	}
	defer func() { testOnMirrorCopyLocked = nil }()

	uris, _, found, err = queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15-xproc")
	testOnMirrorCopyLocked = nil
	if err != nil || !found || !strings.Contains(uris, "F:/PF15XProc") {
		t.Fatalf("cross-process PF-15 mirror failed: found=%v uris=%q err=%v", found, uris, err)
	}
	if !hookRan {
		t.Fatal("expected active-WAL lock hook to run inside mirrorActiveWALLocked")
	}
	for _, hErr := range helperErrs {
		t.Fatalf("cross-process lock verification failed: %v", hErr)
	}
	afterData := hashFiles(dataHostPaths...)
	for k, v := range beforeData {
		if afterData[k] != v {
			t.Fatalf("host file %s mutated during cross-process PF-15 mirror: before=%s after=%s", k, v, afterData[k])
		}
	}

	// 3. Independent OS subprocess holding an active SQLite write transaction (exclusive WAL_WRITE_LOCK):
	//    PF-15 must NEVER copy an uncommitted/in-flight WAL; it retries and degrades cleanly to source_index_unavailable.
	holdCmd := exec.Command(os.Args[0], "-test.run=^TestPF15HelperSubprocess$")
	holdCmd.Env = append(os.Environ(),
		"ASTERHAND_PF15_HELPER_MODE=hold_write_tx",
		"ASTERHAND_PF15_HELPER_DB="+dbPath,
	)
	stdinPipe, err := holdCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutPipe, err := holdCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holdCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdinPipe.Close()
		_ = holdCmd.Wait()
	}()
	readyCh := make(chan bool, 1)
	go func() {
		buf := make([]byte, 256)
		var acc strings.Builder
		for {
			n, rErr := stdoutPipe.Read(buf)
			if n > 0 {
				acc.Write(buf[:n])
				if strings.Contains(acc.String(), "READY") {
					readyCh <- true
					return
				}
			}
			if rErr != nil {
				readyCh <- false
				return
			}
		}
	}()
	select {
	case ok := <-readyCh:
		if !ok {
			t.Fatal("hold_write_tx helper exited before READY")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for hold_write_tx helper")
	}
	_, _, _, busyErr := queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15-xproc")
	assertErrCode(t, busyErr, "source_index_unavailable")
	_ = stdinPipe.Close()
	_ = holdCmd.Wait()

	// Once the external write transaction rolls back, PF-15 immediately succeeds again.
	uris, _, found, err = queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15-xproc")
	if err != nil || !found || !strings.Contains(uris, "F:/PF15XProc") {
		t.Fatalf("PF-15 mirror failed after external write tx released: found=%v uris=%q err=%v", found, uris, err)
	}

	// 4. Explicit SHM replacement (NTFS file-ID swap) between open and verifySameChild:
	//    Copy the active WAL files into a standalone directory (no SQLite mmap blocking rename),
	//    swap -shm to a new FileID inside testBeforeVerifySHM, and prove verifySameChild rejects
	//    attempt 1 and queryAntigravitySummaryRow retries cleanly on attempt 2.
	swapDir := t.TempDir()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, rErr := os.ReadFile(dbPath + suffix)
		if rErr != nil {
			t.Fatalf("read %s for SHM swap fixture: %v", suffix, rErr)
		}
		if wErr := os.WriteFile(filepath.Join(swapDir, "conversation_summaries.db"+suffix), b, 0600); wErr != nil {
			t.Fatalf("write %s for SHM swap fixture: %v", suffix, wErr)
		}
	}
	shmPath := filepath.Join(swapDir, "conversation_summaries.db-shm")
	swapCalls := 0
	var swapErr error
	testBeforeVerifySHM = func() {
		swapCalls++
		if swapCalls == 1 {
			oldBytes, rErr := os.ReadFile(shmPath)
			if rErr != nil {
				swapErr = rErr
				return
			}
			if rnErr := os.Rename(shmPath, shmPath+".swapped"); rnErr != nil {
				swapErr = rnErr
				return
			}
			if wErr := os.WriteFile(shmPath, oldBytes, 0600); wErr != nil {
				swapErr = wErr
				return
			}
		}
	}
	defer func() {
		testBeforeVerifySHM = nil
		_ = os.Remove(shmPath + ".swapped")
	}()
	uris, _, found, err = queryAntigravitySummaryRow(context.Background(), swapDir, "conv-pf15-xproc")
	if swapErr != nil {
		t.Fatalf("SHM swap hook failed: %v", swapErr)
	}
	if err != nil || !found || !strings.Contains(uris, "F:/PF15XProc") {
		t.Fatalf("expected queryAntigravitySummaryRow to retry and recover after first-attempt SHM swap: found=%v uris=%q err=%v", found, uris, err)
	}
	if swapCalls < 2 {
		t.Fatalf("expected first attempt rejected by verifySameChild after SHM swap and retried (>=2 calls), got %d", swapCalls)
	}
}

type helperExecErr struct {
	mode string
	out  string
	err  error
}

func (e *helperExecErr) Error() string {
	return "helper(" + e.mode + "): " + e.err.Error() + "\n" + e.out
}

func TestPF15ControlledConcurrentWriterAndCheckpointZeroHostMutation(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY, workspace_uris TEXT, parent_conversation_id TEXT); INSERT INTO conversation_summaries VALUES('conv-pf15', '["file:///F:/PF15"]', '');`); err != nil {
		t.Fatal(err)
	}

	hashState := func() map[string]string {
		out := map[string]string{}
		for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
			b, rErr := os.ReadFile(p)
			if rErr != nil {
				continue
			}
			fi, sErr := os.Stat(p)
			if sErr != nil {
				continue
			}
			sum := sha256.Sum256(b)
			out[filepath.Base(p)] = hex.EncodeToString(sum[:]) + ":" + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
		}
		return out
	}

	// 1. Quiescent active-WAL check: exact SHA-256 + mtime + path-set invariance.
	before := hashState()
	if _, ok := before["conversation_summaries.db"]; !ok {
		t.Fatal("baseline conversation_summaries.db missing")
	}
	uris, _, found, err := queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15")
	if err != nil || !found || !strings.Contains(uris, "F:/PF15") {
		t.Fatalf("quiescent active WAL mirror failed: found=%v uris=%q err=%v", found, uris, err)
	}
	after := hashState()
	if len(after) != len(before) {
		t.Fatalf("host file set changed: before=%v after=%v", before, after)
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("host file %s mutated during read-only mirror: before=%s after=%s", k, v, after[k])
		}
	}

	// 2. Concurrent writer + wal_checkpoint(TRUNCATE) contention: mirror either
	// succeeds cleanly with valid data or retries/degrades honestly to source_index_unavailable, never corrupting DB!
	stopCh := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		i := 0
		for {
			select {
			case <-stopCh:
				return
			default:
				i++
				_, _ = db.Exec(`INSERT OR REPLACE INTO conversation_summaries VALUES('conv-other', ?, '')`, `["file:///F:/Other/`+strconv.Itoa(i)+`"]`)
				if i%5 == 0 {
					_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
				}
				time.Sleep(2 * time.Millisecond)
			}
		}
	}()
	succeeded := 0
	for k := 0; k < 10; k++ {
		u, _, ok, qErr := queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15")
		if qErr == nil && ok && strings.Contains(u, "F:/PF15") {
			succeeded++
		}
	}
	close(stopCh)
	wg.Wait()
	if succeeded == 0 {
		t.Fatal("expected at least one successful mirror read under concurrent writer/checkpoint activity")
	}
}
