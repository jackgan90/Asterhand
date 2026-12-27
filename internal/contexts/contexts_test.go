//go:build windows

package contexts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	_ "modernc.org/sqlite"
)

func assertErrCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", want)
	}
	var ae *core.Error
	if !errors.As(err, &ae) || ae.Code != want {
		t.Fatalf("expected error code %q, got %v", want, err)
	}
}

func TestRedactAndPostXMLEscapeBudgeting(t *testing.T) {
	raw := RawConversation{
		SourceHarness:  harnesses.HarnessCodex,
		SourceRef:      "codex:sess-1",
		WorkspaceRoot:  `F:\Proj`,
		CompactionMode: CompactionWindowReset,
		SourceWindows:  2,
		FrozenAt:       time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Turns: []TurnEntry{
			{WindowIndex: 0, Role: "user", Text: "Initial goal with secret Bearer supersecretbearertoken12345 and sk-ant-abcdefghijklmnopqrstuvwx and AKIAIOSFODNN7EXAMPLE \x00\x07"},
			{WindowIndex: 1, Role: "assistant", Text: strings.Repeat("&<>\"'中", 8000)},
			{WindowIndex: 1, Role: "user", Text: "Latest question with -----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----"},
		},
	}

	// Extreme XML expansion test (all &/<>/'/Chinese) must strictly fit <= 8 KiB.
	snap, err := FreezeConversation(raw, 8192)
	if err != nil {
		t.Fatalf("FreezeConversation failed: %v", err)
	}
	if snap.ByteLen > 8192 || len(snap.XMLBody) != snap.ByteLen {
		t.Fatalf("snapshot exceeded 8 KiB budget: len=%d byteLen=%d", len(snap.XMLBody), snap.ByteLen)
	}
	if !utf8.ValidString(snap.XMLBody) {
		t.Fatal("snapshot XML contains invalid UTF-8")
	}
	var probe any
	if err := xml.Unmarshal([]byte(snap.XMLBody), &probe); err != nil {
		t.Fatalf("snapshot XML is not well-formed: %v\n%s", err, snap.XMLBody)
	}
	for _, leaked := range []string{"supersecretbearertoken12345", "sk-ant-abcdefghijklmnopqrstuvwx", "AKIAIOSFODNN7EXAMPLE", "BEGIN RSA PRIVATE KEY"} {
		if strings.Contains(snap.XMLBody, leaked) {
			t.Fatalf("secret %q leaked into snapshot XML", leaked)
		}
	}
	if !strings.Contains(snap.XMLBody, "[REDACTED:bearer_token]") || !strings.Contains(snap.XMLBody, "[REDACTED:pem_private_key]") {
		t.Fatalf("expected redaction markers in XML: %s", snap.XMLBody)
	}

	// Extreme 4 KiB minimum budget must also yield valid XML.
	small, err := FreezeConversation(raw, MinMaxBytes)
	if err != nil {
		t.Fatalf("4 KiB FreezeConversation failed: %v", err)
	}
	if small.ByteLen > MinMaxBytes || !utf8.ValidString(small.XMLBody) {
		t.Fatalf("4 KiB snapshot invalid: len=%d", small.ByteLen)
	}
	if err := xml.Unmarshal([]byte(small.XMLBody), &probe); err != nil {
		t.Fatalf("4 KiB snapshot XML not well-formed: %v", err)
	}
}

func TestPinnedReadFileRejectsHardLinkAndFreezesLeafEndOffset(t *testing.T) {
	dir := t.TempDir()
	orig := filepath.Join(dir, "leaf.jsonl")
	if err := os.WriteFile(orig, []byte("{\"line\":1}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// 1. Freeze leafEndOffset at open, then append canary after open: canary must NOT be read!
	pf, err := openPinnedReadOnly(dir, "leaf.jsonl")
	if err != nil {
		t.Fatalf("openPinnedReadOnly failed: %v", err)
	}
	f, err := os.OpenFile(orig, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		pf.Close()
		t.Fatal(err)
	}
	_, _ = f.WriteString("{\"canary\":\"POST_OPEN_APPEND\"}\n")
	_ = f.Close()

	got, err := io.ReadAll(pf.Reader())
	if err != nil {
		pf.Close()
		t.Fatal(err)
	}
	if strings.Contains(string(got), "POST_OPEN_APPEND") {
		pf.Close()
		t.Fatalf("post-open append leaked past leafEndOffset: %q", string(got))
	}
	if err := pf.VerifyStable(); err != nil {
		pf.Close()
		t.Fatalf("VerifyStable should pass on append-only growth: %v", err)
	}
	pf.Close()

	// 2. Truncating file below EndOffset mid-read must fail VerifyStable!
	pf2, err := openPinnedReadOnly(dir, "leaf.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(orig, 2); err != nil {
		pf2.Close()
		t.Fatal(err)
	}
	assertErrCode(t, pf2.VerifyStable(), "source_lineage_incomplete")
	pf2.Close()

	// 3. Hard-linked file (NumberOfLinks == 2) must be rejected.
	linkPath := filepath.Join(dir, "hardlink.jsonl")
	if err := os.Link(orig, linkPath); err != nil {
		t.Fatalf("os.Link failed: %v", err)
	}
	if _, err := openPinnedReadOnly(dir, "hardlink.jsonl"); err == nil {
		t.Fatal("expected hard-linked file to be rejected")
	}
}

func TestCodexLineageCompactionRevertAndWorkspaceMatch(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "myrepo")
	_ = os.MkdirAll(ws, 0700)
	dayDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "01")
	_ = os.MkdirAll(dayDir, 0700)

	// Build 3-generation paginated rollout: G -> P (with experimental_mode window_reset + encrypted note + P-late) -> C (reverted sibling C1 vs active C2).
	gLines := []string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "tid_g", "cwd": ws, "history_mode": "paginated"}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "G_USER_1"}}}}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "AgentMessage", "content": []map[string]any{{"type": "text", "text": "G_AGENT_1"}}}}}),
	}
	gBody := strings.Join(gLines, "\n") + "\n"
	gEndOffset := int64(len(gBody))
	gBody += mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "G_LATE_LEAK"}}}}}) + "\n"
	_ = os.WriteFile(filepath.Join(dayDir, "rollout-2026-12-01T00-00-00-tid_g.jsonl"), []byte(gBody), 0600)

	pLines := []string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{
			"id": "tid_logical", "cwd": ws, "history_mode": "paginated",
			"history_base": map[string]any{"thread_id": "tid_g", "end_ordinal_exclusive": 3, "end_byte_offset": gEndOffset},
		}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "P_USER_2"}}}}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "DUPLICATE_INJECTED_IGNORED"}}}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "reasoning", "text": "SECRET_COT"}}),
		mustJSON(map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call", "name": "notes.write_file", "arguments": `{"text":"gAAAAABencrypted_secret"}`}}),
		mustJSON(map[string]any{"type": "compacted", "payload": map[string]any{"message": "", "replacement_history": []any{"<context_window>"}}}),
	}
	pBody := strings.Join(pLines, "\n") + "\n"
	pEndOffset := int64(len(pBody))
	pBody += mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "P_REVERTED_LEAK"}}}}}) + "\n"
	_ = os.WriteFile(filepath.Join(dayDir, "rollout-2026-12-01T00-01-00-tid_logical.jsonl"), []byte(pBody), 0600)

	// Sibling revert leaf 1 (old branch)
	c1 := strings.Join([]string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{
			"id": "tid_logical", "cwd": ws, "history_mode": "paginated",
			"history_base": map[string]any{"thread_id": "tid_logical", "end_ordinal_exclusive": 9, "end_byte_offset": pEndOffset},
		}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_started", "turn_id": "turn_old_branch"}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "OLD_BRANCH_SHOULD_NOT_APPEAR"}}}}}),
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(dayDir, "rollout-2026-12-01T00-02-00-tid_logical_phys1.jsonl"), []byte(c1), 0600)

	// Sibling revert leaf 2 (active branch matched by TurnID)
	c2 := strings.Join([]string{
		mustJSON(map[string]any{"type": "session_meta", "payload": map[string]any{
			"id": "tid_logical", "cwd": ws, "history_mode": "paginated",
			"history_base": map[string]any{"thread_id": "tid_logical", "end_ordinal_exclusive": 9, "end_byte_offset": pEndOffset},
		}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_started", "turn_id": "turn_active_branch"}}),
		mustJSON(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": "C_ACTIVE_USER_3"}}}}}),
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(dayDir, "rollout-2026-12-01T00-03-00-tid_logical_phys2.jsonl"), []byte(c2), 0600)

	// Without TurnID/CallID, two sibling revert leaves must fail with source_branch_ambiguous.
	_, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessCodex, SessionID: "tid_logical", WorkspaceRoot: ws, UserHome: home,
	})
	assertErrCode(t, err, "source_branch_ambiguous")

	// With TurnID, uniquely selects active branch phys2!
	snap, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessCodex, SessionID: "tid_logical", TurnID: "turn_active_branch", WorkspaceRoot: ws, UserHome: home,
	})
	if err != nil {
		t.Fatalf("Extract codex failed: %v", err)
	}
	if snap.CompactionMode != CompactionWindowReset || snap.SourceWindows != 2 {
		t.Fatalf("expected window_reset with 2 windows, got mode=%s windows=%d", snap.CompactionMode, snap.SourceWindows)
	}
	for _, want := range []string{"G_USER_1", "G_AGENT_1", "P_USER_2", "C_ACTIVE_USER_3"} {
		if !strings.Contains(snap.XMLBody, want) {
			t.Fatalf("missing expected content %q in XML:\n%s", want, snap.XMLBody)
		}
	}
	for _, forbidden := range []string{"G_LATE_LEAK", "P_REVERTED_LEAK", "OLD_BRANCH_SHOULD_NOT_APPEAR", "DUPLICATE_INJECTED_IGNORED", "SECRET_COT", "gAAAAAB"} {
		if strings.Contains(snap.XMLBody, forbidden) {
			t.Fatalf("forbidden content %q leaked into XML:\n%s", forbidden, snap.XMLBody)
		}
	}
	if len(snap.Warnings) == 0 {
		t.Fatal("expected warning about omitted encrypted notes")
	}
}

func TestClaudeAncestryCompactAndDeadBranchExclusion(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "proj-claude")
	_ = os.MkdirAll(ws, 0700)
	projDir := filepath.Join(home, ".claude", "projects", encodeClaudeProjectDir(ws))
	_ = os.MkdirAll(projDir, 0700)

	lines := []string{
		mustJSON(map[string]any{"type": "attachment", "uuid": "noise1", "blob": strings.Repeat("X", 2048)}),
		mustJSON(map[string]any{"type": "user", "uuid": "u1", "parentUuid": "", "cwd": ws, "message": map[string]any{"role": "user", "content": "PRE_COMPACT_USER"}}),
		mustJSON(map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "cwd": ws, "message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "thinking", "text": "HIDDEN_THINKING"}, {"type": "text", "text": "PRE_COMPACT_ASSISTANT"}}}}),
		// Dead reverted branch off u1
		mustJSON(map[string]any{"type": "assistant", "uuid": "a_dead", "parentUuid": "u1", "cwd": ws, "message": map[string]any{"role": "assistant", "content": "DEAD_BRANCH_CONTENT"}}),
		// Sidechain record
		mustJSON(map[string]any{"type": "user", "uuid": "u_side", "parentUuid": "a1", "isSidechain": true, "cwd": ws, "message": map[string]any{"role": "user", "content": "SIDECHAIN_LEAK"}}),
		// Compact boundary piercing via logicalParentUuid
		mustJSON(map[string]any{"type": "system", "subtype": "compact_boundary", "uuid": "cb1", "parentUuid": "", "logicalParentUuid": "a1", "cwd": ws}),
		mustJSON(map[string]any{"type": "user", "uuid": "sum1", "parentUuid": "cb1", "isCompactSummary": true, "cwd": ws, "message": map[string]any{"role": "user", "content": "COMPACT_SUMMARY_TEXT"}}),
		mustJSON(map[string]any{"type": "user", "uuid": "u2", "parentUuid": "sum1", "cwd": ws, "message": map[string]any{"role": "user", "content": "POST_COMPACT_USER"}}),
		mustJSON(map[string]any{"type": "last-prompt", "leafUuid": "u2"}),
	}
	_ = os.WriteFile(filepath.Join(projDir, "sess-claude-1.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0600)

	snap, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessClaudeCode, SessionID: "sess-claude-1", WorkspaceRoot: ws, UserHome: home,
	})
	if err != nil {
		t.Fatalf("Extract claude failed: %v", err)
	}
	if snap.CompactionMode != CompactionStandard || snap.SourceWindows != 2 || snap.TurnsIncluded != 3 {
		t.Fatalf("unexpected claude snapshot stats: mode=%s windows=%d turns=%d", snap.CompactionMode, snap.SourceWindows, snap.TurnsIncluded)
	}
	for _, want := range []string{"PRE_COMPACT_USER", "PRE_COMPACT_ASSISTANT", "COMPACT_SUMMARY_TEXT", "POST_COMPACT_USER"} {
		if !strings.Contains(snap.XMLBody, want) {
			t.Fatalf("missing %q in claude snapshot:\n%s", want, snap.XMLBody)
		}
	}
	for _, bad := range []string{"HIDDEN_THINKING", "DEAD_BRANCH_CONTENT", "SIDECHAIN_LEAK"} {
		if strings.Contains(snap.XMLBody, bad) {
			t.Fatalf("forbidden %q leaked in claude snapshot:\n%s", bad, snap.XMLBody)
		}
	}
}

func TestAntigravityActiveWALZeroWriteAndIdleAndExclusiveBusy(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "ag-repo")
	_ = os.MkdirAll(ws, 0700)
	agRoot := filepath.Join(home, ".gemini", "antigravity")
	_ = os.MkdirAll(filepath.Join(agRoot, "brain", "conv-ag-1", ".system_generated", "logs"), 0700)

	transcript := strings.Join([]string{
		mustJSON(map[string]any{"type": "USER_INPUT", "content": "<USER_REQUEST>\nAG_USER_GOAL\n</USER_REQUEST>\n<ADDITIONAL_METADATA>ignored</ADDITIONAL_METADATA>"}),
		mustJSON(map[string]any{"type": "PLANNER_RESPONSE", "content": "AG_PLANNER_REPLY", "thinking": "AG_HIDDEN_THOUGHT", "tool_calls": []map[string]any{{"id": "c1", "name": "read_file"}}}),
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(agRoot, "brain", "conv-ag-1", ".system_generated", "logs", "transcript.jsonl"), []byte(transcript), 0600)

	dbPath := filepath.Join(agRoot, "conversation_summaries.db")
	hostDB, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)&_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer hostDB.Close()
	if _, err := hostDB.Exec(`CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY, workspace_uris TEXT, parent_conversation_id TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := hostDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	uri := "file:///" + filepath.ToSlash(ws)
	// Write uncheckpointed WAL transaction!
	if _, err := hostDB.Exec(`INSERT INTO conversation_summaries VALUES ('conv-ag-1', ?, ''), ('conv-multi', ?, '')`,
		`["`+uri+`"]`, `["`+uri+`","file:///C:/other"]`); err != nil {
		t.Fatal(err)
	}

	beforeDB := hashStat(t, dbPath)
	beforeWAL := hashStat(t, dbPath+"-wal")
	beforeSHM := hashStat(t, dbPath+"-shm")

	snap, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessAntigravity, SessionID: "conv-ag-1", WorkspaceRoot: ws, UserHome: home,
	})
	if err != nil {
		t.Fatalf("Extract antigravity active WAL failed: %v", err)
	}
	if !strings.Contains(snap.XMLBody, "AG_USER_GOAL") || !strings.Contains(snap.XMLBody, "AG_PLANNER_REPLY") || strings.Contains(snap.XMLBody, "AG_HIDDEN_THOUGHT") {
		t.Fatalf("unexpected antigravity snapshot:\n%s", snap.XMLBody)
	}
	// Verify 100% bit-for-bit zero write on host .db, -wal, -shm!
	if hashStat(t, dbPath) != beforeDB || hashStat(t, dbPath+"-wal") != beforeWAL || hashStat(t, dbPath+"-shm") != beforeSHM {
		t.Fatal("host SQLite WAL files were modified during read-only mirror!")
	}

	// Multi-root workspace_uris must be rejected with context_workspace_mismatch.
	_, err = Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessAntigravity, SessionID: "conv-multi", WorkspaceRoot: ws, UserHome: home,
	})
	assertErrCode(t, err, "context_workspace_mismatch")

	// Close host DB cleanly (removes -shm/-wal) and verify idle-DB branch leaves ZERO -shm created!
	_ = hostDB.Close()
	if _, statErr := os.Stat(dbPath + "-shm"); !os.IsNotExist(statErr) {
		t.Fatalf("expected -shm removed after clean close, statErr=%v", statErr)
	}
	snapIdle, err := Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessAntigravity, SessionID: "conv-ag-1", WorkspaceRoot: ws, UserHome: home,
	})
	if err != nil || !strings.Contains(snapIdle.XMLBody, "AG_USER_GOAL") {
		t.Fatalf("idle DB extract failed: %v", err)
	}
	if _, statErr := os.Stat(dbPath + "-shm"); !os.IsNotExist(statErr) {
		t.Fatal("idle DB extract implicitly created -shm in host dir!")
	}

	// Exclusive locking mode held by writer must fail honestly with source_index_unavailable!
	exclDB, err := sql.Open("sqlite", dbPath+"?_pragma=locking_mode(EXCLUSIVE)&_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer exclDB.Close()
	tx, err := exclDB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO conversation_summaries VALUES ('conv-excl', ?, '')`, `["`+uri+`"]`); err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	_, err = Extract(context.Background(), ExtractRequest{
		SourceHarness: harnesses.HarnessAntigravity, SessionID: "conv-ag-1", WorkspaceRoot: ws, UserHome: home,
	})
	assertErrCode(t, err, "source_index_unavailable")
}

func TestFreezeConversationTightBudgetNeverExceedsMaxBytes(t *testing.T) {
	turns := make([]TurnEntry, 0, 80)
	turns = append(turns, TurnEntry{WindowIndex: 0, Role: "user", Text: "Initial problem description with &&& symbols"})
	for i := 1; i < 80; i++ {
		role := "assistant"
		if i%2 == 1 {
			role = "user"
		}
		turns = append(turns, TurnEntry{
			WindowIndex: 0,
			Role:        role,
			Text:        strings.Repeat("payload-segment-", 12) + " #" + string(rune('a'+(i%26))),
		})
	}
	raw := RawConversation{
		SourceHarness: harnesses.HarnessAntigravity,
		SourceRef:     "antigravity:tight-budget-test",
		SourceWindows: 1,
		Turns:         turns,
		FrozenAt:      time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC),
	}
	for budget := 4096; budget < 4160; budget++ {
		fs, err := FreezeConversation(raw, budget)
		if err != nil {
			t.Fatalf("FreezeConversation(budget=%d) failed: %v", budget, err)
		}
		if fs.ByteLen > budget || len(fs.XMLBody) != fs.ByteLen {
			t.Fatalf("budget=%d exceeded: byteLen=%d actual=%d", budget, fs.ByteLen, len(fs.XMLBody))
		}
		if err := xml.Unmarshal([]byte(fs.XMLBody), new(any)); err != nil {
			t.Fatalf("budget=%d produced invalid XML: %v", budget, err)
		}
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func hashStat(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]) + ":" + fi.ModTime().UTC().Format(time.RFC3339Nano)
}
