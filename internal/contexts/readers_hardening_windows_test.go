//go:build windows

package contexts

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	meta, ok, err := readCodexSegmentHeader(context.Background(), sessionsRoot, rel, filepath.Base(rel))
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

func TestCodexExtractHonorsInjectedNowFn(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "codex-clock-ws")
	_ = os.MkdirAll(ws, 0700)
	dayDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "01")
	_ = os.MkdirAll(dayDir, 0700)

	body := strings.Join([]string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "tid_clock", "cwd": ws, "history_mode": "paginated"}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "check clock"}}}}}),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dayDir, "rollout-2026-12-01T00-00-00-tid_clock.jsonl"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}

	fixedTime := time.Date(2025, 1, 2, 3, 4, 5, 0, time.FixedZone("UTC+8", 8*3600))
	clockCalls := 0
	snap, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessCodex,
		SessionID:     "tid_clock",
		WorkspaceRoot: ws,
		UserHome:      home,
		Now: func() time.Time {
			clockCalls++
			return fixedTime
		},
	})
	if err != nil {
		t.Fatalf("Extract with injected clock failed: %v", err)
	}
	wantUTC := fixedTime.UTC()
	if clockCalls != 1 {
		t.Fatalf("expected injected clock sampled once at leaf open, got %d calls", clockCalls)
	}
	if snap.FrozenAt.Location() != time.UTC {
		t.Fatalf("expected FrozenAt in time.UTC, got location %v", snap.FrozenAt.Location())
	}
	if !snap.FrozenAt.Equal(wantUTC) {
		t.Fatalf("expected FrozenAt=%s from injected clock, got %s", wantUTC.Format(time.RFC3339), snap.FrozenAt.Format(time.RFC3339))
	}
	if !strings.Contains(snap.XMLBody, `frozen_at="`+wantUTC.Format(time.RFC3339)+`"`) {
		t.Fatalf("XML frozen_at did not use injected clock (%s): %s", wantUTC.Format(time.RFC3339), snap.XMLBody)
	}
	// Direct readCodexConversation with nil nowFn must not panic and must populate UTC FrozenAt.
	rawNilClock, err := readCodexConversation(context.Background(), home, "tid_clock", "", "", ws, nil)
	if err != nil {
		t.Fatalf("readCodexConversation with nil nowFn failed: %v", err)
	}
	if rawNilClock.FrozenAt.IsZero() || rawNilClock.FrozenAt.Location() != time.UTC {
		t.Fatalf("expected non-zero UTC FrozenAt for nil nowFn, got %v (loc=%v)", rawNilClock.FrozenAt, rawNilClock.FrozenAt.Location())
	}
}

func TestContextTimeoutCancellationDuringFreezeAndRead(t *testing.T) {
	// 1. Pre-canceled and expired-deadline contexts during FreezeConversationContext.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FreezeConversationContext(ctx, RawConversation{
		SourceHarness: harnesses.HarnessCodex,
		Turns:         []TurnEntry{{Role: "user", Text: "hello"}},
	}, DefaultMaxBytes); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from FreezeConversationContext, got %v", err)
	}
	dlCtx, dlCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer dlCancel()
	if _, err := FreezeConversationContext(dlCtx, RawConversation{
		SourceHarness: harnesses.HarnessCodex,
		Turns:         []TurnEntry{{Role: "user", Text: "hello"}},
	}, DefaultMaxBytes); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded from FreezeConversationContext, got %v", err)
	}

	// 2. Mid-stream cancellation and zero-budget cancellation in readJSONLLines.
	midCtx, midCancel := context.WithCancel(context.Background())
	stream := "{\"line\":1}\n{\"line\":2}\n{\"line\":3}\n"
	seen := 0
	_, err := readJSONLLines(midCtx, strings.NewReader(stream), MaxReadLineBytes, MaxChainReadBytes, true, func(line []byte, _, _ int64) error {
		seen++
		midCancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || seen != 1 {
		t.Fatalf("expected mid-stream context.Canceled after 1 line, got seen=%d err=%v", seen, err)
	}
	if _, err := readJSONLLines(ctx, strings.NewReader(stream), MaxReadLineBytes, 0, true, func([]byte, int64, int64) error {
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected zero-budget canceled readJSONLLines to return context.Canceled, got %v", err)
	}
	if _, err := readJSONLLines(dlCtx, strings.NewReader(stream), MaxReadLineBytes, 0, true, func([]byte, int64, int64) error {
		return nil
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected zero-budget expired-deadline readJSONLLines to return context.DeadlineExceeded, got %v", err)
	}

	// 3. Cancellation occurring inside underlying io.Reader.Read right as io.EOF is returned must never succeed:
	// covers empty EOF, partial-tail EOF (allowPartialTail=true), exact-budget peek EOF, and zero-budget probe EOF.
	eofCases := []struct {
		name             string
		chunks           [][]byte
		maxTotalBytes    int64
		allowPartialTail bool
		wantCallbacks    int
	}{
		{name: "empty_eof", chunks: nil, maxTotalBytes: MaxChainReadBytes, allowPartialTail: true, wantCallbacks: 0},
		{name: "partial_tail_eof", chunks: [][]byte{[]byte(`{"partial":1}`)}, maxTotalBytes: MaxChainReadBytes, allowPartialTail: true, wantCallbacks: 0},
		{name: "exact_budget_peek_eof", chunks: [][]byte{[]byte("{\"a\":1}\n")}, maxTotalBytes: int64(len("{\"a\":1}\n")), allowPartialTail: false, wantCallbacks: 1},
		{name: "zero_budget_probe_eof", chunks: nil, maxTotalBytes: 0, allowPartialTail: true, wantCallbacks: 0},
	}
	for _, tc := range eofCases {
		t.Run(tc.name, func(t *testing.T) {
			eofCtx, eofCancel := context.WithCancel(context.Background())
			defer eofCancel()
			r := &cancelOnEOFReader{chunks: tc.chunks, cancel: eofCancel}
			cbs := 0
			_, err := readJSONLLines(eofCtx, r, MaxReadLineBytes, tc.maxTotalBytes, tc.allowPartialTail, func([]byte, int64, int64) error {
				cbs++
				return nil
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("%s: expected context.Canceled when Read cancels at EOF, got %v", tc.name, err)
			}
			if cbs != tc.wantCallbacks {
				t.Fatalf("%s: expected %d callbacks before EOF cancel, got %d", tc.name, tc.wantCallbacks, cbs)
			}
		})
	}
}

type cancelOnEOFReader struct {
	chunks [][]byte
	cancel context.CancelFunc
	idx    int
}

func (r *cancelOnEOFReader) Read(p []byte) (int, error) {
	if r.idx < len(r.chunks) {
		c := r.chunks[r.idx]
		r.idx++
		n := copy(p, c)
		if r.idx == len(r.chunks) && len(c) > 0 && c[len(c)-1] != '\n' {
			r.cancel()
			return n, io.EOF
		}
		return n, nil
	}
	r.cancel()
	return 0, io.EOF
}

func TestCodexMidScanCancellationAndDeadlinePropagation(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "codex-cancel-ws")
	_ = os.MkdirAll(ws, 0700)
	dayDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "01")
	_ = os.MkdirAll(dayDir, 0700)
	sessionsRoot := filepath.Join(home, ".codex", "sessions")

	// Empty sessions dir with canceled context must return context.Canceled (not empty, nil).
	emptySessions := filepath.Join(t.TempDir(), "empty-sessions")
	_ = os.MkdirAll(emptySessions, 0700)
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, _, err := scanCodexSegments(canceledCtx, emptySessions, "tid_none"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled scanning empty sessions dir, got %v", err)
	}

	leafA := filepath.Join(dayDir, "rollout-2026-12-01T00-00-01-tid_multi_a.jsonl")
	leafB := filepath.Join(dayDir, "rollout-2026-12-01T00-00-02-tid_multi_b.jsonl")
	// Prefix a non-session_meta line so mid-header cancellation happens deterministically inside readCodexSegmentHeader.
	bodyA := strings.Join([]string{
		mustJSON(map[string]any{"type": "preamble", "payload": map[string]any{"note": "line1"}}),
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "tid_multi", "cwd": ws, "history_mode": "paginated"}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "turn_started", "turn_id": "turn_a"}}),
	}, "\n") + "\n"
	bodyB := strings.Join([]string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "tid_multi", "cwd": ws, "history_mode": "paginated"}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "turn_started", "turn_id": "turn_b"}}),
	}, "\n") + "\n"
	if err := os.WriteFile(leafA, []byte(bodyA), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leafB, []byte(bodyB), 0600); err != nil {
		t.Fatal(err)
	}

	// 1. Deterministic mid-header cancellation inside scanCodexSegments using context-scoped hook (no global state):
	// cancels after line 1 of whichever rollout file is scanned first, exercising scanCodexSegments' error propagation.
	hdrRawCtx, hdrCancel := context.WithCancel(context.Background())
	hdrLines := 0
	hdrCtx := withTestAfterJSONLLine(hdrRawCtx, func() {
		hdrLines++
		hdrCancel()
	})
	_, _, err := scanCodexSegments(hdrCtx, sessionsRoot, "tid_multi")
	if !errors.Is(err, context.Canceled) || hdrLines != 1 {
		t.Fatalf("expected mid-header context.Canceled after 1 line from scanCodexSegments, got err=%v lines=%d", err, hdrLines)
	}

	_, matching, err := scanCodexSegments(context.Background(), sessionsRoot, "tid_multi")
	if err != nil || len(matching) != 2 {
		t.Fatalf("expected 2 sibling leaves, got len=%d err=%v", len(matching), err)
	}
	// Construct explicit physicalID order [a, b] so tests never depend on filesystem directory enumeration order.
	byLeafID := map[string]codexSegmentMeta{}
	for _, m := range matching {
		byLeafID[m.physicalID] = m
	}
	metaA, okA := byLeafID["a"]
	metaB, okB := byLeafID["b"]
	if !okA || !okB {
		t.Fatalf("expected sibling leaves a and b, got %+v", matching)
	}
	orderedLeaves := []codexSegmentMeta{metaA, metaB}

	// Direct readCodexSegmentHeader post-errStopScan cancellation check on leafB (session_meta on line 1).
	hdrStopRawCtx, hdrStopCancel := context.WithCancel(context.Background())
	hdrStopLines := 0
	hdrStopCtx := withTestAfterJSONLLine(hdrStopRawCtx, func() {
		hdrStopLines++
		hdrStopCancel()
	})
	if _, _, err := readCodexSegmentHeader(hdrStopCtx, sessionsRoot, metaB.relPath, metaB.fileName); !errors.Is(err, context.Canceled) || hdrStopLines != 1 {
		t.Fatalf("expected readCodexSegmentHeader post-errStopScan context.Canceled at line 1, got err=%v lines=%d", err, hdrStopLines)
	}

	// 2. Deterministic mid-multi-leaf hint cancellation with explicit order [metaA, metaB]:
	// metaA finishes (3 lines, no match for turn_b), then cancels on line 1 of metaB -> must return context.Canceled, never source_branch_ambiguous.
	hintRawCtx, hintCancel := context.WithCancel(context.Background())
	lineCount := 0
	hintCtx := withTestAfterJSONLLine(hintRawCtx, func() {
		lineCount++
		if lineCount == 4 {
			hintCancel()
		}
	})
	var totalBytes int64
	_, err = pickCodexActiveLeaf(hintCtx, sessionsRoot, orderedLeaves, "turn_b", "", &totalBytes)
	if !errors.Is(err, context.Canceled) || lineCount != 4 {
		t.Fatalf("expected mid-hint-scan context.Canceled at line 4 from pickCodexActiveLeaf, got err=%v lines=%d", err, lineCount)
	}

	// 3. Direct codexSegmentContainsHint cancellation on the exact matching line returning errStopScan
	// (line 3 of metaA, which is also the final line, so only the post-errStopScan ctx.Err() guard catches it).
	matchRawCtx, matchCancel := context.WithCancel(context.Background())
	matchLines := 0
	matchCtx := withTestAfterJSONLLine(matchRawCtx, func() {
		matchLines++
		if matchLines == 3 {
			matchCancel()
		}
	})
	totalBytes = 0
	found, err := codexSegmentContainsHint(matchCtx, sessionsRoot, metaA.relPath, "turn_a", "", &totalBytes)
	if found || !errors.Is(err, context.Canceled) || matchLines != 3 {
		t.Fatalf("expected direct codexSegmentContainsHint to return (false, context.Canceled) on match line 3, got found=%v err=%v lines=%d", found, err, matchLines)
	}

	// 4. Positive sanity check: valid hint disambiguates cleanly with distinct errStopScan.
	totalBytes = 0
	picked, err := pickCodexActiveLeaf(context.Background(), sessionsRoot, orderedLeaves, "turn_b", "", &totalBytes)
	if err != nil || picked.physicalID != "b" {
		t.Fatalf("expected hint turn_b to select physicalID=b, got %+v err=%v", picked, err)
	}

	// 5. Canceled and expired-deadline contexts must take precedence over early-return errors and success fast paths:
	// missing file (readCodexSegmentHeader), single leaf / multi-leaf without hint (pickCodexActiveLeaf),
	// and identity-mismatched segment + injected clock (parseCodexSegment).
	dlCtx, dlCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer dlCancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want error
	}{
		{name: "canceled", ctx: canceledCtx, want: context.Canceled},
		{name: "deadline_exceeded", ctx: dlCtx, want: context.DeadlineExceeded},
	} {
		if _, _, err := scanCodexSegments(tc.ctx, sessionsRoot, "tid_multi"); !errors.Is(err, tc.want) {
			t.Fatalf("%s: expected %v from scanCodexSegments, got %v", tc.name, tc.want, err)
		}
		if _, _, err := readCodexSegmentHeader(tc.ctx, sessionsRoot, filepath.Join("2026", "12", "01", "missing-rollout.jsonl"), "missing-rollout.jsonl"); !errors.Is(err, tc.want) {
			t.Fatalf("%s: expected %v from readCodexSegmentHeader on missing file, got %v", tc.name, tc.want, err)
		}
		totalBytes = 0
		if _, err := pickCodexActiveLeaf(tc.ctx, sessionsRoot, []codexSegmentMeta{metaA}, "", "", &totalBytes); !errors.Is(err, tc.want) {
			t.Fatalf("%s: expected %v from pickCodexActiveLeaf with single leaf, got %v", tc.name, tc.want, err)
		}
		totalBytes = 0
		if _, err := pickCodexActiveLeaf(tc.ctx, sessionsRoot, orderedLeaves, "", "", &totalBytes); !errors.Is(err, tc.want) {
			t.Fatalf("%s: expected %v from pickCodexActiveLeaf with multi-leaf and no hint, got %v", tc.name, tc.want, err)
		}
		totalBytes = 0
		if _, err := pickCodexActiveLeaf(tc.ctx, sessionsRoot, orderedLeaves, "turn_b", "", &totalBytes); !errors.Is(err, tc.want) {
			t.Fatalf("%s: expected %v from pickCodexActiveLeaf with hint, got %v", tc.name, tc.want, err)
		}
		mismatched := picked
		mismatched.fileID.idxLo++
		clockCalls := 0
		segRaw := RawConversation{SourceHarness: harnesses.HarnessCodex, WorkspaceRoot: ws}
		st := &codexParseState{
			raw: &segRaw,
			nowFn: func() time.Time {
				clockCalls++
				return time.Now()
			},
		}
		if err := parseCodexSegment(tc.ctx, sessionsRoot, ws, codexChainStep{meta: mismatched, isLeaf: true}, "", st); !errors.Is(err, tc.want) {
			t.Fatalf("%s: expected %v from parseCodexSegment with mismatched identity, got %v", tc.name, tc.want, err)
		}
		if clockCalls != 0 {
			t.Fatalf("%s: expected parseCodexSegment not to sample clock when context already done, got %d calls", tc.name, clockCalls)
		}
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
